package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/horizon/orion/core/domain"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/structpb"

	v1 "github.com/horizon/orion/sdk/go/proto/plugin/v1"
)

type stubPlugin struct {
	v1.UnimplementedPluginExecutorServer

	mu         sync.Mutex
	invokeResp *v1.InvokeResponse
	invokeErr  error
	healthResp *v1.HealthCheckResponse
	healthErr  error
	lastReq    *v1.InvokeRequest
	invokes    int
}

func (s *stubPlugin) Invoke(ctx context.Context, req *v1.InvokeRequest) (*v1.InvokeResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastReq = req
	s.invokes++
	if s.invokeErr != nil {
		return nil, s.invokeErr
	}
	if s.invokeResp != nil {
		return s.invokeResp, nil
	}
	return &v1.InvokeResponse{Success: true}, nil
}

func (s *stubPlugin) HealthCheck(ctx context.Context, req *v1.HealthCheckRequest) (*v1.HealthCheckResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.healthErr != nil {
		return nil, s.healthErr
	}
	if s.healthResp != nil {
		return s.healthResp, nil
	}
	return &v1.HealthCheckResponse{Healthy: true, Message: "ok"}, nil
}

func (s *stubPlugin) invocationCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.invokes
}

func startStubPlugin(t *testing.T) (string, *stubPlugin) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	stub := &stubPlugin{}
	server := grpc.NewServer()
	v1.RegisterPluginExecutorServer(server, stub)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	return listener.Addr().String(), stub
}

func validManifest(kind string) *domain.PluginManifest {
	return &domain.PluginManifest{
		Name:       "test-plugin",
		Version:    "v1",
		Implements: []domain.ResourceDeclaration{{Kind: kind, Version: "v1"}},
	}
}

func TestRegisterValidation(t *testing.T) {
	tests := []struct {
		name     string
		plugin   string
		version  string
		endpoint string
		manifest *domain.PluginManifest
	}{
		{name: "nil manifest", plugin: "p", version: "v1", endpoint: "x", manifest: nil},
		{name: "missing name", plugin: "", version: "v1", endpoint: "x", manifest: validManifest("example.com/volume")},
		{name: "missing version", plugin: "p", version: "", endpoint: "x", manifest: validManifest("example.com/volume")},
		{name: "missing endpoint", plugin: "p", version: "v1", endpoint: "", manifest: validManifest("example.com/volume")},
		{name: "resource without kind", plugin: "p", version: "v1", endpoint: "x", manifest: &domain.PluginManifest{Implements: []domain.ResourceDeclaration{{Version: "v1"}}}},
		{name: "resource with invalid kind", plugin: "p", version: "v1", endpoint: "x", manifest: validManifest("not-a-kind")},
		{name: "relationship without version", plugin: "p", version: "v1", endpoint: "x", manifest: &domain.PluginManifest{ImplementsRelationships: []domain.RelationshipDeclaration{{Kind: "example.com/attachment"}}}},
		{name: "relationship with invalid kind", plugin: "p", version: "v1", endpoint: "x", manifest: &domain.PluginManifest{ImplementsRelationships: []domain.RelationshipDeclaration{{Kind: "invalid", Version: "v1"}}}},
		{name: "service without methods", plugin: "p", version: "v1", endpoint: "x", manifest: &domain.PluginManifest{ImplementsServices: []domain.ServiceDeclaration{{Kind: "example.com/service", Version: "v1"}}}},
		{name: "service with invalid kind", plugin: "p", version: "v1", endpoint: "x", manifest: &domain.PluginManifest{ImplementsServices: []domain.ServiceDeclaration{{Kind: "invalid", Version: "v1", Methods: []string{"Do"}}}}},
		{name: "workflow without kind", plugin: "p", version: "v1", endpoint: "x", manifest: &domain.PluginManifest{ImplementsWorkflows: []domain.WorkflowDeclaration{{Version: "v1"}}}},
		{name: "workflow with invalid kind", plugin: "p", version: "v1", endpoint: "x", manifest: &domain.PluginManifest{ImplementsWorkflows: []domain.WorkflowDeclaration{{Kind: "invalid", Version: "v1"}}}},
		{name: "subscription without event", plugin: "p", version: "v1", endpoint: "x", manifest: &domain.PluginManifest{Subscriptions: []domain.EventSubscription{{Version: "v1"}}}},
		{name: "publication without version", plugin: "p", version: "v1", endpoint: "x", manifest: &domain.PluginManifest{Publishes: []domain.EventSubscription{{Event: "orion.event.resource.created.v1"}}}},
		{name: "requirement without kind", plugin: "p", version: "v1", endpoint: "x", manifest: &domain.PluginManifest{Requires: []domain.ContractDeclaration{{Version: "v1"}}}},
		{name: "requirement with invalid kind", plugin: "p", version: "v1", endpoint: "x", manifest: &domain.PluginManifest{Requires: []domain.ContractDeclaration{{Kind: "invalid", Version: "v1"}}}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			registry := NewPluginRegistry(nil)
			if _, err := registry.Register(context.Background(), tc.plugin, tc.version, "vendor", tc.manifest, tc.endpoint); err == nil {
				t.Fatal("expected a validation error")
			}
			if len(registry.ListPlugins(context.Background())) != 0 {
				t.Fatal("invalid plugins must not be registered")
			}
		})
	}
}

