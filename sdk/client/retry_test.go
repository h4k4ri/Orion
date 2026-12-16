package orion

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func transportClient(t *testing.T, retry *RetryConfig) *Client {
	t.Helper()
	c, err := NewClient(Config{BaseURL: "http://orion.test", Retry: retry})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return c
}

func TestNewClientNormalizesConfig(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		c, err := NewClient(Config{BaseURL: "https://orion.example.com/"})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		if c.baseURL != "https://orion.example.com" {
			t.Fatalf("baseURL = %q", c.baseURL)
		}
		if c.timeout != defaultTimeout {
			t.Fatalf("timeout = %v, want %v", c.timeout, defaultTimeout)
		}
		want := RetryConfig{MaxAttempts: defaultMaxAttempts, InitialDelay: defaultInitialDelay, MaxDelay: defaultMaxDelay}
		if c.retry != want {
			t.Fatalf("retry = %+v, want %+v", c.retry, want)
		}
	})

	t.Run("custom values preserved", func(t *testing.T) {
		cfg := RetryConfig{MaxAttempts: 5, InitialDelay: 3 * time.Millisecond, MaxDelay: 9 * time.Millisecond}
		c, err := NewClient(Config{BaseURL: "http://orion.test", Timeout: 2 * time.Second, Retry: &cfg})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		if c.timeout != 2*time.Second || c.retry != cfg {
			t.Fatalf("timeout/retry = %v/%+v", c.timeout, c.retry)
		}
	})

	t.Run("non-positive delays fall back to defaults", func(t *testing.T) {
		c, err := NewClient(Config{BaseURL: "http://orion.test", Timeout: -1, Retry: &RetryConfig{MaxAttempts: 2}})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		if c.timeout != defaultTimeout {
			t.Fatalf("timeout = %v, want default", c.timeout)
		}
		if c.retry.InitialDelay != defaultInitialDelay || c.retry.MaxDelay != defaultMaxDelay {
			t.Fatalf("delays = %+v, want defaults", c.retry)
		}
	})

	t.Run("max delay clamped to initial delay", func(t *testing.T) {
		c, err := NewClient(Config{BaseURL: "http://orion.test", Retry: &RetryConfig{
			MaxAttempts: 2, InitialDelay: 10 * time.Millisecond, MaxDelay: time.Millisecond,
		}})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		if c.retry.MaxDelay != 10*time.Millisecond {
			t.Fatalf("MaxDelay = %v, want 10ms", c.retry.MaxDelay)
		}
	})
}

func TestBackoffGrowthAndCap(t *testing.T) {
	c := transportClient(t, &RetryConfig{
		MaxAttempts:  5,
		InitialDelay: 10 * time.Millisecond,
		MaxDelay:     25 * time.Millisecond,
	})
	want := []time.Duration{
		10 * time.Millisecond,
		20 * time.Millisecond,
		25 * time.Millisecond,
		25 * time.Millisecond,
		25 * time.Millisecond,
	}
	for step, wantDelay := range want {
		if got := c.backoff(step); got != wantDelay {
			t.Fatalf("backoff(%d) = %v, want %v", step, got, wantDelay)
		}
	}
}

func TestGETRetriesTransportErrorThenSucceeds(t *testing.T) {
	c := transportClient(t, &RetryConfig{MaxAttempts: 3, InitialDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond})
	calls := 0
	c.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("dial tcp: connection refused")
		}
		return jsonResponse(http.StatusOK, `{"contracts":[]}`), nil
	})

	contracts, err := c.Contracts.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(contracts) != 0 {
		t.Fatalf("contracts = %+v, want empty", contracts)
	}
	if calls != 2 {
		t.Fatalf("transport attempts = %d, want 2", calls)
	}
}

func TestTransportErrorExhaustion(t *testing.T) {
	c := transportClient(t, &RetryConfig{MaxAttempts: 3, InitialDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond})
	calls := 0
	c.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("dial tcp: connection refused")
	})

	_, err := c.Contracts.List()
	if err == nil {
		t.Fatal("List succeeded, want transport error")
	}
	if !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("error = %v, want wrapped transport error", err)
	}
	if IsAPIError(err) {
		t.Fatalf("transport error %v reported as API error", err)
	}
	if calls != 3 {
		t.Fatalf("transport attempts = %d, want 3", calls)
	}
}

func TestPOSTTransportErrorNotRetried(t *testing.T) {
	c := transportClient(t, &RetryConfig{MaxAttempts: 3, InitialDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond})
	calls := 0
	c.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("connection reset by peer")
	})

	_, err := c.Providers.Create(ProviderRegistration{ProviderID: "prov-1", PluginID: "plug-1"})
	if err == nil {
		t.Fatal("Create succeeded, want transport error")
	}
	if calls != 1 {
		t.Fatalf("POST transport attempts = %d, want 1", calls)
	}
}

