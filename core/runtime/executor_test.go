package runtime

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"sync"
	"testing"

	"github.com/horizon/orion/core/domain"
	"github.com/horizon/orion/core/node"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/structpb"

	v1 "github.com/horizon/orion/sdk/go/proto/plugin/v1"
)

type runtimeStubPlugin struct {
	v1.UnimplementedPluginExecutorServer

	mu       sync.Mutex
	response *v1.InvokeResponse
	err      error
	requests []*v1.InvokeRequest
}

func (s *runtimeStubPlugin) Invoke(ctx context.Context, req *v1.InvokeRequest) (*v1.InvokeResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, req)
	if s.err != nil {
		return nil, s.err
	}
	if s.response != nil {
		return s.response, nil
	}
	result, _ := structpb.NewStruct(map[string]interface{}{"externalId": "ext-1"})
	return &v1.InvokeResponse{Success: true, Result: result}, nil
}

func (s *runtimeStubPlugin) lastRequest() *v1.InvokeRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.requests) == 0 {
		return nil
	}
	return s.requests[len(s.requests)-1]
}

func startRuntimeStub(t *testing.T) (*runtimeStubPlugin, string, int, func()) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	stub := &runtimeStubPlugin{}
	server := grpc.NewServer()
	v1.RegisterPluginExecutorServer(server, stub)
	go func() { _ = server.Serve(listener) }()

	var once sync.Once
	stop := func() { once.Do(server.Stop) }
	t.Cleanup(stop)

	_, portText, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatalf("split address: %v", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatalf("parse port: %v", err)
	}
	return stub, listener.Addr().String(), port, stop
}

type fakeProviderRegistry struct {
	mu     sync.Mutex
	byID   map[string]*domain.Provider
	getErr error
}

func (f *fakeProviderRegistry) Get(ctx context.Context, providerID string) (*domain.Provider, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return nil, f.getErr
	}
	p, ok := f.byID[providerID]
	if !ok {
		return nil, fmt.Errorf("provider not found: %s", providerID)
	}
	clone := *p
	return &clone, nil
}

func (f *fakeProviderRegistry) List(ctx context.Context) ([]*domain.Provider, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := make([]*domain.Provider, 0, len(f.byID))
	for _, p := range f.byID {
		clone := *p
		result = append(result, &clone)
	}
	return result, nil
}

func (f *fakeProviderRegistry) setErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getErr = err
}

func newRuntimeFixture(t *testing.T) (*multiNodePluginExecutor, *fakeProviderRegistry, *runtimeStubPlugin, node.NodeRegistry) {
	t.Helper()
	stub, _, port, _ := startRuntimeStub(t)
	nodeRegistry := node.NewInMemoryRegistry()
	nodeID := "node-1"
	if err := nodeRegistry.Register(context.Background(), &node.Node{ID: nodeID, Address: "127.0.0.1", Port: port}); err != nil {
		t.Fatalf("register node: %v", err)
	}
	providers := &fakeProviderRegistry{byID: map[string]*domain.Provider{
		"prov-1": {ProviderID: "prov-1", PluginID: "zfs-plugin", NodeID: nodeID, Name: "zfs-primary"},
	}}
	executor := NewMultiNodePluginExecutor(nodeRegistry, providers).(*multiNodePluginExecutor)
	return executor, providers, stub, nodeRegistry
}

func TestExecuteWithoutProvider(t *testing.T) {
	executor, providers, _, _ := newRuntimeFixture(t)
	ctx := context.Background()

	if _, err := executor.Execute(ctx, "missing", "create", nil); err == nil {
		t.Fatal("execute without a provider must fail")
	}

	providers.mu.Lock()
	providers.byID["orphan"] = &domain.Provider{ProviderID: "orphan", PluginID: "zfs-plugin"}
	providers.mu.Unlock()
	if _, err := executor.Execute(ctx, "orphan", "create", nil); err == nil {
		t.Fatal("execute for a provider without a node must fail")
	}
}