func TestRegisterLifecycle(t *testing.T) {
	ctx := context.Background()
	endpoint, _ := startStubPlugin(t)
	registry := NewPluginRegistry(nil)

	id, err := registry.Register(ctx, "test", "v1", "acme", validManifest("example.com/volume"), endpoint)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if id == "" {
		t.Fatal("register returned an empty plugin id")
	}

	plugin, err := registry.GetPlugin(ctx, id)
	if err != nil {
		t.Fatalf("get plugin: %v", err)
	}
	if plugin.Name != "test" || plugin.Endpoint != endpoint || plugin.HealthState != HealthUnknown {
		t.Fatalf("unexpected plugin: %+v", plugin)
	}
	if plugin.Client == nil || plugin.Conn == nil {
		t.Fatal("register must wire the gRPC client and connection")
	}

	if plugins := registry.ListPlugins(ctx); len(plugins) != 1 {
		t.Fatalf("list returned %d plugins, want 1", len(plugins))
	}
	if got := registry.EndpointValue(id); got != endpoint {
		t.Fatalf("endpoint = %q, want %q", got, endpoint)
	}
	if got := registry.EndpointValue("missing"); got != "" {
		t.Fatalf("unknown plugin endpoint = %q, want empty", got)
	}

	if err := registry.UpdateHeartbeat(ctx, id); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if err := registry.UpdateHeartbeat(ctx, "missing"); err == nil {
		t.Fatal("heartbeat of an unknown plugin must fail")
	}

	if err := registry.SetHealth(id, HealthHealthy, "all good"); err != nil {
		t.Fatalf("set health: %v", err)
	}
	state, message, lastCheck, err := registry.Health(id)
	if err != nil {
		t.Fatalf("health: %v", err)
	}
	if state != HealthHealthy || message != "all good" || lastCheck.IsZero() {
		t.Fatalf("unexpected health: %s %q %v", state, message, lastCheck)
	}
	if err := registry.SetHealth("missing", HealthHealthy, ""); err == nil {
		t.Fatal("health update of an unknown plugin must fail")
	}
	if _, _, _, err := registry.Health("missing"); err == nil {
		t.Fatal("health of an unknown plugin must fail")
	}

	if err := registry.Unregister(ctx, id); err != nil {
		t.Fatalf("unregister: %v", err)
	}
	if err := registry.Unregister(ctx, id); err == nil {
		t.Fatal("unregistering twice must fail")
	}
	if _, err := registry.GetPlugin(ctx, id); err == nil {
		t.Fatal("unregistered plugin must not be resolvable")
	}
}

