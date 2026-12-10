package httpadapter

// handler_v12_test.go exercises the generic v12 API end to end through the
// real router, with the kernel pointing at the in-memory store (no
// ORION_DB_DSN) and a fake token validator standing in for the identity
// service.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/horizon/orion/core/domain"
	coreplugins "github.com/horizon/orion/core/services/plugin_registry"
	"github.com/horizon/orion/libs/go/kit/apierror"
	"github.com/horizon/orion/libs/go/kit/authn"
	"github.com/horizon/orion/services/orion-api/internal/application"
	apiopdomain "github.com/horizon/orion/services/orion-api/internal/domain"
	"github.com/horizon/orion/services/orion-api/internal/kernel"
)

const (
	testProjectID = "proj-1"
	testToken     = "test-token"
)

// TestMain lifts the per-project rate limit so the contract tests can issue
// every request of a scenario against a single handler.
func TestMain(m *testing.M) {
	_ = os.Setenv("ORION_API_RATE_LIMIT_PER_SECOND", "100000")
	_ = os.Setenv("ORION_API_RATE_LIMIT_BURST", "100000")
	os.Exit(m.Run())
}

// ---------------------------------------------------------------------------
// Fakes
// ---------------------------------------------------------------------------

type fakeValidator struct{ token authn.Token }

func (f fakeValidator) Validate(context.Context, string) (authn.Token, error) {
	return f.token, nil
}

// stubOperationClient stands in for the pre-v12 gRPC operation service: it
// always fails, so legacy lookups resolve to "not found".
type stubOperationClient struct{}

func (stubOperationClient) GetOperation(context.Context, string) (apiopdomain.Operation, error) {
	return apiopdomain.Operation{}, errors.New("operation service unavailable")
}

// fakePluginClient replaces the gRPC executor client attached by Register
// (same approach as the servicebus tests): the dial is lazy, so the swap
// happens before any invocation.
type fakePluginClient struct {
	mu    sync.Mutex
	calls []*coreplugins.InvokeRequest
	resp  *coreplugins.InvokeResponse
	err   error
}

func (f *fakePluginClient) Invoke(_ context.Context, req *coreplugins.InvokeRequest) (*coreplugins.InvokeResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	clone := *req
	f.calls = append(f.calls, &clone)
	if f.err != nil {
		return nil, f.err
	}
	if f.resp != nil {
		return f.resp, nil
	}
	return &coreplugins.InvokeResponse{Success: true, Output: json.RawMessage(`{"ok":true}`)}, nil
}

func (f *fakePluginClient) HealthCheck(context.Context, *coreplugins.HealthCheckRequest) (*coreplugins.HealthCheckResponse, error) {
	return &coreplugins.HealthCheckResponse{Status: "HEALTHY"}, nil
}

func (f *fakePluginClient) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// lastOperation returns the operation of the most recent invoke.
func (f *fakePluginClient) lastOperation() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return ""
	}
	return f.calls[len(f.calls)-1].Operation
}

// lastCall returns a copy of the most recent invoke request.
func (f *fakePluginClient) lastCall(t *testing.T) *coreplugins.InvokeRequest {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		t.Fatal("plugin client received no invokes")
	}
	clone := *f.calls[len(f.calls)-1]
	return &clone
}

// ---------------------------------------------------------------------------
// Harness
// ---------------------------------------------------------------------------

type testEnv struct {
	kernel *kernel.Kernel
	srv    http.Handler
}

// newTestEnv boots a kernel on the in-memory store (empty ORION_DB_DSN) and
// mounts the API with a fake token validator.
func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	t.Setenv("ORION_DB_DSN", "")

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	k, err := kernel.New(context.Background(), logger)
	if err != nil {
		t.Fatalf("kernel.New: %v", err)
	}
	t.Cleanup(func() { _ = k.Shutdown(context.Background()) })

	service := application.NewService(nil, nil, stubOperationClient{})
	handler := NewHandler(logger, service, fakeValidator{token: testTokenValue()}, k)
	return &testEnv{kernel: k, srv: handler.Routes()}
}

