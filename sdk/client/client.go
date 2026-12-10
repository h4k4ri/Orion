// Package orion implements a standalone client for the Orion v12 public
// HTTP API. It depends only on the Go standard library and is completely
// independent from the plugin SDK (github.com/horizon/orion/sdk/go).
//
// The client mirrors the routes mounted by
// services/orion-api/internal/adapters/http/handler_v12.go and the
// envelopes that handler emits:
//
//	resources   {"resource": {...}} / {"resources": [...]}
//	errors      {"error":{"code","message"}}
//	invoke      {"success":bool,"result":...,"error":{code,message}|null}
//	executions  {"executionId","state","success","result","error",...}
package orion

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// RetryConfig controls the automatic retry of idempotent requests.
//
// A request is retried only when it is idempotent (GET/HEAD) and the
// attempt failed with a transport error or answered with a 5xx status.
// The delay grows exponentially from InitialDelay and is capped at MaxDelay.
type RetryConfig struct {
	// MaxAttempts is the total number of attempts, including the first one.
	// Values <= 1 disable retries.
	MaxAttempts int
	// InitialDelay is the delay before the second attempt.
	InitialDelay time.Duration
	// MaxDelay caps the exponential backoff.
	MaxDelay time.Duration
}

// Config configures a Client.
type Config struct {
	// BaseURL is the absolute http(s) base URL of the Orion API, e.g.
	// "https://orion.example.com". It is required.
	BaseURL string
	// Token, when non-empty, is sent as "Authorization: Bearer <Token>".
	Token string
	// Timeout bounds each individual request attempt. Zero means the
	// default of 30s.
	Timeout time.Duration
	// Retry configures idempotent-request retries. Nil means the default
	// of 3 attempts with 100ms initial and 2s maximum backoff.
	Retry *RetryConfig
}

const (
	defaultTimeout      = 30 * time.Second
	defaultMaxAttempts  = 3
	defaultInitialDelay = 100 * time.Millisecond
	defaultMaxDelay     = 2 * time.Second
)

// Client is an Orion API client. Its zero value is not usable; call
// NewClient. Every service group is exposed as a field (Resources,
// Operations, Services, Workflows, Contracts, Plugins, Providers,
// Capabilities).
type Client struct {
	baseURL string
	token   string
	timeout time.Duration
	retry   RetryConfig
	http    *http.Client

	Resources    *ResourcesService
	Operations   *OperationsService
	Services     *ServicesService
	Workflows    *WorkflowsService
	Contracts    *ContractsService
	Plugins      *PluginsService
	Providers    *ProvidersService
	Capabilities *CapabilitiesService
}

// NewClient validates cfg and returns a ready-to-use Client. The HTTP
// transport is owned by the client; per-request timeouts are applied
// through the request context.
func NewClient(cfg Config) (*Client, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		return nil, errors.New("orion: BaseURL is required")
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("orion: invalid BaseURL %q: must be an absolute http(s) URL", cfg.BaseURL)
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}

	retry := RetryConfig{
		MaxAttempts:  defaultMaxAttempts,
		InitialDelay: defaultInitialDelay,
		MaxDelay:     defaultMaxDelay,
	}
	if cfg.Retry != nil {
		retry = *cfg.Retry
		if retry.InitialDelay <= 0 {
			retry.InitialDelay = defaultInitialDelay
		}
		if retry.MaxDelay <= 0 {
			retry.MaxDelay = defaultMaxDelay
		}
		if retry.MaxDelay < retry.InitialDelay {
			retry.MaxDelay = retry.InitialDelay
		}
	}

	c := &Client{
		baseURL: base,
		token:   cfg.Token,
		timeout: timeout,
		retry:   retry,
		// The per-attempt timeout is enforced through the request context;
		// the http.Client itself carries no deadline.
		http: &http.Client{},
	}
	c.Resources = &ResourcesService{c: c}
	c.Operations = &OperationsService{c: c}
	c.Services = &ServicesService{c: c}
	c.Workflows = &WorkflowsService{c: c}
	c.Contracts = &ContractsService{c: c}
	c.Plugins = &PluginsService{c: c}
	c.Providers = &ProvidersService{c: c}
	c.Capabilities = &CapabilitiesService{c: c}
	return c, nil
}

// ---------------------------------------------------------------------------
// Internal request helpers
// ---------------------------------------------------------------------------

func (c *Client) get(ctx context.Context, path string, query url.Values, out any) error {
	return c.do(ctx, http.MethodGet, path, query, nil, nil, out)
}

func (c *Client) post(ctx context.Context, path string, body any, headers map[string]string, out any) error {
	return c.do(ctx, http.MethodPost, path, nil, body, headers, out)
}

func (c *Client) patch(ctx context.Context, path string, body any, out any) error {
	return c.do(ctx, http.MethodPatch, path, nil, body, nil, out)
}

func (c *Client) delete(ctx context.Context, path string, out any) error {
	return c.do(ctx, http.MethodDelete, path, nil, nil, nil, out)
}

// isIdempotent reports whether a method may be retried automatically.
func isIdempotent(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead:
		return true
	default:
		return false
	}
}

// backoff returns the delay before retry number step+1 (step starting at 0),
// doubling InitialDelay up to MaxDelay.
func (c *Client) backoff(step int) time.Duration {
	d := c.retry.InitialDelay
	for i := 0; i < step; i++ {
		if d >= c.retry.MaxDelay {
			break
		}
		d *= 2
	}
	if d > c.retry.MaxDelay {
		d = c.retry.MaxDelay
	}
	return d
}

// do performs one logical request, retrying transport errors and 5xx
// answers for idempotent methods, decoding the success envelope into out
// and converting error envelopes into *APIError.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any, headers map[string]string, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	target := c.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}

	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return fmt.Errorf("orion: encode request body for %s %s: %w", method, path, err)
		}
	}

	attempts := 1
	if isIdempotent(method) && c.retry.MaxAttempts > 1 {
		attempts = c.retry.MaxAttempts
	}

	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(c.backoff(attempt - 1)):
			}
		}

		status, data, err := c.doOnce(ctx, method, target, payload, headers)
		if err != nil {
			// Transport error: retry only if the caller's context is still live.
			lastErr = err
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}

		if status >= 200 && status < 300 {
			if out == nil || status == http.StatusNoContent || len(bytes.TrimSpace(data)) == 0 {
				return nil
			}
			if err := json.Unmarshal(data, out); err != nil {
				return fmt.Errorf("orion: decode response of %s %s: %w", method, path, err)
			}
			return nil
		}

		apiErr := newAPIError(status, data)
		lastErr = apiErr
		if status >= http.StatusInternalServerError {
			continue // retryable server error
		}
		return apiErr
	}
	return lastErr
}

// doOnce executes a single HTTP attempt and returns the status plus the
// raw body.
func (c *Client) doOnce(ctx context.Context, method, target string, payload []byte, headers map[string]string) (int, []byte, error) {
	reqCtx := ctx
	if c.timeout > 0 {
		var cancel context.CancelFunc
		reqCtx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}

	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, target, reader)
	if err != nil {
		return 0, nil, fmt.Errorf("orion: build request %s %s: %w", method, target, err)
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("orion: %s %s: %w", method, target, err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, fmt.Errorf("orion: read response of %s %s: %w", method, target, err)
	}
	return resp.StatusCode, data, nil
}

// missingField reports a success response without its expected envelope key.
func missingField(name string) error {
	return fmt.Errorf("orion: response is missing %q", name)
}
