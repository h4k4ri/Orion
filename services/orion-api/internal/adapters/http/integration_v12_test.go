package httpadapter

// integration_v12_test.go is the Phase 5d end-to-end suite: it wires the
// real v12 HTTP handler, the in-memory microkernel (no ORION_DB_DSN), the
// service bus, the plugin registry, the supervisor and REAL in-process
// plugins served over the SDK gRPC protocol (plugin.NewServer), then drives
// discovery, invocation, inter-plugin authorization, provisioning and tenant
// isolation through the public API. No plugin client is faked here: every
// plugin call crosses the loopback gRPC protocol and is recorded by the
// plugin handlers themselves, which is the evidence that the round trip is
// real.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/horizon/orion/core/domain"
	coreplugins "github.com/horizon/orion/core/services/plugin_registry"
	"github.com/horizon/orion/core/services/servicebus"
	"github.com/horizon/orion/libs/go/kit/authn"
	"github.com/horizon/orion/sdk/go/plugin"
	"github.com/horizon/orion/services/orion-api/internal/application"
	"github.com/horizon/orion/services/orion-api/internal/kernel"
)

const (
	otherTenantToken = "other-tenant-token"
	otherProjectID   = "proj-2"
)

// ---------------------------------------------------------------------------
// Harness
// ---------------------------------------------------------------------------

type integrationEnv struct {
	kernel *kernel.Kernel
	// srv is the handler authenticated as the primary project token.
	srv http.Handler
	// other is a second handler over the same kernel authenticated with a
	// token scoped to another project (tenant isolation checks).
	other http.Handler
}

// officialSpecsDir resolves contracts/specs/v1 from this source file, so the
// check does not depend on the process working directory.
func officialSpecsDir(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	dir, err := filepath.Abs(filepath.Join(filepath.Dir(thisFile), "..", "..", "..", "..", "..", "contracts", "specs", "v1"))
	if err != nil {
		t.Fatalf("resolve official contracts dir: %v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("official contracts specs dir %s: %v", dir, err)
	}
	return dir
}

// newIntegrationEnv boots the kernel on the in-memory store with the official
// contract specs loaded, and mounts two handlers over it: one for the primary
// project token and one for a foreign project token.
func newIntegrationEnv(t *testing.T) *integrationEnv {
	t.Helper()
	t.Setenv("ORION_DB_DSN", "")
	t.Setenv("ORION_CONTRACTS_DIR", officialSpecsDir(t))

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	k, err := kernel.New(context.Background(), logger)
	if err != nil {
		t.Fatalf("kernel.New: %v", err)
	}
	t.Cleanup(func() { _ = k.Shutdown(context.Background()) })

	service := application.NewService(nil, nil, stubOperationClient{})
	primary := NewHandler(logger, service, fakeValidator{token: testTokenValue()}, k)
	foreign := NewHandler(logger, service, fakeValidator{token: otherTenantTokenValue()}, k)
	return &integrationEnv{kernel: k, srv: primary.Routes(), other: foreign.Routes()}
}

// otherTenantTokenValue is the token of a different project scope; the tenant
// of the primary fixtures is testProjectID (proj-1).
func otherTenantTokenValue() authn.Token {
	return authn.Token{
		Value: otherTenantToken,
		Actor: authn.Actor{
			UserID:   "user-2",
			Username: "intruder",
			Roles:    []authn.Role{authn.RoleAdmin},
			Scope:    authn.Scope{Type: authn.ScopeTypeProject, ProjectID: otherProjectID},
		},
	}
}

func (e *integrationEnv) request(t *testing.T, method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return e.requestWithHeaders(t, method, target, body, nil)
}

func (e *integrationEnv) requestWithHeaders(t *testing.T, method, target string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	return serveRequest(t, e.srv, testToken, method, target, body, headers)
}

// requestAs issues a request against an arbitrary handler with an arbitrary
// bearer token (used for the foreign-tenant handler).
func requestAs(t *testing.T, h http.Handler, token, method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return serveRequest(t, h, token, method, target, body, nil)
}

func serveRequest(t *testing.T, h http.Handler, token, method, target string, body any, headers map[string]string) *httptest.ResponseRecorder {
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
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// ---------------------------------------------------------------------------
// In-process plugin servers (real gRPC over loopback)
// ---------------------------------------------------------------------------

// startInProcessPlugin serves p with plugin.NewServer on a free loopback
// port. The port is reserved first (listen :0, capture, close) and the
// helper retries up to 3 times if the port is stolen between the close and
// the server's own listen. The returned endpoint is what gets registered
// with the API. Cleanup cancels the serve context and fails the test when
// the server goroutine does not terminate.
func startInProcessPlugin(t *testing.T, p *plugin.Plugin) string {
	t.Helper()
	lastErr := errors.New("plugin server was never started")
	for attempt := 1; attempt <= 3; attempt++ {
		endpoint, cancel, done, err := tryStartPluginServer(p)
		if err != nil {
			lastErr = err
			continue
		}
		t.Cleanup(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Errorf("plugin server on %s did not stop within 5s", endpoint)
			}
		})
		return endpoint
	}
	t.Fatalf("could not start in-process plugin server after 3 attempts: %v", lastErr)
	return ""
}

