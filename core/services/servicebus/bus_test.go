package servicebus

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/horizon/orion/core/domain"
	registry "github.com/horizon/orion/core/services/plugin_registry"
)

const (
	echoKind    = "orion.io/echo"
	echoVersion = "v1"
	depKind     = "orion.io/dep"
)

// fakeClient records every Invoke and returns a fixed response, replacing the
// gRPC client the registry attaches during Register.
type fakeClient struct {
	mu    sync.Mutex
	calls []*registry.InvokeRequest
	resp  *registry.InvokeResponse
	err   error
}

func (f *fakeClient) Invoke(ctx context.Context, req *registry.InvokeRequest) (*registry.InvokeResponse, error) {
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
	return &registry.InvokeResponse{Success: true, Output: json.RawMessage(`{"ok":true}`)}, nil
}

func (f *fakeClient) HealthCheck(ctx context.Context, req *registry.HealthCheckRequest) (*registry.HealthCheckResponse, error) {
	return &registry.HealthCheckResponse{Status: "HEALTHY"}, nil
}

func (f *fakeClient) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeClient) lastCall(t *testing.T) *registry.InvokeRequest {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		t.Fatal("fake client received no calls")
	}
	return f.calls[len(f.calls)-1]
}

// register registers a plugin with a dummy endpoint (grpc.NewClient is lazy,
// no I/O happens) and swaps in a fake executor client.
func register(t *testing.T, reg *registry.PluginRegistry, name string, manifest *domain.PluginManifest) (string, *fakeClient) {
	t.Helper()
	pluginID, err := reg.Register(context.Background(), name, "1.0.0", "test-vendor", manifest, "127.0.0.1:1")
	if err != nil {
		t.Fatalf("register %s: %v", name, err)
	}
	plugin, err := reg.GetPlugin(context.Background(), pluginID)
	if err != nil {
		t.Fatalf("get %s: %v", name, err)
	}
	client := &fakeClient{}
	plugin.Client = client
	return pluginID, client
}

func serviceManifest() *domain.PluginManifest {
	return &domain.PluginManifest{
		Name:    "echo-plugin",
		Version: "1.0.0",
		ImplementsServices: []domain.ServiceDeclaration{
			{Kind: echoKind, Version: echoVersion, Methods: []string{"ping"}},
		},
	}
}

func requiresManifest(requires ...domain.ContractDeclaration) *domain.PluginManifest {
	return &domain.PluginManifest{
		Name:     "caller-plugin",
		Version:  "1.0.0",
		Requires: requires,
	}
}

func permissionManifest(permissions ...string) *domain.PluginManifest {
	return &domain.PluginManifest{
		Name:        "caller-plugin",
		Version:     "1.0.0",
		Permissions: permissions,
	}
}

// (1) discovery: two plugins registered, only one provides the contract, and
// relationship declarations never count as provided services.
func TestResolveDiscoversProviderAmongTwoPlugins(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	providerID, _ := register(t, reg, "widget-plugin", &domain.PluginManifest{
		Name:    "widget-plugin",
		Version: "1.0.0",
		Implements: []domain.ResourceDeclaration{
			{Kind: "orion.io/widget", Version: "v1"},
		},
	})
	otherID, _ := register(t, reg, "gadget-plugin", &domain.PluginManifest{
		Name:    "gadget-plugin",
		Version: "1.0.0",
		Implements: []domain.ResourceDeclaration{
			{Kind: "orion.io/gadget", Version: "v1"},
		},
	})
	register(t, reg, "link-plugin", &domain.PluginManifest{
		Name:    "link-plugin",
		Version: "1.0.0",
		ImplementsRelationships: []domain.RelationshipDeclaration{
			{Kind: "orion.io/link", Version: "v1"},
		},
	})

	index := reg.Provides()
	if got := index["orion.io/widget@v1"]; len(got) != 1 || got[0] != providerID {
		t.Fatalf("Provides widget@v1 = %v, want [%s]", got, providerID)
	}
	if got := index["orion.io/gadget@v1"]; len(got) != 1 || got[0] != otherID {
		t.Fatalf("Provides gadget@v1 = %v, want [%s]", got, otherID)
	}
	if _, ok := index["orion.io/link@v1"]; ok {
		t.Fatal("implementsRelationships must not be indexed as a provided service")
	}

	bus := New(reg)
	got, err := bus.Resolve(context.Background(), "orion.io/widget", "v1")
	if err != nil {
		t.Fatalf("Resolve widget@v1: %v", err)
	}
	if len(got) != 1 || got[0] != providerID {
		t.Fatalf("Resolve widget@v1 = %v, want [%s]", got, providerID)
	}
	// version "" matches any version
	got, err = bus.Resolve(context.Background(), "orion.io/widget", "")
	if err != nil || len(got) != 1 || got[0] != providerID {
		t.Fatalf("Resolve widget@* = %v, %v; want [%s]", got, err, providerID)
	}
	if _, err := bus.Resolve(context.Background(), "orion.io/nope", "v1"); !errors.Is(err, ErrNoImplementation) {
		t.Fatalf("Resolve unknown contract: err = %v, want ErrNoImplementation", err)
	}
}

