package orion

// client_test.go provides the shared httptest harness plus the transport
// level tests: configuration validation, auth headers, retries and the
// {"error":{"code","message"}} envelope mapping. Every test runs against a
// stub that reproduces the contract implemented by
// services/orion-api/internal/adapters/http/handler_v12.go.

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Harness
// ---------------------------------------------------------------------------

// recordedRequest is one request observed by a stub server.
type recordedRequest struct {
	Method string
	Path   string
	Query  string
	Header http.Header
	Body   string
}

// recorder collects requests concurrently (server handler goroutine vs.
// test goroutine) so it is safe under -race.
type recorder struct {
	mu   sync.Mutex
	reqs []recordedRequest
}

func (r *recorder) add(req *http.Request, body string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, recordedRequest{
		Method: req.Method,
		Path:   req.URL.Path,
		Query:  req.URL.RawQuery,
		Header: req.Header.Clone(),
		Body:   body,
	})
	return len(r.reqs) - 1
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.reqs)
}

func (r *recorder) all() []recordedRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]recordedRequest, len(r.reqs))
	copy(out, r.reqs)
	return out
}

func (r *recorder) at(t *testing.T, i int) recordedRequest {
	t.Helper()
	all := r.all()
	if i >= len(all) {
		t.Fatalf("recorded request %d not found (have %d)", i, len(all))
	}
	return all[i]
}

func (r *recorder) last(t *testing.T) recordedRequest {
	t.Helper()
	all := r.all()
	if len(all) == 0 {
		t.Fatal("no request recorded")
	}
	return all[len(all)-1]
}

// stub starts an httptest.Server that records every request and answers
// with respond(callIndex, request, body).
func stub(t *testing.T, rec *recorder, respond func(call int, req *http.Request, body string) (int, string)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		idx := rec.add(req, string(raw))
		status, payload := respond(idx, req, string(raw))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status == http.StatusNoContent || payload == "" {
			return
		}
		_, _ = io.WriteString(w, payload)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// newClient wires a Client to srv with small, race-friendly timeouts.
func newClient(t *testing.T, srv *httptest.Server, cfg Config) *Client {
	t.Helper()
	cfg.BaseURL = srv.URL
	if cfg.Timeout == 0 {
		cfg.Timeout = 5 * time.Second
	}
	if cfg.Retry == nil {
		cfg.Retry = &RetryConfig{MaxAttempts: 3, InitialDelay: time.Millisecond, MaxDelay: 4 * time.Millisecond}
	}
	c, err := NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return c
}

// decodeMap decodes a JSON object body for assertions.
func decodeMap(t *testing.T, body string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode body %q: %v", body, err)
	}
	return out
}

// always answers the same status/body for every call.
func always(status int, body string) func(int, *http.Request, string) (int, string) {
	return func(int, *http.Request, string) (int, string) { return status, body }
}

// ---------------------------------------------------------------------------
// Fixtures (shaped like handler_v12.go responses)
// ---------------------------------------------------------------------------

const (
	fixtureResource = `{"id":"res-1","tenantId":"proj-1","projectId":"proj-1",` +
		`"kind":"orion.io/test.widget","version":"v1","providerId":"prov-1",` +
		`"state":"AVAILABLE","desiredSpec":{"size":1},"generation":2,` +
		`"createdAt":"2026-12-10T10:00:00Z","updatedAt":"2026-12-10T10:05:00Z"}`

	fixtureResourceEnvelope = `{"resource":` + fixtureResource + `}`

	fixtureOperation = `{"operationId":"op-1","requestId":"req-1","tenantId":"proj-1",` +
		`"projectId":"proj-1","providerId":"prov-1","resource":"res-1",` +
		`"resourceVersion":"1","operationName":"resize","state":"SUCCEEDED",` +
		`"attempt":1,"maxAttempts":3,"createdAt":"2026-12-10T10:00:00Z"}`

	fixturePlugin = `{"pluginId":"plug-1","name":"echo-plugin","version":"1.0.0",` +
		`"vendor":"acme","endpoint":"127.0.0.1:9001",` +
		`"health":{"state":"HEALTHY","message":"ok","lastCheck":"2026-12-10T10:00:00Z"},` +
		`"unmetRequires":["orion.io/dep.service@v1"]}`

	fixtureExecutionRecord = `{"executionId":"exec-12345678","kind":"orion.io/test.flow",` +
		`"operation":"run","state":"SUCCEEDED","result":{"steps":1},"error":null,` +
		`"createdAt":"2026-12-10T10:00:00Z"}`
)