func tryStartPluginServer(p *plugin.Plugin) (string, context.CancelFunc, chan error, error) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, nil, errors.New("reserve loopback port: " + err.Error())
	}
	addr := lis.Addr().String()
	// The listener is handed to the plugin server, which re-opens the same
	// address; the readiness loop below detects a lost race.
	_ = lis.Close()

	ctx, cancel := context.WithCancel(context.Background())
	srv := plugin.NewServer(p, addr)
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case serveErr := <-done:
			cancel()
			return "", nil, nil, errors.New("serve on " + addr + ": " + serveErr.Error())
		default:
		}
		conn, dialErr := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			return addr, cancel, done, nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	return "", nil, nil, errors.New("plugin server on " + addr + " not accepting connections within 2s")
}

// ---------------------------------------------------------------------------
// Plugin fixtures
// ---------------------------------------------------------------------------

// pluginCall is one invocation the plugin handler observed. It is written
// from the gRPC serve goroutine and read from the test goroutine under the
// callLog mutex.
type pluginCall struct {
	Kind      string
	Version   string
	Operation string
	Caller    string
	Payload   string
}

type callLog struct {
	mu    sync.Mutex
	calls []pluginCall
}

func (l *callLog) add(c pluginCall) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, c)
}

func (l *callLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.calls)
}

func (l *callLog) last(t *testing.T) pluginCall {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.calls) == 0 {
		t.Fatal("plugin recorded no calls")
	}
	return l.calls[len(l.calls)-1]
}

// newBillingPlugin is the provider plugin: service orion.io/billing.report@v1
// and resource orion.io/billing.account@v1 with the create operation.
func newBillingPlugin(t *testing.T, log *callLog) *plugin.Plugin {
	t.Helper()
	p := plugin.New(plugin.Config{
		ID: "billing-plugin", Name: "billing-plugin", Version: "1.0.0", Vendor: "orion.test",
	})
	err := p.Resource("orion.io/billing.account", "v1").
		Handle("create", func(_ context.Context, req *plugin.ResourceRequest) (*plugin.ResourceResponse, error) {
			log.add(pluginCall{
				Kind: "orion.io/billing.account", Version: "v1",
				Operation: req.Operation, Payload: string(req.Payload),
			})
			return &plugin.ResourceResponse{Success: true, Result: []byte(`{"id":"acc-1"}`)}, nil
		}).
		Register()
	if err != nil {
		t.Fatalf("register billing resource: %v", err)
	}
	err = p.Service("orion.io/billing.report", "v1").
		Handle("getProjectCosts", func(_ context.Context, req *plugin.ServiceRequest) (*plugin.ServiceResponse, error) {
			log.add(pluginCall{
				Kind: req.Service, Version: req.Version, Operation: req.Method,
				Caller: req.Metadata["orion-caller-plugin"], Payload: string(req.Payload),
			})
			return &plugin.ServiceResponse{
				Success: true,
				Result:  []byte(`{"totalCost":42.5,"currency":"USD"}`),
			}, nil
		}).
		Register()
	if err != nil {
		t.Fatalf("register billing service: %v", err)
	}
	return p
}