func TestValidContractKind(t *testing.T) {
	tests := map[string]bool{
		"example.com/volume":             true,
		"orion.io/storage.volume":        true,
		"example.com/a.b.c":              true,
		"novalid":                        false,
		"":                               false,
		"/volume":                        false,
		"example.com/":                   false,
		"example.com/volume/extra":       false,
		"Example.com/volume":             false,
		"example.com//volume":            false,
		"example.com/Volume":             false,
		"example.com/1volume":            false,
		"example..com/volume":            false,
		"example.com/volume.with-hyphen": false,
	}
	for kind, want := range tests {
		if got := validContractKind(kind); got != want {
			t.Errorf("validContractKind(%q) = %v, want %v", kind, got, want)
		}
	}
}

func TestNormalizeRequires(t *testing.T) {
	if got := normalizeRequires(nil); got != nil {
		t.Fatalf("nil requires = %v, want nil", got)
	}

	got := normalizeRequires([]domain.ContractDeclaration{
		{Kind: "example.com/volume", Version: "v1"},
		{Kind: "example.com/network", Version: "v1"},
		{Kind: "example.com/volume", Version: "v1"},
		{Kind: "", Version: "v1"},
		{Kind: "example.com/disk", Version: ""},
	})
	want := []string{"example.com/network@v1", "example.com/volume@v1"}
	if len(got) != len(want) {
		t.Fatalf("normalized requires = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("normalized requires = %v, want %v", got, want)
		}
	}
	if !sort.StringsAreSorted(got) {
		t.Fatalf("normalized requires must be sorted: %v", got)
	}
}

func TestProvidesAndUnmetDependencies(t *testing.T) {
	ctx := context.Background()
	endpoint, _ := startStubPlugin(t)
	registry := NewPluginRegistry(nil)

	consumer, err := registry.Register(ctx, "consumer", "v1", "acme", &domain.PluginManifest{
		Requires: []domain.ContractDeclaration{
			{Kind: "example.com/volume", Version: "v1"},
			{Kind: "example.com/missing", Version: "v1"},
		},
	}, endpoint)
	if err != nil {
		t.Fatalf("register consumer: %v", err)
	}

	consumerPlugin, err := registry.GetPlugin(ctx, consumer)
	if err != nil {
		t.Fatalf("get consumer: %v", err)
	}
	if len(consumerPlugin.UnmetRequires) != 2 {
		t.Fatalf("register-time unmet requires = %v, want two", consumerPlugin.UnmetRequires)
	}

	provider, err := registry.Register(ctx, "provider", "v1", "acme", &domain.PluginManifest{
		Implements:         []domain.ResourceDeclaration{{Kind: "example.com/volume", Version: "v1"}},
		ImplementsServices: []domain.ServiceDeclaration{{Kind: "example.com/maintenance", Version: "v1", Methods: []string{"Start"}}},
		ImplementsWorkflows: []domain.WorkflowDeclaration{
			{Kind: "example.com/provision", Version: "v1", Operations: []string{"run"}},
		},
	}, endpoint)
	if err != nil {
		t.Fatalf("register provider: %v", err)
	}

	provides := registry.Provides()
	for _, key := range []string{"example.com/volume@v1", "example.com/maintenance@v1", "example.com/provision@v1"} {
		ids, ok := provides[key]
		if !ok || len(ids) != 1 || ids[0] != provider {
			t.Fatalf("provides[%q] = %v, want [%q]", key, ids, provider)
		}
	}

	unmet := registry.UnmetDependencies(consumer)
	if len(unmet) != 1 || unmet[0] != "example.com/missing@v1" {
		t.Fatalf("live unmet dependencies = %v, want only the missing contract", unmet)
	}
	if got := registry.UnmetDependencies("unknown"); got != nil {
		t.Fatalf("unmet dependencies of an unknown plugin = %v, want nil", got)
	}

	self, err := registry.Register(ctx, "self", "v1", "acme", &domain.PluginManifest{
		Implements: []domain.ResourceDeclaration{{Kind: "example.com/self", Version: "v1"}},
		Requires:   []domain.ContractDeclaration{{Kind: "example.com/self", Version: "v1"}},
	}, endpoint)
	if err != nil {
		t.Fatalf("register self: %v", err)
	}
	if got := registry.UnmetDependencies(self); len(got) != 0 {
		t.Fatalf("self-satisfied requirements must not be unmet, got %v", got)
	}
}