// ---------------------------------------------------------------------------
// Configuration
// ---------------------------------------------------------------------------

func TestNewClientValidatesBaseURL(t *testing.T) {
	cases := []struct {
		name    string
		baseURL string
		wantErr bool
	}{
		{"empty", "", true},
		{"whitespace", "   ", true},
		{"relative", "/orion/api", true},
		{"no scheme", "orion.example.com", true},
		{"wrong scheme", "ftp://orion.example.com", true},
		{"valid http", "http://localhost:8080", false},
		{"valid https with trailing slash", "https://orion.example.com/", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := NewClient(Config{BaseURL: tc.baseURL})
			if tc.wantErr {
				if err == nil {
					t.Fatalf("NewClient(%q) succeeded, want error", tc.baseURL)
				}
				return
			}
			if err != nil {
				t.Fatalf("NewClient(%q): %v", tc.baseURL, err)
			}
			for name, svc := range map[string]any{
				"Resources": c.Resources, "Operations": c.Operations,
				"Services": c.Services, "Workflows": c.Workflows,
				"Contracts": c.Contracts, "Plugins": c.Plugins,
				"Providers": c.Providers, "Capabilities": c.Capabilities,
			} {
				if svc == nil {
					t.Fatalf("service %s is nil", name)
				}
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Auth headers
// ---------------------------------------------------------------------------

func TestAuthorizationHeader(t *testing.T) {
	t.Run("token present", func(t *testing.T) {
		var rec recorder
		srv := stub(t, &rec, always(http.StatusOK, `{"contracts":[]}`))
		c := newClient(t, srv, Config{Token: "sekret"})
		if _, err := c.Contracts.List(); err != nil {
			t.Fatalf("List: %v", err)
		}
		got := rec.last(t)
		if h := got.Header.Get("Authorization"); h != "Bearer sekret" {
			t.Fatalf("Authorization = %q, want %q", h, "Bearer sekret")
		}
		if h := got.Header.Get("Accept"); h != "application/json" {
			t.Fatalf("Accept = %q, want application/json", h)
		}
	})

	t.Run("token absent", func(t *testing.T) {
		var rec recorder
		srv := stub(t, &rec, always(http.StatusOK, `{"contracts":[]}`))
		c := newClient(t, srv, Config{})
		if _, err := c.Contracts.List(); err != nil {
			t.Fatalf("List: %v", err)
		}
		if h := rec.last(t).Header.Get("Authorization"); h != "" {
			t.Fatalf("Authorization = %q, want empty", h)
		}
	})

	t.Run("json content type on body", func(t *testing.T) {
		var rec recorder
		srv := stub(t, &rec, always(http.StatusCreated, `{"pluginId":"plug-1"}`))
		c := newClient(t, srv, Config{Token: "t"})
		if _, err := c.Plugins.Register(PluginRegistration{Name: "p", Version: "1.0.0"}); err != nil {
			t.Fatalf("Register: %v", err)
		}
		got := rec.last(t)
		if h := got.Header.Get("Content-Type"); h != "application/json" {
			t.Fatalf("Content-Type = %q, want application/json", h)
		}
	})
}

// ---------------------------------------------------------------------------
// Retry
// ---------------------------------------------------------------------------

func TestRetryGETAfterServerErrors(t *testing.T) {
	var rec recorder
	contracts := `{"contracts":[{"kind":"orion.io/storage.volume","version":"v1","type":"resource","packageId":"orion.io"}]}`
	srv := stub(t, &rec, func(call int, _ *http.Request, _ string) (int, string) {
		switch call {
		case 0:
			return http.StatusInternalServerError, `{"error":{"code":"internal_error","message":"internal error"}}`
		case 1:
			return 505, `{"error":{"code":"internal_error","message":"boom"}}`
		default:
			return http.StatusOK, contracts
		}
	})
	c := newClient(t, srv, Config{})

	list, err := c.Contracts.List()
	if err != nil {
		t.Fatalf("List after retries: %v", err)
	}
	if len(list) != 1 || list[0].Kind != "orion.io/storage.volume" {
		t.Fatalf("unexpected contracts: %+v", list)
	}
	if got := rec.count(); got != 3 {
		t.Fatalf("attempts = %d, want 3 (500, 505, 200)", got)
	}
}

func TestRetryExhaustionReturnsLastAPIError(t *testing.T) {
	var rec recorder
	srv := stub(t, &rec, always(http.StatusInternalServerError, `not json`))
	c := newClient(t, srv, Config{})

	_, err := c.Contracts.List()
	if err == nil {
		t.Fatal("List succeeded, want error")
	}
	apiErr, ok := AsAPIError(err)
	if !ok {
		t.Fatalf("error %v is not an *APIError", err)
	}
	if apiErr.Status != http.StatusInternalServerError || apiErr.Code != "unknown" {
		t.Fatalf("unexpected APIError: %+v", apiErr)
	}
	if got := rec.count(); got != 3 {
		t.Fatalf("attempts = %d, want 3", got)
	}
}

func TestPOSTIsNotRetried(t *testing.T) {
	var rec recorder
	srv := stub(t, &rec, always(http.StatusInternalServerError, `{"error":{"code":"internal_error","message":"internal error"}}`))
	c := newClient(t, srv, Config{})

	_, err := c.Resources.Create(CreateResourceRequest{Kind: "orion.io/test.widget", ProviderID: "prov-1"})
	if err == nil {
		t.Fatal("Create succeeded, want error")
	}
	if apiErr, ok := AsAPIError(err); !ok || apiErr.Status != http.StatusInternalServerError {
		t.Fatalf("error = %v, want *APIError 500", err)
	}
	if got := rec.count(); got != 1 {
		t.Fatalf("POST attempts = %d, want 1 (POST must not be retried)", got)
	}
}

// ---------------------------------------------------------------------------
// Error envelope
// ---------------------------------------------------------------------------

// apiCheck adapts an *APIError predicate to the func(error) bool table type.
func apiCheck(pred func(*APIError) bool) func(error) bool {
	return func(err error) bool {
		e, ok := AsAPIError(err)
		return ok && pred(e)
	}
}

func TestAPIErrorEnvelopeMapping(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		code      string
		check     func(error) bool
		wantCount int
	}{
		{"404 not_found", http.StatusNotFound, "not_found", apiCheck((*APIError).IsNotFound), 1},
		{"409 invalid_state", http.StatusConflict, "invalid_state", apiCheck((*APIError).IsConflict), 1},
		{"401 missing_token", http.StatusUnauthorized, "missing_token", apiCheck((*APIError).IsUnauthorized), 1},
		{"403 forbidden", http.StatusForbidden, "forbidden", apiCheck((*APIError).IsForbidden), 1},
		{"400 invalid_request", http.StatusBadRequest, "invalid_request", apiCheck((*APIError).IsBadRequest), 1},
		{"404 no_implementation", http.StatusNotFound, "no_implementation", IsNoImplementation, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var rec recorder
			body := `{"error":{"code":"` + tc.code + `","message":"boom"}}`
			srv := stub(t, &rec, always(tc.status, body))
			c := newClient(t, srv, Config{})

			_, err := c.Resources.Get("res-1")
			if err == nil {
				t.Fatal("Get succeeded, want error")
			}
			apiErr, ok := AsAPIError(err)
			if !ok {
				t.Fatalf("error %v is not an *APIError", err)
			}
			if apiErr.Status != tc.status || apiErr.Code != tc.code || apiErr.Message != "boom" {
				t.Fatalf("unexpected APIError: %+v", apiErr)
			}
			if !tc.check(apiErr) {
				t.Fatalf("predicate failed for %+v", apiErr)
			}
			if !IsAPIError(err) {
				t.Fatal("IsAPIError = false")
			}
			if got := rec.count(); got != tc.wantCount {
				t.Fatalf("attempts = %d, want %d (4xx must not be retried)", got, tc.wantCount)
			}
		})
	}
}

func TestAPIErrorSentinelHelpers(t *testing.T) {
	conflict := &APIError{Status: http.StatusConflict, Code: "already_deleted", Message: "gone"}
	if !IsAlreadyDeleted(conflict) {
		t.Fatal("IsAlreadyDeleted = false")
	}
	if IsUnmetDependency(conflict) || IsNoImplementation(conflict) {
		t.Fatal("sentinel matched the wrong code")
	}
	plain := &APIError{Status: http.StatusConflict, Code: "invalid_state", Message: "bad state"}
	if !IsInvalidState(plain) || IsAlreadyDeleted(plain) {
		t.Fatal("code helpers are not selective")
	}
	if HasCode(conflict, "invalid_state") {
		t.Fatal("HasCode matched the wrong code")
	}
	if !IsAPIError(plain) || IsAPIError(errors.New("plain error")) {
		t.Fatal("IsAPIError mis-classified")
	}
	if got := plain.Error(); !strings.Contains(got, "409") || !strings.Contains(got, "invalid_state") {
		t.Fatalf("Error() = %q", got)
	}
}