func TestExecuteDelegatesToNode(t *testing.T) {
	executor, _, stub, _ := newRuntimeFixture(t)
	ctx := context.Background()

	op, err := executor.Execute(ctx, "prov-1", "create", nil)
	if err == nil {
		t.Fatalf("execute before attach must fail, got %+v", op)
	}

	if err := executor.AttachToNode(ctx, "node-1", "prov-1", ""); err != nil {
		t.Fatalf("attach: %v", err)
	}

	op, err = executor.Execute(ctx, "prov-1", "create", []byte(`{"size":10}`))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if op.State != domain.OperationStateSucceeded || op.OperationName != "create" || op.CompletedAt == nil {
		t.Fatalf("unexpected operation: %+v", op)
	}
	last := stub.lastRequest()
	if last == nil || last.Resource != "orion.io/storage.volume" || last.ResourceVersion != "v1" || last.ProviderId != "prov-1" {
		t.Fatalf("unexpected plugin request: %+v", last)
	}
}

func TestExecuteOnNodeFailures(t *testing.T) {
	executor, providers, _, _ := newRuntimeFixture(t)
	ctx := context.Background()

	if _, err := executor.ExecuteOnNode(ctx, "unknown", "prov-1", "create", nil); err == nil {
		t.Fatal("unknown node must fail")
	}

	if err := executor.AttachToNode(ctx, "node-1", "prov-1", ""); err != nil {
		t.Fatalf("attach: %v", err)
	}
	if _, err := executor.ExecuteOnNode(ctx, "node-1", "other-provider", "create", nil); err == nil {
		t.Fatal("provider not attached to the node must fail")
	}

	if _, err := executor.ExecuteOnNode(ctx, "node-1", "prov-1", "create", []byte(`not-json`)); err == nil {
		t.Fatal("invalid payload must fail")
	}

	providers.setErr(fmt.Errorf("registry unavailable"))
	if _, err := executor.ExecuteOnNode(ctx, "node-1", "prov-1", "create", nil); err == nil {
		t.Fatal("provider lookup failure must be returned")
	}
}