func testTokenValue() authn.Token {
	return authn.Token{
		Value: testToken,
		Actor: authn.Actor{
			UserID:   "user-1",
			Username: "tester",
			Roles:    []authn.Role{authn.RoleAdmin},
			Scope:    authn.Scope{Type: authn.ScopeTypeProject, ProjectID: testProjectID},
		},
	}
}

// request performs an authenticated JSON request against the router.
func (e *testEnv) request(t *testing.T, method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return e.requestWithHeaders(t, method, target, body, nil)
}

func (e *testEnv) requestWithHeaders(t *testing.T, method, target string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, target, reader)
	req.Header.Set("Authorization", "Bearer "+testToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	return rec
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder, into any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var envelope apierror.Envelope
	decodeBody(t, rec, &envelope)
	return envelope.Error.Code
}

// registerPlugin POSTs a plugin manifest and returns the assigned plugin id.
// The registration name comes from the manifest when it carries one.
func registerPlugin(t *testing.T, env *testEnv, manifest map[string]any) string {
	t.Helper()
	name := "test-plugin"
	if manifestName, ok := manifest["name"].(string); ok && manifestName != "" {
		name = manifestName
	}
	rec := env.request(t, http.MethodPost, "/v1/plugins", map[string]any{
		"name":     name,
		"version":  "1.0.0",
		"vendor":   "test-vendor",
		"endpoint": "127.0.0.1:1",
		"manifest": manifest,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/plugins: got %d (%s)", rec.Code, rec.Body.String())
	}
	var body struct {
		PluginID string `json:"pluginId"`
	}
	decodeBody(t, rec, &body)
	if body.PluginID == "" {
		t.Fatalf("POST /v1/plugins returned no pluginId: %s", rec.Body.String())
	}
	return body.PluginID
}

// useFakeClient swaps the registry executor client of pluginID for a fake
// that answers successfully, and returns it.
func useFakeClient(t *testing.T, env *testEnv, pluginID string, resp *coreplugins.InvokeResponse) *fakePluginClient {
	t.Helper()
	plugin, err := env.kernel.PluginRegistry.GetPlugin(context.Background(), pluginID)
	if err != nil {
		t.Fatalf("get plugin: %v", err)
	}
	client := &fakePluginClient{resp: resp}
	plugin.Client = client
	return client
}

// createProvider registers a provider bound to pluginID.
func createProvider(t *testing.T, env *testEnv, providerID, pluginID string) {
	t.Helper()
	rec := env.request(t, http.MethodPost, "/v1/providers", map[string]any{
		"providerId": providerID,
		"pluginId":   pluginID,
		"nodeId":     "node-1",
		"endpoint":   "127.0.0.1:9000",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/providers: got %d (%s)", rec.Code, rec.Body.String())
	}
}

// setupResourceFixture registers a plugin with a fake client, a provider and
// a resource created with the given Idempotency-Key, then waits until the
// asynchronous create settles (state AVAILABLE and no operation in flight).
func setupResourceFixture(t *testing.T, env *testEnv, key string) (resourceID string, client *fakePluginClient) {
	t.Helper()
	pluginID := registerPlugin(t, env, map[string]any{
		"name":    "widget-plugin",
		"version": "1.0.0",
		"implements": []map[string]any{
			{"kind": "orion.io/test.widget", "version": "v1"},
		},
	})
	client = useFakeClient(t, env, pluginID, nil)
	createProvider(t, env, "prov-test", pluginID)

	rec := env.requestWithHeaders(t, http.MethodPost, "/v1/resources", map[string]any{
		"kind":       "orion.io/test.widget",
		"version":    "v1",
		"providerId": "prov-test",
		"projectId":  testProjectID,
		"spec":       map[string]any{"size": 1},
	}, map[string]string{"Idempotency-Key": key})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/resources: got %d (%s)", rec.Code, rec.Body.String())
	}
	var body struct {
		Resource struct {
			ID string `json:"id"`
		} `json:"resource"`
	}
	decodeBody(t, rec, &body)
	if body.Resource.ID == "" {
		t.Fatalf("POST /v1/resources returned no resource id: %s", rec.Body.String())
	}

	waitForResourceSettled(t, env, body.Resource.ID, "AVAILABLE")
	return body.Resource.ID, client
}

// waitForResourceSettled polls until the resource reports want and the
// runtime reports no operation in flight. The runtime clears its running
// map after persisting the terminal state, so "no running" implies the
// state is already durable.
func waitForResourceSettled(t *testing.T, env *testEnv, resourceID, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		rec := env.request(t, http.MethodGet, "/v1/resources/"+resourceID, nil)
		if rec.Code == http.StatusOK {
			var body struct {
				Resource struct {
					State string `json:"state"`
				} `json:"resource"`
			}
			decodeBody(t, rec, &body)
			if body.Resource.State == want {
				if _, running := env.kernel.ResourceRuntime.GetRunning(context.Background(), resourceID); !running {
					return
				}
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("resource %s never reached state %s", resourceID, want)
}

// ---------------------------------------------------------------------------
// Auth
// ---------------------------------------------------------------------------

func TestV12RoutesRequireAuthorization(t *testing.T) {
	env := newTestEnv(t)

	req := httptest.NewRequest(http.MethodGet, "/v1/contracts", nil)
	rec := httptest.NewRecorder()
	env.srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /v1/contracts: got %d, want 401", rec.Code)
	}
	if code := errorCode(t, rec); code != "missing_token" {
		t.Fatalf("unauthenticated error code: got %q, want missing_token", code)
	}

	req = httptest.NewRequest(http.MethodPost, "/v1/resources", bytes.NewReader([]byte(`{}`)))
	rec = httptest.NewRecorder()
	env.srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /v1/resources: got %d, want 401", rec.Code)
	}
}

// ---------------------------------------------------------------------------
// Discovery: contracts
// ---------------------------------------------------------------------------

func TestContractsDiscovery(t *testing.T) {
	dir := t.TempDir()
	specs := dir + "/resources"
	if err := os.MkdirAll(specs, 0o755); err != nil {
		t.Fatalf("mkdir specs: %v", err)
	}
	contract := "kind: orion.io/test.widget\nversion: v1\nproperties:\n  size:\n    type: integer\n"
	if err := os.WriteFile(specs+"/widget.yaml", []byte(contract), 0o644); err != nil {
		t.Fatalf("write contract: %v", err)
	}
	t.Setenv("ORION_CONTRACTS_DIR", dir)

	env := newTestEnv(t)

	rec := env.request(t, http.MethodGet, "/v1/contracts", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/contracts: got %d (%s)", rec.Code, rec.Body.String())
	}
	var list struct {
		Contracts []contractSummary `json:"contracts"`
	}
	decodeBody(t, rec, &list)
	if len(list.Contracts) != 1 {
		t.Fatalf("contracts: got %d entries, want 1 (%s)", len(list.Contracts), rec.Body.String())
	}
	summary := list.Contracts[0]
	if summary.Kind != "orion.io/test.widget" || summary.Version != "v1" || summary.Type != "resource" || summary.PackageID != "orion.io" {
		t.Fatalf("unexpected contract summary: %+v", summary)
	}

	rec = env.request(t, http.MethodGet, "/v1/contracts/orion.io/test.widget/v1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET contract detail: got %d (%s)", rec.Code, rec.Body.String())
	}
	var detail struct {
		Contract contractDetail `json:"contract"`
	}
	decodeBody(t, rec, &detail)
	if detail.Contract.Kind != "orion.io/test.widget" {
		t.Fatalf("unexpected contract detail: %+v", detail.Contract)
	}
	if detail.Contract.Definition == nil {
		t.Fatalf("contract detail has no definition: %s", rec.Body.String())
	}

	rec = env.request(t, http.MethodGet, "/v1/contracts/orion.io/missing/v1", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET unknown contract: got %d, want 404", rec.Code)
	}
	if code := errorCode(t, rec); code != "contract_not_found" {
		t.Fatalf("unknown contract code: got %q", code)
	}
}