// (2) authorization via the caller's requires section.
func TestInvokeAuthorizedByRequires(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	_, client := register(t, reg, "echo-plugin", serviceManifest())
	callerID, _ := register(t, reg, "caller-plugin", requiresManifest(
		domain.ContractDeclaration{Kind: echoKind, Version: echoVersion},
	))

	bus := New(reg)
	resp, err := bus.Invoke(context.Background(), Caller{PluginID: callerID}, echoKind, echoVersion, "ping", json.RawMessage(`{"msg":"hi"}`), nil)
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if resp == nil || !resp.Success {
		t.Fatalf("Invoke response = %+v, want Success", resp)
	}
	if client.callCount() != 1 {
		t.Fatalf("provider received %d calls, want 1", client.callCount())
	}
}

// (3) authorization via the "services.invoke" permission.
func TestInvokeAuthorizedByPermission(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	_, client := register(t, reg, "echo-plugin", serviceManifest())
	callerID, _ := register(t, reg, "caller-plugin", permissionManifest("services.invoke"))

	bus := New(reg)
	if _, err := bus.Invoke(context.Background(), Caller{PluginID: callerID}, echoKind, echoVersion, "ping", nil, nil); err != nil {
		t.Fatalf("Invoke with services.invoke permission: %v", err)
	}
	if client.callCount() != 1 {
		t.Fatalf("provider received %d calls, want 1", client.callCount())
	}
}

// (4) the core (empty caller) is always authorized.
func TestInvokeFromCoreAlwaysAuthorized(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	_, client := register(t, reg, "echo-plugin", serviceManifest())

	bus := New(reg)
	resp, err := bus.Invoke(context.Background(), Caller{}, echoKind, echoVersion, "ping", nil, nil)
	if err != nil {
		t.Fatalf("core Invoke: %v", err)
	}
	if resp == nil || !resp.Success {
		t.Fatalf("core Invoke response = %+v, want Success", resp)
	}
	call := client.lastCall(t)
	value, ok := call.Metadata[callerMetadataKey]
	if !ok || value != "" {
		t.Fatalf("core caller metadata[%q] = %q (present=%v), want empty", callerMetadataKey, value, ok)
	}
}

// (5) a caller with neither requires nor permission is rejected.
func TestInvokeUnauthorizedWithoutRequiresOrPermission(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	_, client := register(t, reg, "echo-plugin", serviceManifest())
	callerID, _ := register(t, reg, "caller-plugin", &domain.PluginManifest{
		Name:    "caller-plugin",
		Version: "1.0.0",
	})

	bus := New(reg)
	_, err := bus.Invoke(context.Background(), Caller{PluginID: callerID}, echoKind, echoVersion, "ping", nil, nil)
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Invoke without requires/permission: err = %v, want ErrUnauthorized", err)
	}
	// unknown callers are unauthorized too
	if _, err := bus.Invoke(context.Background(), Caller{PluginID: "ghost"}, echoKind, echoVersion, "ping", nil, nil); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Invoke from unknown caller: err = %v, want ErrUnauthorized", err)
	}
	if client.callCount() != 0 {
		t.Fatalf("provider received %d calls, want 0", client.callCount())
	}
}