func TestUnmetDependenciesFallsBackToManifestRequires(t *testing.T) {
	registry := NewPluginRegistry(nil)
	registry.plugins["legacy"] = &RegisteredPlugin{
		PluginID: "legacy",
		Manifest: &domain.PluginManifest{
			Requires: []domain.ContractDeclaration{{Kind: "example.com/volume", Version: "v1"}},
		},
	}

	got := registry.UnmetDependencies("legacy")
	if len(got) != 1 || got[0] != "example.com/volume@v1" {
		t.Fatalf("legacy unmet dependencies = %v, want the manifest requirement", got)
	}

	registry.plugins["empty"] = &RegisteredPlugin{PluginID: "empty", Manifest: &domain.PluginManifest{}}
	if got := registry.UnmetDependencies("empty"); got != nil {
		t.Fatalf("plugin without requirements = %v, want nil", got)
	}
}

func TestGRPCClientInvokeSuccess(t *testing.T) {
	ctx := context.Background()
	endpoint, stub := startStubPlugin(t)
	result, err := structpb.NewStruct(map[string]interface{}{"externalId": "ext-1"})
	if err != nil {
		t.Fatalf("struct: %v", err)
	}
	stub.invokeResp = &v1.InvokeResponse{Success: true, Result: result}

	registry := NewPluginRegistry(nil)
	id, err := registry.Register(ctx, "test", "v1", "acme", validManifest("example.com/volume"), endpoint)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	plugin, err := registry.GetPlugin(ctx, id)
	if err != nil {
		t.Fatalf("get plugin: %v", err)
	}

	resp, err := plugin.Client.Invoke(ctx, &InvokeRequest{
		Kind:       "example.com/volume",
		Version:    "v1",
		ProviderID: "prov-1",
		Operation:  "create",
		Input:      json.RawMessage(`{"size":10}`),
		Metadata:   map[string]string{"tenant": "tenant-1"},
	})
	if err != nil {
		t.Fatalf("invoke: %v", err)
	}
	if !resp.Success || resp.Error != nil {
		t.Fatalf("unexpected response: %+v", resp)
	}
	var output map[string]any
	if err := json.Unmarshal(resp.Output, &output); err != nil {
		t.Fatalf("output: %v", err)
	}
	if output["externalId"] != "ext-1" {
		t.Fatalf("output = %v, want the plugin result", output)
	}

	stub.mu.Lock()
	last := stub.lastReq
	stub.mu.Unlock()
	if last == nil || last.ProviderId != "prov-1" || last.Resource != "example.com/volume" || last.ResourceVersion != "v1" || last.Operation != "create" {
		t.Fatalf("unexpected request: %+v", last)
	}
	if last.GetPayload().GetFields()["size"].GetNumberValue() != 10 {
		t.Fatalf("payload not forwarded: %+v", last.GetPayload())
	}
	if last.Metadata["tenant"] != "tenant-1" {
		t.Fatalf("metadata not forwarded: %+v", last.Metadata)
	}
}

func TestGRPCClientInvokeWithoutPayloadOrResult(t *testing.T) {
	ctx := context.Background()
	endpoint, _ := startStubPlugin(t)
	registry := NewPluginRegistry(nil)
	id, err := registry.Register(ctx, "test", "v1", "acme", validManifest("example.com/volume"), endpoint)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	plugin, err := registry.GetPlugin(ctx, id)
	if err != nil {
		t.Fatalf("get plugin: %v", err)
	}

	resp, err := plugin.Client.Invoke(ctx, &InvokeRequest{Kind: "example.com/volume", Version: "v1"})
	if err != nil {
		t.Fatalf("invoke: %v", err)
	}
	if string(resp.Output) != "{}" {
		t.Fatalf("output = %s, want empty object", resp.Output)
	}
}