// newCallerPlugin provides community.example/echo.service@v1 and declares
// Requires on the billing report service, so the service bus authorizes it.
func newCallerPlugin(t *testing.T, log *callLog) *plugin.Plugin {
	t.Helper()
	p := plugin.New(plugin.Config{
		ID: "caller-plugin", Name: "caller-plugin", Version: "1.0.0", Vendor: "orion.test",
	})
	err := p.Service("community.example/echo.service", "v1").
		Handle("ping", func(_ context.Context, _ *plugin.ServiceRequest) (*plugin.ServiceResponse, error) {
			log.add(pluginCall{Kind: "community.example/echo.service", Version: "v1", Operation: "ping"})
			return &plugin.ServiceResponse{Success: true, Result: []byte(`{"pong":true}`)}, nil
		}).
		Register()
	if err != nil {
		t.Fatalf("register caller service: %v", err)
	}
	p.Requires("orion.io/billing.report", "v1")
	return p
}

// newIntruderPlugin provides its own service but declares no requires, so
// the service bus must refuse its attempts to invoke the billing service.
func newIntruderPlugin(t *testing.T, log *callLog) *plugin.Plugin {
	t.Helper()
	p := plugin.New(plugin.Config{
		ID: "intruder-plugin", Name: "intruder-plugin", Version: "1.0.0", Vendor: "orion.test",
	})
	err := p.Service("community.example/intruder.service", "v1").
		Handle("ping", func(_ context.Context, _ *plugin.ServiceRequest) (*plugin.ServiceResponse, error) {
			log.add(pluginCall{Kind: "community.example/intruder.service", Version: "v1", Operation: "ping"})
			return &plugin.ServiceResponse{Success: true, Result: []byte(`{"pong":true}`)}, nil
		}).
		Register()
	if err != nil {
		t.Fatalf("register intruder service: %v", err)
	}
	return p
}