// (6) a contract nobody provides is ErrNoImplementation.
func TestInvokeUnknownContract(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	register(t, reg, "echo-plugin", serviceManifest())

	bus := New(reg)
	_, err := bus.Invoke(context.Background(), Caller{}, "orion.io/nope", "v1", "ping", nil, nil)
	if !errors.Is(err, ErrNoImplementation) {
		t.Fatalf("Invoke unknown contract: err = %v, want ErrNoImplementation", err)
	}
}

// (7) a requirement on the invoked kind that nobody satisfies is
// ErrUnmetDependency. Resolve succeeds because a provider exists for another
// version of the kind (version "" = any), but the declared dependency
// kind@v1 has no provider at all.
func TestInvokeUnmetDependency(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	_, depClient := register(t, reg, "dep-plugin", &domain.PluginManifest{
		Name:    "dep-plugin",
		Version: "1.0.0",
		ImplementsServices: []domain.ServiceDeclaration{
			{Kind: depKind, Version: "v2", Methods: []string{"run"}},
		},
	})
	callerID, _ := register(t, reg, "caller-plugin", requiresManifest(
		domain.ContractDeclaration{Kind: depKind, Version: "v1"},
	))

	bus := New(reg)
	_, err := bus.Invoke(context.Background(), Caller{PluginID: callerID}, depKind, "", "run", nil, nil)
	if !errors.Is(err, ErrUnmetDependency) {
		t.Fatalf("Invoke with unmet dependency: err = %v, want ErrUnmetDependency", err)
	}
	if depClient.callCount() != 0 {
		t.Fatalf("provider received %d calls, want 0", depClient.callCount())
	}
}

// (8) with two healthy providers the selection is deterministic: always the
// lowest PluginID from the sorted Resolve list.
func TestInvokeDeterministicSelection(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	fixed := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	idA, fakeA := register(t, reg, "a-plugin", serviceManifest())
	idB, fakeB := register(t, reg, "b-plugin", serviceManifest())
	for _, id := range []string{idA, idB} {
		plugin, err := reg.GetPlugin(context.Background(), id)
		if err != nil {
			t.Fatalf("get %s: %v", id, err)
		}
		plugin.LastHeartbeat = fixed
	}

	bus := New(reg)
	bus.now = func() time.Time { return fixed }

	providers, err := bus.Resolve(context.Background(), echoKind, echoVersion)
	if err != nil || len(providers) != 2 {
		t.Fatalf("Resolve = %v, %v; want 2 providers", providers, err)
	}
	if providers[0] >= providers[1] {
		t.Fatalf("Resolve not sorted by PluginID: %v", providers)
	}

	for i := 0; i < 5; i++ {
		if _, err := bus.Invoke(context.Background(), Caller{}, echoKind, echoVersion, "ping", nil, nil); err != nil {
			t.Fatalf("Invoke #%d: %v", i+1, err)
		}
	}
	wantFake, otherFake := fakeA, fakeB
	if providers[0] == idB {
		wantFake, otherFake = fakeB, fakeA
	}
	if wantFake.callCount() != 5 {
		t.Fatalf("selected provider received %d calls, want 5", wantFake.callCount())
	}
	if otherFake.callCount() != 0 {
		t.Fatalf("non-selected provider received %d calls, want 0", otherFake.callCount())
	}
}

// (9) when every provider's heartbeat is stale the invocation fails with
// ErrNoImplementation mentioning unavailability.
func TestInvokeAllProvidersUnavailable(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	fixed := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	idA, fakeA := register(t, reg, "a-plugin", serviceManifest())
	idB, fakeB := register(t, reg, "b-plugin", serviceManifest())
	for _, id := range []string{idA, idB} {
		plugin, err := reg.GetPlugin(context.Background(), id)
		if err != nil {
			t.Fatalf("get %s: %v", id, err)
		}
		plugin.LastHeartbeat = fixed.Add(-time.Minute)
	}

	bus := New(reg)
	bus.now = func() time.Time { return fixed }

	_, err := bus.Invoke(context.Background(), Caller{}, echoKind, echoVersion, "ping", nil, nil)
	if !errors.Is(err, ErrNoImplementation) {
		t.Fatalf("Invoke with stale providers: err = %v, want ErrNoImplementation", err)
	}
	if !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("error %q should mention unavailability", err)
	}
	if fakeA.callCount()+fakeB.callCount() != 0 {
		t.Fatalf("stale providers received calls, want 0")
	}
}