func TestGRPCClientInvokeFailures(t *testing.T) {
	ctx := context.Background()
	endpoint, stub := startStubPlugin(t)
	registry := NewPluginRegistry(nil)
	id, err := registry.Register(ctx, "test", "v1", "acme", validManifest("example.com/volume"), endpoint)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	plugin, err := registry.GetPlugin(ctx, id)
	if err != nil {
		t.Fatalf("get plugin: %v", err)
	}

	if _, err := plugin.Client.Invoke(ctx, &InvokeRequest{Input: json.RawMessage(`not-json`)}); err == nil {
		t.Fatal("invalid input JSON must fail before the call")
	}

	stub.invokeResp = &v1.InvokeResponse{
		Success: false,
		Error:   &v1.OrionError{Code: "PLUGIN_ERROR", Message: "boom"},
	}
	resp, err := plugin.Client.Invoke(ctx, &InvokeRequest{Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("invoke: %v", err)
	}
	if resp.Success || resp.Error == nil || resp.Error.Code != "PLUGIN_ERROR" || resp.Error.Message != "boom" {
		t.Fatalf("plugin error not mapped: %+v", resp)
	}

	stub.invokeErr = fmt.Errorf("transport down")
	if _, err := plugin.Client.Invoke(ctx, &InvokeRequest{}); err == nil {
		t.Fatal("transport error must be returned")
	}
}

func TestGRPCClientHealthCheck(t *testing.T) {
	ctx := context.Background()
	endpoint, stub := startStubPlugin(t)
	registry := NewPluginRegistry(nil)
	id, err := registry.Register(ctx, "test", "v1", "acme", validManifest("example.com/volume"), endpoint)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	plugin, err := registry.GetPlugin(ctx, id)
	if err != nil {
		t.Fatalf("get plugin: %v", err)
	}

	resp, err := plugin.Client.HealthCheck(ctx, &HealthCheckRequest{})
	if err != nil {
		t.Fatalf("health check: %v", err)
	}
	if resp.Status != HealthHealthy || resp.Details["message"] != "ok" {
		t.Fatalf("unexpected health response: %+v", resp)
	}

	stub.healthResp = &v1.HealthCheckResponse{Healthy: false, Message: "degraded"}
	resp, err = plugin.Client.HealthCheck(ctx, &HealthCheckRequest{})
	if err != nil {
		t.Fatalf("health check: %v", err)
	}
	if resp.Status != HealthUnhealthy {
		t.Fatalf("status = %q, want UNHEALTHY", resp.Status)
	}

	stub.healthErr = fmt.Errorf("transport down")
	if _, err := plugin.Client.HealthCheck(ctx, &HealthCheckRequest{}); err == nil {
		t.Fatal("health check transport error must be returned")
	}
}

func TestHealthTimestampsAdvance(t *testing.T) {
	endpoint, _ := startStubPlugin(t)
	registry := NewPluginRegistry(nil)
	id, err := registry.Register(context.Background(), "test", "v1", "acme", validManifest("example.com/volume"), endpoint)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := registry.SetHealth(id, HealthUnhealthy, "starting"); err != nil {
		t.Fatalf("set health: %v", err)
	}
	_, _, first, err := registry.Health(id)
	if err != nil {
		t.Fatalf("health: %v", err)
	}
	time.Sleep(time.Millisecond)
	if err := registry.SetHealth(id, HealthHealthy, "recovered"); err != nil {
		t.Fatalf("set health: %v", err)
	}
	_, _, second, err := registry.Health(id)
	if err != nil {
		t.Fatalf("health: %v", err)
	}
	if !second.After(first) {
		t.Fatal("health check timestamp must advance")
	}
}