func TestTransportErrorPrefersCanceledContext(t *testing.T) {
	c := transportClient(t, nil)
	calls := 0
	c.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("connection refused")
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, _, _, err := c.Services.Invoke(ctx, "orion.io/test.echo", "v1", "ping", nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Invoke error = %v, want context.Canceled", err)
	}
	if calls != 1 {
		t.Fatalf("transport attempts = %d, want 1", calls)
	}
}

func TestRetryStopsOnContextCancelDuringBackoff(t *testing.T) {
	c := transportClient(t, &RetryConfig{MaxAttempts: 3, InitialDelay: time.Second, MaxDelay: time.Second})
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	c.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		cancel()
		return jsonResponse(http.StatusInternalServerError, `{"error":{"code":"internal_error","message":"boom"}}`), nil
	})

	var out struct {
		Contracts []Contract `json:"contracts"`
	}
	err := c.do(ctx, http.MethodGet, "/v1/contracts", nil, nil, nil, &out)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("do error = %v, want context.Canceled", err)
	}
	if calls != 1 {
		t.Fatalf("attempts = %d, want 1 (cancellation must abort before the backoff sleep)", calls)
	}
}

func TestSingleAttemptDisablesRetries(t *testing.T) {
	c := transportClient(t, &RetryConfig{MaxAttempts: 1, InitialDelay: time.Millisecond, MaxDelay: time.Millisecond})
	calls := 0
	c.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return jsonResponse(http.StatusInternalServerError, `{"error":{"code":"internal_error","message":"boom"}}`), nil
	})

	_, err := c.Contracts.List()
	if err == nil {
		t.Fatal("List succeeded, want 500")
	}
	if calls != 1 {
		t.Fatalf("attempts = %d, want 1 with MaxAttempts=1", calls)
	}
}

func TestNilContextFallsBackToBackground(t *testing.T) {
	c := transportClient(t, nil)
	c.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return jsonResponse(http.StatusOK, `{"success":true,"result":{"pong":true},"error":null}`), nil
	})

	success, result, apiErr, err := c.Services.Invoke(nil, "orion.io/test.echo", "v1", "ping", nil)
	if err != nil {
		t.Fatalf("Invoke with nil context: %v", err)
	}
	if !success || string(result) != `{"pong":true}` || apiErr != nil {
		t.Fatalf("unexpected invocation result: success=%v result=%s err=%+v", success, result, apiErr)
	}
}

func TestEncodeBodyErrorSendsNoRequest(t *testing.T) {
	c := transportClient(t, nil)
	calls := 0
	c.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return jsonResponse(http.StatusOK, `{}`), nil
	})

	_, err := c.Resources.Update("res-1", json.RawMessage(`{`))
	if err == nil || !strings.Contains(err.Error(), "encode request body") {
		t.Fatalf("Update error = %v, want encode failure", err)
	}
	if calls != 0 {
		t.Fatalf("transport calls = %d, want 0", calls)
	}
}

func TestBuildRequestError(t *testing.T) {
	c := transportClient(t, nil)
	calls := 0
	c.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return jsonResponse(http.StatusOK, `{}`), nil
	})

	err := c.do(context.Background(), "GET\n", "/v1/contracts", nil, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "build request") {
		t.Fatalf("do error = %v, want build request failure", err)
	}
	if calls != 0 {
		t.Fatalf("transport calls = %d, want 0", calls)
	}
}

func TestDecodeResponseError(t *testing.T) {
	c := transportClient(t, nil)
	c.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return jsonResponse(http.StatusOK, `{"resources":[`), nil
	})

	_, err := c.Resources.List("", "")
	if err == nil || !strings.Contains(err.Error(), "decode response") {
		t.Fatalf("List error = %v, want decode failure", err)
	}
	if IsAPIError(err) {
		t.Fatalf("decode error %v reported as API error", err)
	}
}

type failingBody struct{}

func (failingBody) Read([]byte) (int, error) { return 0, errors.New("body read failed") }
func (failingBody) Close() error             { return nil }

func TestReadResponseBodyError(t *testing.T) {
	c := transportClient(t, nil)
	c.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: failingBody{}}, nil
	})

	_, err := c.Contracts.List()
	if err == nil || !strings.Contains(err.Error(), "read response") {
		t.Fatalf("List error = %v, want read failure", err)
	}
	if IsAPIError(err) {
		t.Fatalf("read error %v reported as API error", err)
	}
}

func TestEmptySuccessBodyIsNotADecodeError(t *testing.T) {
	c := transportClient(t, nil)
	c.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return jsonResponse(http.StatusOK, ""), nil
	})

	items, err := c.Resources.List("", "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("items = %+v, want empty", items)
	}
}