func TestExecuteOnNodeReportsPluginFailure(t *testing.T) {
	executor, _, stub, _ := newRuntimeFixture(t)
	ctx := context.Background()
	if err := executor.AttachToNode(ctx, "node-1", "prov-1", ""); err != nil {
		t.Fatalf("attach: %v", err)
	}

	stub.response = &v1.InvokeResponse{Success: false, Error: &v1.OrionError{Code: "PLUGIN_ERROR", Message: "disk full"}}
	op, err := executor.ExecuteOnNode(ctx, "node-1", "prov-1", "create", nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if op.State != domain.OperationStateFailed || op.ErrorMessage != "disk full" {
		t.Fatalf("plugin error not reported: %+v", op)
	}

	stub.response = &v1.InvokeResponse{Success: false}
	op, err = executor.ExecuteOnNode(ctx, "node-1", "prov-1", "create", nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if op.State != domain.OperationStateFailed || op.ErrorMessage != "plugin operation failed" {
		t.Fatalf("default plugin error not reported: %+v", op)
	}
}

func TestExecuteOnNodeReportsTransportFailure(t *testing.T) {
	_, endpoint, _, stop := startRuntimeStub(t)
	ctx := context.Background()
	nodeRegistry := node.NewInMemoryRegistry()
	_ = nodeRegistry.Register(ctx, &node.Node{ID: "node-1", Address: "127.0.0.1", Port: 1})
	providers := &fakeProviderRegistry{byID: map[string]*domain.Provider{
		"prov-1": {ProviderID: "prov-1", PluginID: "zfs-plugin", NodeID: "node-1"},
	}}
	executor := NewMultiNodePluginExecutor(nodeRegistry, providers).(*multiNodePluginExecutor)
	if err := executor.AttachToNode(ctx, "node-1", "prov-1", endpoint); err != nil {
		t.Fatalf("attach: %v", err)
	}

	stop()

	op, err := executor.ExecuteOnNode(ctx, "node-1", "prov-1", "create", nil)
	if err != nil {
		t.Fatalf("invoke failure must be reported on the operation: %v", err)
	}
	if op.State != domain.OperationStateFailed || op.ErrorMessage == "" {
		t.Fatalf("transport failure not recorded: %+v", op)
	}
}

func TestAttachToNodeUsesNodeEndpointAndGrpcPrefix(t *testing.T) {
	executor, _, stub, nodeRegistry := newRuntimeFixture(t)
	ctx := context.Background()

	if err := executor.AttachToNode(ctx, "missing", "prov-1", ""); err == nil {
		t.Fatal("attach to an unknown node must fail")
	}

	nodeValue, err := nodeRegistry.Get(ctx, "node-1")
	if err != nil {
		t.Fatalf("get node: %v", err)
	}
	endpoint := fmt.Sprintf("grpc://%s:%d", nodeValue.Address, nodeValue.Port)
	if err := executor.AttachToNode(ctx, "node-1", "prov-1", endpoint); err != nil {
		t.Fatalf("attach with grpc prefix: %v", err)
	}

	op, err := executor.ExecuteOnNode(ctx, "node-1", "prov-1", "observe", nil)
	if err != nil || op.State != domain.OperationStateSucceeded {
		t.Fatalf("execute after attach: op=%+v err=%v", op, err)
	}
	if stub.lastRequest() == nil {
		t.Fatal("plugin was never invoked")
	}

	if err := executor.AttachToNode(ctx, "node-1", "prov-1", endpoint); err != nil {
		t.Fatalf("re-attach must replace the previous connection: %v", err)
	}
	if _, err := executor.ExecuteOnNode(ctx, "node-1", "prov-1", "observe", nil); err != nil {
		t.Fatalf("execute after re-attach: %v", err)
	}
}

func TestDetachFromNode(t *testing.T) {
	executor, _, _, _ := newRuntimeFixture(t)
	ctx := context.Background()

	if err := executor.DetachFromNode(ctx, "unknown", "prov-1"); err != nil {
		t.Fatalf("detaching an unknown node must be a no-op: %v", err)
	}
	if err := executor.DetachFromNode(ctx, "node-1", "unknown"); err != nil {
		t.Fatalf("detaching an unknown provider must be a no-op: %v", err)
	}

	if err := executor.AttachToNode(ctx, "node-1", "prov-1", ""); err != nil {
		t.Fatalf("attach: %v", err)
	}
	if err := executor.DetachFromNode(ctx, "node-1", "prov-1"); err != nil {
		t.Fatalf("detach: %v", err)
	}
	if _, err := executor.ExecuteOnNode(ctx, "node-1", "prov-1", "create", nil); err == nil {
		t.Fatal("detached provider must not be invocable")
	}
}

func TestGetNodeForProvider(t *testing.T) {
	executor, providers, _, _ := newRuntimeFixture(t)
	ctx := context.Background()

	if _, err := executor.GetNodeForProvider(ctx, "missing"); err == nil {
		t.Fatal("unknown provider must fail")
	}

	providers.mu.Lock()
	providers.byID["orphan"] = &domain.Provider{ProviderID: "orphan", PluginID: "zfs-plugin"}
	providers.mu.Unlock()
	if _, err := executor.GetNodeForProvider(ctx, "orphan"); err == nil {
		t.Fatal("provider without a node must fail")
	}

	got, err := executor.GetNodeForProvider(ctx, "prov-1")
	if err != nil {
		t.Fatalf("get node: %v", err)
	}
	if got.ID != "node-1" {
		t.Fatalf("node = %q, want node-1", got.ID)
	}
}

func TestGetResourceKind(t *testing.T) {
	tests := map[string]string{
		"zfs-plugin":       "orion.io/storage.volume",
		"smb-plugin":       "orion.io/storage.share",
		"kvm-plugin":       "orion.io/compute.instance",
		"openbao-plugin":   "orion.io/secret.secret",
		"s3-plugin":        "orion.io/storage.object",
		"telemetry-plugin": "orion.io/telemetry.metrics",
		"unknown-plugin":   "orion.io/resource",
	}
	for pluginID, want := range tests {
		if got := getResourceKind(pluginID); got != want {
			t.Errorf("getResourceKind(%q) = %q, want %q", pluginID, got, want)
		}
	}
}