// (10) metadata always carries the caller plugin ID without mutating the
// caller's map.
func TestInvokeMetadataCarriesCaller(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	_, client := register(t, reg, "echo-plugin", serviceManifest())
	callerID, _ := register(t, reg, "caller-plugin", permissionManifest("services.invoke"))

	metadata := map[string]string{"trace": "t-1"}
	payload := json.RawMessage(`{"msg":"hi"}`)
	bus := New(reg)
	if _, err := bus.Invoke(context.Background(), Caller{PluginID: callerID}, echoKind, echoVersion, "ping", payload, metadata); err != nil {
		t.Fatalf("Invoke: %v", err)
	}

	call := client.lastCall(t)
	if call.Metadata[callerMetadataKey] != callerID {
		t.Fatalf("metadata[%q] = %q, want %q", callerMetadataKey, call.Metadata[callerMetadataKey], callerID)
	}
	if call.Metadata["trace"] != "t-1" {
		t.Fatalf("metadata[trace] = %q, want t-1", call.Metadata["trace"])
	}
	if _, ok := metadata[callerMetadataKey]; ok {
		t.Fatal("caller's metadata map must not be mutated")
	}
	if call.Kind != echoKind || call.Version != echoVersion || call.Operation != "ping" {
		t.Fatalf("unexpected request: %+v", call)
	}
	if call.ProviderID != "" {
		t.Fatalf("ProviderID = %q, want empty", call.ProviderID)
	}
	if string(call.Input) != string(payload) {
		t.Fatalf("Input = %s, want %s", call.Input, payload)
	}
}

// (11) invalid v12 manifests are rejected by Register.
func TestRegisterRejectsInvalidV12Manifest(t *testing.T) {
	cases := []struct {
		name     string
		manifest *domain.PluginManifest
		wantErr  string
	}{
		{
			name: "service methods empty",
			manifest: &domain.PluginManifest{
				Name: "p", Version: "1.0.0",
				ImplementsServices: []domain.ServiceDeclaration{
					{Kind: echoKind, Version: echoVersion, Methods: []string{}},
				},
			},
			wantErr: "service",
		},
		{
			name: "service kind malformed",
			manifest: &domain.PluginManifest{
				Name: "p", Version: "1.0.0",
				ImplementsServices: []domain.ServiceDeclaration{
					{Kind: "echo", Version: echoVersion, Methods: []string{"ping"}},
				},
			},
			wantErr: "kind",
		},
		{
			name: "require kind namespace without dot",
			manifest: &domain.PluginManifest{
				Name: "p", Version: "1.0.0",
				Requires: []domain.ContractDeclaration{{Kind: "orion/dep", Version: "v1"}},
			},
			wantErr: "kind",
		},
		{
			name: "subscription missing version",
			manifest: &domain.PluginManifest{
				Name: "p", Version: "1.0.0",
				Subscriptions: []domain.EventSubscription{{Event: "orion.io/order.created"}},
			},
			wantErr: "subscription",
		},
		{
			name: "publish missing event",
			manifest: &domain.PluginManifest{
				Name: "p", Version: "1.0.0",
				Publishes: []domain.EventSubscription{{Version: "v1"}},
			},
			wantErr: "publication",
		},
		{
			name: "require missing version",
			manifest: &domain.PluginManifest{
				Name: "p", Version: "1.0.0",
				Requires: []domain.ContractDeclaration{{Kind: depKind}},
			},
			wantErr: "requirement",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := registry.NewPluginRegistry(nil)
			_, err := reg.Register(context.Background(), "p", "1.0.0", "vendor", tc.manifest, "127.0.0.1:1")
			if err == nil {
				t.Fatalf("Register accepted invalid manifest")
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error %q does not mention %q", err, tc.wantErr)
			}
		})
	}

	// sanity: a complete valid v12 manifest registers
	reg := registry.NewPluginRegistry(nil)
	valid := &domain.PluginManifest{
		Name: "full-plugin", Version: "1.0.0",
		Implements:              []domain.ResourceDeclaration{{Kind: "orion.io/widget", Version: "v1"}},
		ImplementsRelationships: []domain.RelationshipDeclaration{{Kind: "orion.io/link", Version: "v1"}},
		ImplementsServices:      []domain.ServiceDeclaration{{Kind: echoKind, Version: echoVersion, Methods: []string{"ping"}}},
		ImplementsWorkflows:     []domain.WorkflowDeclaration{{Kind: "orion.io/flow", Version: "v1", Operations: []string{"run"}}},
		Subscriptions:           []domain.EventSubscription{{Event: "orion.io/order.created", Version: "v1"}},
		Requires:                []domain.ContractDeclaration{{Kind: depKind, Version: "v1"}},
		Permissions:             []string{"services.invoke"},
		Publishes:               []domain.EventSubscription{{Event: "orion.io/order.created", Version: "v1"}},
		Provides:                []domain.ProvideDeclaration{{Kind: "orion.io/widget", Version: "v1", Type: "resource"}},
	}
	if _, err := reg.Register(context.Background(), "full-plugin", "1.0.0", "vendor", valid, "127.0.0.1:1"); err != nil {
		t.Fatalf("Register valid v12 manifest: %v", err)
	}
}