// registerRealPlugin POSTs the plugin manifest (p.Manifest()) and the live
// endpoint of the in-process server, returning the assigned plugin id.
func registerRealPlugin(t *testing.T, env *integrationEnv, p *plugin.Plugin, endpoint string) string {
	t.Helper()
	cfg := p.GetConfig()
	rec := env.request(t, http.MethodPost, "/v1/plugins", map[string]any{
		"name":     cfg.Name,
		"version":  cfg.Version,
		"vendor":   cfg.Vendor,
		"endpoint": endpoint,
		"manifest": p.Manifest(),
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/plugins (%s): got %d (%s)", cfg.Name, rec.Code, rec.Body.String())
	}
	var body struct {
		PluginID string `json:"pluginId"`
	}
	decodeBody(t, rec, &body)
	if body.PluginID == "" {
		t.Fatalf("POST /v1/plugins (%s) returned no pluginId: %s", cfg.Name, rec.Body.String())
	}
	return body.PluginID
}

// waitForAvailableResource polls the public API until the resource reports
// AVAILABLE and the runtime has no operation in flight (5s budget).
func waitForAvailableResource(t *testing.T, env *integrationEnv, resourceID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rec := env.request(t, http.MethodGet, "/v1/resources/"+resourceID, nil)
		if rec.Code == http.StatusOK {
			var body struct {
				Resource struct {
					State string `json:"state"`
				} `json:"resource"`
			}
			decodeBody(t, rec, &body)
			if body.Resource.State == "AVAILABLE" {
				if _, running := env.kernel.ResourceRuntime.GetRunning(context.Background(), resourceID); !running {
					return
				}
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("resource %s never became AVAILABLE within 5s", resourceID)
}

// ---------------------------------------------------------------------------
// (a)-(e) registration, discovery, real invocation, supervisor, bus auth
// ---------------------------------------------------------------------------

func TestIntegrationRealPluginsEndToEnd(t *testing.T) {
	env := newIntegrationEnv(t)

	billingLog := &callLog{}
	callerLog := &callLog{}
	intruderLog := &callLog{}

	billing := newBillingPlugin(t, billingLog)
	caller := newCallerPlugin(t, callerLog)
	intruder := newIntruderPlugin(t, intruderLog)

	billingEndpoint := startInProcessPlugin(t, billing)
	callerEndpoint := startInProcessPlugin(t, caller)
	intruderEndpoint := startInProcessPlugin(t, intruder)

	billingID := registerRealPlugin(t, env, billing, billingEndpoint)
	callerID := registerRealPlugin(t, env, caller, callerEndpoint)
	intruderID := registerRealPlugin(t, env, intruder, intruderEndpoint)

	// (a) Registration: the three plugins are listed with their live
	// endpoint and the initial UNKNOWN health state.
	rec := env.request(t, http.MethodGet, "/v1/plugins", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/plugins: got %d (%s)", rec.Code, rec.Body.String())
	}
	var pluginList struct {
		Plugins []pluginView `json:"plugins"`
	}
	decodeBody(t, rec, &pluginList)
	if len(pluginList.Plugins) != 3 {
		t.Fatalf("plugins: got %d entries, want 3 (%s)", len(pluginList.Plugins), rec.Body.String())
	}
	byID := make(map[string]pluginView, len(pluginList.Plugins))
	for _, view := range pluginList.Plugins {
		byID[view.PluginID] = view
	}
	for id, wantEndpoint := range map[string]string{
		billingID:  billingEndpoint,
		callerID:   callerEndpoint,
		intruderID: intruderEndpoint,
	} {
		view, ok := byID[id]
		if !ok {
			t.Fatalf("plugin %s missing from GET /v1/plugins", id)
		}
		if view.Endpoint != wantEndpoint {
			t.Fatalf("plugin %s endpoint: got %q, want %q", id, view.Endpoint, wantEndpoint)
		}
		if view.Health.State != "UNKNOWN" {
			t.Fatalf("plugin %s health before first check: got %q, want UNKNOWN", id, view.Health.State)
		}
		if view.Health.LastCheck != nil {
			t.Fatalf("plugin %s lastCheck before first check: got %v, want null", id, view.Health.LastCheck)
		}
	}
	if len(byID[billingID].UnmetRequires) != 0 {
		t.Fatalf("billing plugin unmet requires: %v", byID[billingID].UnmetRequires)
	}
	// The caller registers after the billing plugin, so its requirement is
	// already satisfied at registration time.
	if got := byID[callerID].UnmetRequires; len(got) != 0 {
		t.Fatalf("caller unmet requires: got %v, want []", got)
	}

	// (b) Service discovery: the billing report service points at the
	// billing plugin.
	rec = env.request(t, http.MethodGet, "/v1/services", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/services: got %d (%s)", rec.Code, rec.Body.String())
	}
	var serviceList struct {
		Services []serviceView `json:"services"`
	}
	decodeBody(t, rec, &serviceList)
	if len(serviceList.Services) != 3 {
		t.Fatalf("services: got %d entries, want 3 (%s)", len(serviceList.Services), rec.Body.String())
	}
	var billingService *serviceView
	for i := range serviceList.Services {
		svc := &serviceList.Services[i]
		if svc.Kind == "orion.io/billing.report" && svc.Version == "v1" {
			billingService = svc
		}
	}
	if billingService == nil {
		t.Fatalf("orion.io/billing.report@v1 missing from services: %+v", serviceList.Services)
	}
	if len(billingService.Plugins) != 1 || billingService.Plugins[0] != billingID {
		t.Fatalf("billing service plugins: got %v, want [%s]", billingService.Plugins, billingID)
	}

	// (b) Contract discovery against the official specs directory.
	rec = env.request(t, http.MethodGet, "/v1/contracts", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/contracts: got %d (%s)", rec.Code, rec.Body.String())
	}
	var contractList struct {
		Contracts []contractSummary `json:"contracts"`
	}
	decodeBody(t, rec, &contractList)
	if len(contractList.Contracts) == 0 {
		t.Fatal("official contract registry is empty")
	}
	wantContracts := map[string]string{
		"orion.io/billing.report":  "service",
		"orion.io/billing.account": "resource",
	}
	for _, c := range contractList.Contracts {
		if wantType, ok := wantContracts[c.Kind]; ok && c.Version == "v1" {
			if c.Type != wantType {
				t.Fatalf("contract %s type: got %q, want %q", c.Kind, c.Type, wantType)
			}
			if c.PackageID != "orion.io" {
				t.Fatalf("contract %s package: got %q, want orion.io", c.Kind, c.PackageID)
			}
			delete(wantContracts, c.Kind)
		}
	}
	if len(wantContracts) != 0 {
		t.Fatalf("official contracts missing: %v", wantContracts)
	}
	rec = env.request(t, http.MethodGet, "/v1/contracts/orion.io/billing.report/v1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET contract detail: got %d (%s)", rec.Code, rec.Body.String())
	}
	var contractDetailBody struct {
		Contract contractDetail `json:"contract"`
	}
	decodeBody(t, rec, &contractDetailBody)
	if contractDetailBody.Contract.Definition == nil {
		t.Fatalf("billing report contract has no definition: %s", rec.Body.String())
	}

	// (c) Real invocation: the response crosses the gRPC protocol into the
	// in-process billing plugin.
	rec = env.request(t, http.MethodPost, "/v1/services/orion.io/billing.report/v1/invoke/getProjectCosts", map[string]any{
		"input": map[string]any{"projectId": testProjectID},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST invoke getProjectCosts: got %d (%s)", rec.Code, rec.Body.String())
	}
	var invoke struct {
		Success bool            `json:"success"`
		Result  json.RawMessage `json:"result"`
		Error   *ErrorDetail    `json:"error"`
	}
	decodeBody(t, rec, &invoke)
	if !invoke.Success || invoke.Error != nil {
		t.Fatalf("invoke not successful: %s", rec.Body.String())
	}
	var report struct {
		TotalCost float64 `json:"totalCost"`
		Currency  string  `json:"currency"`
	}
	if err := json.Unmarshal(invoke.Result, &report); err != nil {
		t.Fatalf("decode invoke result: %v", err)
	}
	if report.TotalCost != 42.5 || report.Currency != "USD" {
		t.Fatalf("invoke result: %+v, want {42.5 USD}", report)
	}
	// Evidence of the real round trip: the plugin handler itself recorded
	// exactly one call, dispatched by the SDK server over gRPC.
	if billingLog.count() != 1 {
		t.Fatalf("billing plugin recorded %d calls, want 1", billingLog.count())
	}
	call := billingLog.last(t)
	if call.Operation != "getProjectCosts" || call.Kind != "orion.io/billing.report" || call.Version != "v1" {
		t.Fatalf("billing plugin received unexpected call: %+v", call)
	}
	if call.Caller != "" {
		t.Fatalf("HTTP caller must be the core (empty plugin id), got %q", call.Caller)
	}

	// (d) Supervisor: one real health-check round over the three servers.
	checkCtx, cancelChecks := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelChecks()
	results := env.kernel.Supervisor.CheckOnce(checkCtx)
	if len(results) != 3 {
		t.Fatalf("supervisor checked %d plugins, want 3", len(results))
	}
	for _, result := range results {
		if result.State != coreplugins.HealthHealthy {
			t.Fatalf("supervisor health for %s: got %q (%s), want HEALTHY", result.PluginID, result.State, result.Message)
		}
	}
	rec = env.request(t, http.MethodGet, "/v1/plugins", nil)
	decodeBody(t, rec, &pluginList)
	if len(pluginList.Plugins) != 3 {
		t.Fatalf("plugins after check: got %d, want 3", len(pluginList.Plugins))
	}
	for _, view := range pluginList.Plugins {
		if view.Health.State != "HEALTHY" {
			t.Fatalf("plugin %s health after CheckOnce: got %q, want HEALTHY", view.PluginID, view.Health.State)
		}
		if view.Health.LastCheck == nil {
			t.Fatalf("plugin %s has no lastCheck after CheckOnce", view.PluginID)
		}
	}

	// (e) Inter-plugin authorization on the bus.
	resp, err := env.kernel.Bus.Invoke(checkCtx, servicebus.Caller{PluginID: callerID},
		"orion.io/billing.report", "v1", "getProjectCosts", json.RawMessage(`{"projectId":"proj-1"}`), nil)
	if err != nil {
		t.Fatalf("authorized caller invoke: %v", err)
	}
	if !resp.Success {
		t.Fatalf("authorized caller invoke not successful: %+v", resp)
	}
	var callerReport struct {
		TotalCost float64 `json:"totalCost"`
		Currency  string  `json:"currency"`
	}
	if err := json.Unmarshal(resp.Output, &callerReport); err != nil {
		t.Fatalf("decode caller invoke output: %v", err)
	}
	if callerReport.TotalCost != 42.5 || callerReport.Currency != "USD" {
		t.Fatalf("caller invoke output: %+v, want {42.5 USD}", callerReport)
	}
	if billingLog.count() != 2 {
		t.Fatalf("billing plugin recorded %d calls after caller invoke, want 2", billingLog.count())
	}
	if got := billingLog.last(t).Caller; got != callerID {
		t.Fatalf("billing plugin saw caller %q, want %q", got, callerID)
	}

	_, err = env.kernel.Bus.Invoke(checkCtx, servicebus.Caller{PluginID: intruderID},
		"orion.io/billing.report", "v1", "getProjectCosts", json.RawMessage(`{}`), nil)
	if !errors.Is(err, servicebus.ErrUnauthorized) {
		t.Fatalf("intruder invoke: got %v, want ErrUnauthorized", err)
	}
	if billingLog.count() != 2 {
		t.Fatalf("unauthorized invoke reached the plugin (%d calls, want 2)", billingLog.count())
	}

	resp, err = env.kernel.Bus.Invoke(checkCtx, servicebus.Caller{},
		"orion.io/billing.report", "v1", "getProjectCosts", json.RawMessage(`{}`), nil)
	if err != nil {
		t.Fatalf("core invoke: %v", err)
	}
	if !resp.Success {
		t.Fatalf("core invoke not successful: %+v", resp)
	}
	if billingLog.count() != 3 {
		t.Fatalf("billing plugin recorded %d calls after core invoke, want 3", billingLog.count())
	}
	if got := billingLog.last(t).Caller; got != "" {
		t.Fatalf("core caller must be empty, got %q", got)
	}
	// The plugins whose own services were never invoked stay untouched.
	if callerLog.count() != 0 || intruderLog.count() != 0 {
		t.Fatalf("unexpected calls: caller=%d intruder=%d", callerLog.count(), intruderLog.count())
	}
}

// ---------------------------------------------------------------------------
// (f)-(h) resource provisioning end to end through the real plugin
// ---------------------------------------------------------------------------

func TestIntegrationRealPluginResourceEndToEnd(t *testing.T) {
	env := newIntegrationEnv(t)

	billingLog := &callLog{}
	billing := newBillingPlugin(t, billingLog)
	endpoint := startInProcessPlugin(t, billing)
	billingID := registerRealPlugin(t, env, billing, endpoint)

	rec := env.request(t, http.MethodPost, "/v1/providers", map[string]any{
		"providerId": "prov-1",
		"pluginId":   billingID,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/providers: got %d (%s)", rec.Code, rec.Body.String())
	}

	// (f) Create: 202 immediately, then the runtime provisions the resource
	// by invoking the real plugin over gRPC.
	key := "idem-e2e-billing-1"
	createBody := map[string]any{
		"kind":       "orion.io/billing.account",
		"version":    "v1",
		"providerId": "prov-1",
		"projectId":  testProjectID,
		"spec":       map[string]any{"projectId": testProjectID, "name": "billing-account"},
	}
	rec = env.requestWithHeaders(t, http.MethodPost, "/v1/resources", createBody,
		map[string]string{"Idempotency-Key": key})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/resources: got %d (%s)", rec.Code, rec.Body.String())
	}
	var created struct {
		Resource struct {
			ID string `json:"id"`
		} `json:"resource"`
	}
	decodeBody(t, rec, &created)
	if created.Resource.ID == "" {
		t.Fatalf("POST /v1/resources returned no resource id: %s", rec.Body.String())
	}
	resourceID := created.Resource.ID

	waitForAvailableResource(t, env, resourceID)

	// Evidence of the real round trip: the plugin's create handler ran and
	// received the desired spec.
	if billingLog.count() != 1 {
		t.Fatalf("billing plugin recorded %d calls, want 1", billingLog.count())
	}
	createCall := billingLog.last(t)
	if createCall.Operation != "create" || createCall.Kind != "orion.io/billing.account" || createCall.Version != "v1" {
		t.Fatalf("billing plugin received unexpected create call: %+v", createCall)
	}
	if createCall.Payload == "" || !bytes.Contains([]byte(createCall.Payload), []byte(testProjectID)) {
		t.Fatalf("create payload did not reach the plugin: %q", createCall.Payload)
	}

	// The plugin's output came back as the actual state of the resource.
	rec = env.request(t, http.MethodGet, "/v1/resources/"+resourceID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/resources/{id}: got %d (%s)", rec.Code, rec.Body.String())
	}
	var detail struct {
		Resource struct {
			ID          string         `json:"id"`
			State       string         `json:"state"`
			ActualState map[string]any `json:"actualState"`
		} `json:"resource"`
	}
	decodeBody(t, rec, &detail)
	if detail.Resource.ID != resourceID || detail.Resource.State != "AVAILABLE" {
		t.Fatalf("unexpected resource detail: %+v", detail.Resource)
	}
	if id, _ := detail.Resource.ActualState["id"].(string); id != "acc-1" {
		t.Fatalf("actual state: got %v, want id acc-1", detail.Resource.ActualState)
	}

	// The create operation (found through the operation store by its
	// idempotency key) reports SUCCEEDED through the public API.
	operation, err := env.kernel.OperationService.GetByIdempotencyKey(context.Background(), key)
	if err != nil {
		t.Fatalf("get operation by idempotency key: %v", err)
	}
	if operation.Resource != resourceID {
		t.Fatalf("operation resource: got %s, want %s", operation.Resource, resourceID)
	}
	rec = env.request(t, http.MethodGet, "/v1/operations/"+operation.OperationID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/operations/{id}: got %d (%s)", rec.Code, rec.Body.String())
	}
	var operationBody struct {
		Operation domain.Operation `json:"operation"`
	}
	decodeBody(t, rec, &operationBody)
	if operationBody.Operation.State != domain.OperationStateSucceeded {
		t.Fatalf("operation state: got %s, want SUCCEEDED", operationBody.Operation.State)
	}

	// (g) Idempotency: the same Idempotency-Key resolves to the same
	// resource and no second resource is created.
	rec = env.requestWithHeaders(t, http.MethodPost, "/v1/resources", createBody,
		map[string]string{"Idempotency-Key": key})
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
	rec = env.request(t, http.MethodGet, "/v1/resources?projectId="+testProjectID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/resources: got %d (%s)", rec.Code, rec.Body.String())
	}
	var list struct {
		Resources []struct {
			ID string `json:"id"`
		} `json:"resources"`
	}
	decodeBody(t, rec, &list)
	if len(list.Resources) != 1 || list.Resources[0].ID != resourceID {
		t.Fatalf("resource list: got %d entries (%s), want only %s", len(list.Resources), rec.Body.String(), resourceID)
	}
	// The replay never re-invoked the plugin.
	if billingLog.count() != 1 {
		t.Fatalf("idempotent replay reached the plugin (%d calls, want 1)", billingLog.count())
	}

	// (h) Tenant isolation: a token scoped to another project gets 404.
	rec = requestAs(t, env.other, otherTenantToken, http.MethodGet, "/v1/resources/"+resourceID, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("foreign-tenant GET /v1/resources/{id}: got %d (%s), want 404", rec.Code, rec.Body.String())
	}
	// The primary token still sees it.
	rec = env.request(t, http.MethodGet, "/v1/resources/"+resourceID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("primary GET /v1/resources/{id}: got %d (%s), want 200", rec.Code, rec.Body.String())
	}
}