// ---------------------------------------------------------------------------
// Discovery: plugins
// ---------------------------------------------------------------------------

func TestPluginsRegistrationLifecycle(t *testing.T) {
	env := newTestEnv(t)

	manifest := map[string]any{
		"name":    "lifecycle-plugin",
		"version": "1.0.0",
		"requires": []map[string]any{
			{"kind": "orion.io/dep.service", "version": "v1"},
		},
		"implements": []map[string]any{
			{"kind": "orion.io/test.widget", "version": "v1"},
		},
	}
	pluginID := registerPlugin(t, env, manifest)

	rec := env.request(t, http.MethodGet, "/v1/plugins", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/plugins: got %d", rec.Code)
	}
	var list struct {
		Plugins []pluginView `json:"plugins"`
	}
	decodeBody(t, rec, &list)
	if len(list.Plugins) != 1 {
		t.Fatalf("plugins: got %d, want 1", len(list.Plugins))
	}
	view := list.Plugins[0]
	if view.PluginID != pluginID || view.Name != "lifecycle-plugin" || view.Endpoint != "127.0.0.1:1" {
		t.Fatalf("unexpected plugin view: %+v", view)
	}
	if view.Health.State != "UNKNOWN" {
		t.Fatalf("fresh plugin health: got %q, want UNKNOWN", view.Health.State)
	}
	if view.Health.LastCheck != nil {
		t.Fatalf("fresh plugin lastCheck: got %v, want null", view.Health.LastCheck)
	}
	if len(view.UnmetRequires) != 1 || view.UnmetRequires[0] != "orion.io/dep.service@v1" {
		t.Fatalf("unmetRequires: got %v", view.UnmetRequires)
	}

	rec = env.request(t, http.MethodGet, "/v1/plugins/"+pluginID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/plugins/{id}: got %d", rec.Code)
	}
	var detail struct {
		Plugin pluginView `json:"plugin"`
	}
	decodeBody(t, rec, &detail)
	if detail.Plugin.PluginID != pluginID {
		t.Fatalf("unexpected plugin detail: %+v", detail.Plugin)
	}

	rec = env.request(t, http.MethodGet, "/v1/plugins/does-not-exist", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET unknown plugin: got %d, want 404", rec.Code)
	}

	rec = env.request(t, http.MethodDelete, "/v1/plugins/"+pluginID, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /v1/plugins/{id}: got %d (%s)", rec.Code, rec.Body.String())
	}
	rec = env.request(t, http.MethodGet, "/v1/plugins/"+pluginID, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET deleted plugin: got %d, want 404", rec.Code)
	}

	// Validation errors are 400 with the registry message.
	rec = env.request(t, http.MethodPost, "/v1/plugins", map[string]any{
		"name":     "broken",
		"version":  "1.0.0",
		"endpoint": "127.0.0.1:1",
		"manifest": map[string]any{
			"implements": []map[string]any{{"kind": "not-a-kind", "version": "v1"}},
		},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST invalid plugin: got %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_plugin" {
		t.Fatalf("invalid plugin code: got %q", code)
	}
}

// ---------------------------------------------------------------------------
// Discovery: services, capabilities and providers
// ---------------------------------------------------------------------------

func TestServicesAndCapabilitiesDiscovery(t *testing.T) {
	env := newTestEnv(t)

	manifest := map[string]any{
		"name":    "catalog-plugin",
		"version": "1.0.0",
		"implements": []map[string]any{
			{
				"kind":    "orion.io/test.widget",
				"version": "v1",
				"capabilities": map[string]any{
					"maxSize": 100,
					"iops":    1000,
				},
			},
		},
		"implementsServices": []map[string]any{
			{"kind": "orion.io/test.echo", "version": "v1", "methods": []string{"ping"}},
		},
	}
	pluginID := registerPlugin(t, env, manifest)

	rec := env.request(t, http.MethodGet, "/v1/services", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/services: got %d", rec.Code)
	}
	var services struct {
		Services []serviceView `json:"services"`
	}
	decodeBody(t, rec, &services)
	if len(services.Services) != 1 {
		t.Fatalf("services: got %d, want 1 (%s)", len(services.Services), rec.Body.String())
	}
	svc := services.Services[0]
	if svc.Kind != "orion.io/test.echo" || svc.Version != "v1" {
		t.Fatalf("unexpected service: %+v", svc)
	}
	if len(svc.Plugins) != 1 || svc.Plugins[0] != pluginID {
		t.Fatalf("service plugins: got %v, want [%s]", svc.Plugins, pluginID)
	}

	rec = env.request(t, http.MethodGet, "/v1/capabilities", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/capabilities: got %d", rec.Code)
	}
	var capabilities struct {
		Capabilities []capabilityView `json:"capabilities"`
	}
	decodeBody(t, rec, &capabilities)
	if len(capabilities.Capabilities) != 1 {
		t.Fatalf("capabilities: got %d, want 1 (%s)", len(capabilities.Capabilities), rec.Body.String())
	}
	entry := capabilities.Capabilities[0]
	if entry.Kind != "orion.io/test.widget" || entry.Version != "v1" {
		t.Fatalf("unexpected capability entry: %+v", entry)
	}
	if entry.Capabilities["maxSize"] != float64(100) || entry.Capabilities["iops"] != float64(1000) {
		t.Fatalf("unexpected capabilities map: %+v", entry.Capabilities)
	}
}

func TestProvidersLifecycle(t *testing.T) {
	env := newTestEnv(t)

	pluginID := registerPlugin(t, env, map[string]any{
		"name":    "provider-plugin",
		"version": "1.0.0",
		"implements": []map[string]any{
			{"kind": "orion.io/test.widget", "version": "v1"},
		},
	})

	rec := env.request(t, http.MethodPost, "/v1/providers", map[string]any{
		"providerId": "prov-1",
		"pluginId":   pluginID,
		"nodeId":     "node-1",
		"endpoint":   "127.0.0.1:9000",
		"config":     map[string]any{"backend": "memory"},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/providers: got %d (%s)", rec.Code, rec.Body.String())
	}
	var created struct {
		Provider domain.Provider `json:"provider"`
	}
	decodeBody(t, rec, &created)
	if created.Provider.ProviderID != "prov-1" || created.Provider.PluginID != pluginID {
		t.Fatalf("unexpected provider: %+v", created.Provider)
	}
	if created.Provider.AdministrativeState != domain.ProviderStateEnabled {
		t.Fatalf("provider administrative state: %s", created.Provider.AdministrativeState)
	}

	// Duplicate provider ids are a conflict.
	rec = env.request(t, http.MethodPost, "/v1/providers", map[string]any{
		"providerId": "prov-1",
		"pluginId":   pluginID,
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate provider: got %d, want 409", rec.Code)
	}
	// Missing identifiers are a validation error.
	rec = env.request(t, http.MethodPost, "/v1/providers", map[string]any{"nodeId": "node-1"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("provider without ids: got %d, want 400", rec.Code)
	}

	rec = env.request(t, http.MethodGet, "/v1/providers", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/providers: got %d", rec.Code)
	}
	var list struct {
		Providers []domain.Provider `json:"providers"`
	}
	decodeBody(t, rec, &list)
	if len(list.Providers) != 1 || list.Providers[0].ProviderID != "prov-1" {
		t.Fatalf("providers list: got %d entries (%s)", len(list.Providers), rec.Body.String())
	}

	rec = env.request(t, http.MethodDelete, "/v1/providers/prov-1", nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /v1/providers/{id}: got %d (%s)", rec.Code, rec.Body.String())
	}
	rec = env.request(t, http.MethodDelete, "/v1/providers/prov-1", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("DELETE missing provider: got %d, want 404", rec.Code)
	}
	rec = env.request(t, http.MethodGet, "/v1/providers", nil)
	decodeBody(t, rec, &list)
	if len(list.Providers) != 0 {
		t.Fatalf("providers after delete: got %d, want 0", len(list.Providers))
	}
}

// ---------------------------------------------------------------------------
// Resources and operations
// ---------------------------------------------------------------------------

func TestResourcesLifecycle(t *testing.T) {
	env := newTestEnv(t)
	resourceID, client := setupResourceFixture(t, env, "idem-create-1")

	// The same Idempotency-Key resolves to the same resource.
	rec := env.requestWithHeaders(t, http.MethodPost, "/v1/resources", map[string]any{
		"kind":       "orion.io/test.widget",
		"version":    "v1",
		"providerId": "prov-test",
		"projectId":  testProjectID,
		"spec":       map[string]any{"size": 1},
	}, map[string]string{"Idempotency-Key": "idem-create-1"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("replayed POST /v1/resources: got %d (%s)", rec.Code, rec.Body.String())
	}
	var replay struct {
		Resource struct {
			ID string `json:"id"`
		} `json:"resource"`
	}
	decodeBody(t, rec, &replay)
	if replay.Resource.ID != resourceID {
		t.Fatalf("idempotent create: got %s, want %s", replay.Resource.ID, resourceID)
	}
	if rec.Header().Get("Idempotency-Key") != "idem-create-1" {
		t.Fatalf("idempotency header not echoed: %q", rec.Header().Get("Idempotency-Key"))
	}

	// List by kind and by project.
	rec = env.request(t, http.MethodGet, "/v1/resources?kind=orion.io/test.widget", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/resources: got %d", rec.Code)
	}
	var list struct {
		Resources []struct {
			ID string `json:"id"`
		} `json:"resources"`
	}
	decodeBody(t, rec, &list)
	if len(list.Resources) != 1 || list.Resources[0].ID != resourceID {
		t.Fatalf("resource list: got %d entries (%s)", len(list.Resources), rec.Body.String())
	}
	rec = env.request(t, http.MethodGet, "/v1/resources?projectId="+testProjectID+"&kind=orion.io/test.widget", nil)
	decodeBody(t, rec, &list)
	if len(list.Resources) != 1 {
		t.Fatalf("project-filtered list: got %d entries", len(list.Resources))
	}

	// Detail.
	rec = env.request(t, http.MethodGet, "/v1/resources/"+resourceID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/resources/{id}: got %d", rec.Code)
	}
	var detail struct {
		Resource struct {
			ID         string `json:"id"`
			TenantID   string `json:"tenantId"`
			ProjectID  string `json:"projectId"`
			State      string `json:"state"`
			Generation int64  `json:"generation"`
		} `json:"resource"`
	}
	decodeBody(t, rec, &detail)
	if detail.Resource.ID != resourceID || detail.Resource.State != "AVAILABLE" {
		t.Fatalf("unexpected resource detail: %+v", detail.Resource)
	}
	if detail.Resource.TenantID != testProjectID || detail.Resource.ProjectID != testProjectID {
		t.Fatalf("tenant/project not derived from auth: %+v", detail.Resource)
	}
	rec = env.request(t, http.MethodGet, "/v1/resources/does-not-exist", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET unknown resource: got %d, want 404", rec.Code)
	}

	// Patch (state is AVAILABLE once the create settles).
	rec = env.request(t, http.MethodPatch, "/v1/resources/"+resourceID, map[string]any{
		"spec": map[string]any{"size": 2},
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("PATCH /v1/resources/{id}: got %d (%s)", rec.Code, rec.Body.String())
	}
	waitForResourceSettled(t, env, resourceID, "AVAILABLE")
	rec = env.request(t, http.MethodGet, "/v1/resources/"+resourceID, nil)
	decodeBody(t, rec, &detail)
	if detail.Resource.Generation < 2 {
		t.Fatalf("patch did not bump the generation: %+v", detail.Resource)
	}

	// Generic action: 202 started, dispatched to the plugin client.
	before := client.callCount()
	rec = env.request(t, http.MethodPost, "/v1/resources/"+resourceID+"/actions/resize", map[string]any{
		"spec": map[string]any{"size": 3},
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST action: got %d (%s)", rec.Code, rec.Body.String())
	}
	var started struct {
		Started bool `json:"started"`
	}
	decodeBody(t, rec, &started)
	if !started.Started {
		t.Fatalf("action response: %+v", started)
	}
	waitForResourceSettled(t, env, resourceID, "AVAILABLE")
	if client.callCount() <= before {
		t.Fatalf("action never reached the plugin client")
	}
	if op := client.lastOperation(); op != "resize" {
		t.Fatalf("plugin received operation %q, want resize", op)
	}

	// Delete: 202, then a second delete is a conflict.
	rec = env.request(t, http.MethodDelete, "/v1/resources/"+resourceID, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("DELETE /v1/resources/{id}: got %d (%s)", rec.Code, rec.Body.String())
	}
	rec = env.request(t, http.MethodDelete, "/v1/resources/"+resourceID, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("second DELETE: got %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "already_deleted" {
		t.Fatalf("second DELETE code: got %q", code)
	}
}

func TestOperationsLookupAndCancel(t *testing.T) {
	env := newTestEnv(t)
	resourceID, _ := setupResourceFixture(t, env, "idem-op-1")

	// The create operation is recorded synchronously under the request key.
	operation, err := env.kernel.OperationService.GetByIdempotencyKey(context.Background(), "idem-op-1")
	if err != nil {
		t.Fatalf("get operation by idempotency key: %v", err)
	}
	if operation.Resource != resourceID {
		t.Fatalf("operation resource: got %s, want %s", operation.Resource, resourceID)
	}

	rec := env.request(t, http.MethodGet, "/v1/operations/"+operation.OperationID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/operations/{id}: got %d (%s)", rec.Code, rec.Body.String())
	}
	var detail struct {
		Operation domain.Operation `json:"operation"`
	}
	decodeBody(t, rec, &detail)
	if detail.Operation.OperationID != operation.OperationID {
		t.Fatalf("unexpected operation: %+v", detail.Operation)
	}
	if detail.Operation.State != domain.OperationStateSucceeded {
		t.Fatalf("operation state: got %s, want SUCCEEDED", detail.Operation.State)
	}

	// Unknown operations answer 404 on both lookup and cancel.
	rec = env.request(t, http.MethodGet, "/v1/operations/unknown-op", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET unknown operation: got %d, want 404", rec.Code)
	}
	rec = env.request(t, http.MethodPost, "/v1/operations/unknown-op/cancel", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cancel unknown operation: got %d, want 404", rec.Code)
	}

	// A finished operation cannot be cancelled.
	rec = env.request(t, http.MethodPost, "/v1/operations/"+operation.OperationID+"/cancel", nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("cancel finished operation: got %d, want 409 (%s)", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec); code != "invalid_state" {
		t.Fatalf("cancel finished operation code: got %q", code)
	}
}

// ---------------------------------------------------------------------------
// Services and workflows
// ---------------------------------------------------------------------------

func TestServiceInvocation(t *testing.T) {
	env := newTestEnv(t)

	pluginID := registerPlugin(t, env, map[string]any{
		"name":    "echo-plugin",
		"version": "1.0.0",
		"implementsServices": []map[string]any{
			{"kind": "orion.io/test.echo", "version": "v1", "methods": []string{"ping"}},
		},
	})
	client := useFakeClient(t, env, pluginID, &coreplugins.InvokeResponse{
		Success: true,
		Output:  json.RawMessage(`{"pong":true}`),
	})

	rec := env.request(t, http.MethodPost, "/v1/services/orion.io/test.echo/v1/invoke/ping", map[string]any{
		"input":    map[string]any{"hello": "world"},
		"metadata": map[string]string{"trace": "abc"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST invoke: got %d (%s)", rec.Code, rec.Body.String())
	}
	var body struct {
		Success bool            `json:"success"`
		Result  json.RawMessage `json:"result"`
		Error   *ErrorDetail    `json:"error"`
	}
	decodeBody(t, rec, &body)
	if !body.Success {
		t.Fatalf("invoke not successful: %s", rec.Body.String())
	}
	if body.Error != nil {
		t.Fatalf("invoke error: %+v", body.Error)
	}
	if string(body.Result) != `{"pong":true}` {
		t.Fatalf("invoke result: %s", body.Result)
	}
	if client.callCount() != 1 {
		t.Fatalf("plugin calls: got %d, want 1", client.callCount())
	}
	call := client.lastCall(t)
	if call.Kind != "orion.io/test.echo" || call.Version != "v1" || call.Operation != "ping" {
		t.Fatalf("unexpected invoke request: %+v", call)
	}
	if call.Metadata["orion-caller-plugin"] != "" {
		t.Fatalf("core caller must be empty, got %q", call.Metadata["orion-caller-plugin"])
	}

	// No implementation for the contract: 404.
	rec = env.request(t, http.MethodPost, "/v1/services/orion.io/absent/v1/invoke/ping", map[string]any{
		"input": map[string]any{},
	})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("invoke without implementation: got %d, want 404 (%s)", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec); code != "no_implementation" {
		t.Fatalf("invoke without implementation code: got %q", code)
	}
}

func TestWorkflowExecutions(t *testing.T) {
	env := newTestEnv(t)

	pluginID := registerPlugin(t, env, map[string]any{
		"name":    "flow-plugin",
		"version": "1.0.0",
		"implementsWorkflows": []map[string]any{
			{"kind": "orion.io/test.flow", "version": "v1", "operations": []string{"run"}},
		},
	})
	client := useFakeClient(t, env, pluginID, &coreplugins.InvokeResponse{
		Success: true,
		Output:  json.RawMessage(`{"steps":1}`),
	})

	rec := env.request(t, http.MethodPost, "/v1/workflows/orion.io/test.flow/v1/executions", map[string]any{
		"operation": "run",
		"input":     map[string]any{"depth": 1},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST execution: got %d (%s)", rec.Code, rec.Body.String())
	}
	var started struct {
		ExecutionID string          `json:"executionId"`
		State       string          `json:"state"`
		Success     bool            `json:"success"`
		Result      json.RawMessage `json:"result"`
		Error       *ErrorDetail    `json:"error"`
	}
	decodeBody(t, rec, &started)
	if started.ExecutionID == "" || len(started.ExecutionID) != len("exec-")+8 {
		t.Fatalf("execution id: %q", started.ExecutionID)
	}
	if started.State != "SUCCEEDED" || !started.Success || started.Error != nil {
		t.Fatalf("unexpected execution response: %+v", started)
	}
	if string(started.Result) != `{"steps":1}` {
		t.Fatalf("execution result: %s", started.Result)
	}
	if client.callCount() != 1 {
		t.Fatalf("plugin calls: got %d, want 1", client.callCount())
	}

	// The stored record is readable...
	rec = env.request(t, http.MethodGet, "/v1/executions/"+started.ExecutionID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET execution: got %d (%s)", rec.Code, rec.Body.String())
	}
	var record ExecutionRecord
	decodeBody(t, rec, &record)
	if record.ExecutionID != started.ExecutionID || record.State != "SUCCEEDED" || record.Kind != "orion.io/test.flow" {
		t.Fatalf("unexpected execution record: %+v", record)
	}
	if record.Operation != "run" || record.CreatedAt.IsZero() {
		t.Fatalf("execution record incomplete: %+v", record)
	}

	// ...cancel always reports COMPLETED because the v12 runtime is
	// synchronous (asynchronous execution is a future milestone)...
	rec = env.request(t, http.MethodPost, "/v1/executions/"+started.ExecutionID+"/cancel", nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("cancel execution: got %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "COMPLETED" {
		t.Fatalf("cancel execution code: got %q, want COMPLETED", code)
	}

	// ...and unknown executions are 404.
	rec = env.request(t, http.MethodGet, "/v1/executions/exec-deadbeef", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET unknown execution: got %d, want 404", rec.Code)
	}
	rec = env.request(t, http.MethodPost, "/v1/executions/exec-deadbeef/cancel", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cancel unknown execution: got %d, want 404", rec.Code)
	}

	// A workflow nobody implements answers 404 without creating a record.
	rec = env.request(t, http.MethodPost, "/v1/workflows/orion.io/absent/v1/executions", map[string]any{
		"operation": "run",
	})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("execute absent workflow: got %d, want 404 (%s)", rec.Code, rec.Body.String())
	}
	// A missing operation is a validation error.
	rec = env.request(t, http.MethodPost, "/v1/workflows/orion.io/test.flow/v1/executions", map[string]any{
		"input": map[string]any{},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("execution without operation: got %d, want 400", rec.Code)
	}
}