// (12) UnmetDependencies detects requires without a provider and becomes
// empty once the provider registers; the Register-time UnmetRequires snapshot
// is preserved.
func TestUnmetDependenciesLifecycle(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	callerID, _ := register(t, reg, "caller-plugin", requiresManifest(
		domain.ContractDeclaration{Kind: depKind, Version: "v1"},
	))

	plugin, err := reg.GetPlugin(context.Background(), callerID)
	if err != nil {
		t.Fatalf("get caller: %v", err)
	}
	want := []string{depKind + "@v1"}
	if got := plugin.NormalizedRequires; len(got) != 1 || got[0] != want[0] {
		t.Fatalf("NormalizedRequires = %v, want %v", got, want)
	}
	if got := plugin.UnmetRequires; len(got) != 1 || got[0] != want[0] {
		t.Fatalf("UnmetRequires = %v, want %v", got, want)
	}
	if got := reg.UnmetDependencies(callerID); len(got) != 1 || got[0] != want[0] {
		t.Fatalf("UnmetDependencies = %v, want %v", got, want)
	}

	// the provider registers later: live view becomes empty, snapshot stays
	register(t, reg, "dep-plugin", &domain.PluginManifest{
		Name:    "dep-plugin",
		Version: "1.0.0",
		ImplementsServices: []domain.ServiceDeclaration{
			{Kind: depKind, Version: "v1", Methods: []string{"run"}},
		},
	})
	if got := reg.UnmetDependencies(callerID); len(got) != 0 {
		t.Fatalf("UnmetDependencies after provider registered = %v, want empty", got)
	}
	if got := plugin.UnmetRequires; len(got) != 1 || got[0] != want[0] {
		t.Fatalf("UnmetRequires snapshot = %v, want %v (register-time snapshot)", got, want)
	}
}

// Invalid contract arguments surface as ErrInvalidContract.
func TestInvalidContractArguments(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	register(t, reg, "echo-plugin", serviceManifest())
	bus := New(reg)

	if _, err := bus.Resolve(context.Background(), "", "v1"); !errors.Is(err, ErrInvalidContract) {
		t.Fatalf("Resolve with empty kind: err = %v, want ErrInvalidContract", err)
	}
	if _, err := bus.Invoke(context.Background(), Caller{}, echoKind, echoVersion, "", nil, nil); !errors.Is(err, ErrInvalidContract) {
		t.Fatalf("Invoke with empty method: err = %v, want ErrInvalidContract", err)
	}
}

// IsHealthy enforces the 30s heartbeat window.
func TestIsHealthyWindow(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	healthy := &registry.RegisteredPlugin{LastHeartbeat: now.Add(-29 * time.Second)}
	stale := &registry.RegisteredPlugin{LastHeartbeat: now.Add(-31 * time.Second)}
	zero := &registry.RegisteredPlugin{}

	if !IsHealthy(healthy, now) {
		t.Fatal("29s-old heartbeat must be healthy")
	}
	if IsHealthy(stale, now) {
		t.Fatal("31s-old heartbeat must be unhealthy")
	}
	if IsHealthy(zero, now) {
		t.Fatal("zero heartbeat must be unhealthy")
	}
	if IsHealthy(nil, now) {
		t.Fatal("nil plugin must be unhealthy")
	}
}
