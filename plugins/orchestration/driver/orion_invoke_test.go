package driver

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"

	pluginv1 "github.com/horizon/orion/sdk/go/proto/plugin/v1"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/horizon/orion/plugins/orchestration/stack"
)

type fakeProvider struct {
	pluginv1.UnimplementedPluginExecutorServer
	mu          sync.Mutex
	requests    []*pluginv1.InvokeRequest
	failOps     map[string]string
	rejectNoErr map[string]bool
	createNoID  bool
}

func (f *fakeProvider) Invoke(_ context.Context, req *pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	key := req.Resource + "#" + req.Operation
	failCode := f.failOps[key]
	rejectNoErr := f.rejectNoErr[key]
	createNoID := f.createNoID
	f.mu.Unlock()

	if rejectNoErr {
		return &pluginv1.InvokeResponse{RequestId: req.RequestId, Success: false}, nil
	}
	if failCode != "" {
		return &pluginv1.InvokeResponse{RequestId: req.RequestId, Error: &pluginv1.OrionError{Code: failCode, Message: "rejected"}}, nil
	}
	result := map[string]interface{}{"resource": req.Resource, "operation": req.Operation}
	if req.Operation != "create" || !createNoID {
		result["id"] = "id-" + req.Resource
	}
	payload, err := structpb.NewStruct(result)
	if err != nil {
		return nil, err
	}
	return &pluginv1.InvokeResponse{RequestId: req.RequestId, Success: true, Result: payload}, nil
}

func (f *fakeProvider) snapshot() []*pluginv1.InvokeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*pluginv1.InvokeRequest(nil), f.requests...)
}

func startFakeProvider(t *testing.T, impl pluginv1.PluginExecutorServer) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := grpc.NewServer()
	pluginv1.RegisterPluginExecutorServer(server, impl)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(listener)
	}()
	t.Cleanup(func() {
		server.Stop()
		<-done
	})
	return listener.Addr().String()
}

func operationLog(requests []*pluginv1.InvokeRequest) []string {
	result := make([]string, 0, len(requests))
	for _, req := range requests {
		result = append(result, req.Resource+"#"+req.Operation)
	}
	return result
}

func nativeTemplate(endpoint string, resources string) *stack.Template {
	return &stack.Template{Format: "heat", Content: fmt.Sprintf("resources:\n%s", strings.ReplaceAll(resources, "ENDPOINT", endpoint))}
}

func TestOrionDriverCreateAndDelete(t *testing.T) {
	provider := &fakeProvider{}
	endpoint := startFakeProvider(t, provider)
	drv, err := NewOrionDriver(Config{})
	if err != nil {
		t.Fatalf("new driver: %v", err)
	}
	st := &stack.Stack{ID: "stack-1", TenantID: "tenant-1", ProjectID: "project-1"}
	template := nativeTemplate(endpoint, `
  volume:
    type: orion.io/test.volume
    endpoint: ENDPOINT
    properties:
      size: 10
  server:
    type: orion.io/test.server
    endpoint: ENDPOINT
    depends_on: [volume]
`)
	if err := drv.Create(context.Background(), st, template); err != nil {
		t.Fatalf("create: %v", err)
	}
	requests := provider.snapshot()
	if len(requests) != 2 {
		t.Fatalf("expected two provider calls, got %v", operationLog(requests))
	}
	if requests[0].Operation != "create" || requests[0].Resource != "orion.io/test.volume" {
		t.Fatalf("unexpected first call: %s", operationLog(requests[:1]))
	}
	if requests[1].Resource != "orion.io/test.server" {
		t.Fatalf("dependencies must be created first: %v", operationLog(requests))
	}
	payload := requests[0].Payload.AsMap()
	if payload["stack_id"] != "stack-1" || payload["tenant_id"] != "tenant-1" || payload["project_id"] != "project-1" {
		t.Fatalf("unexpected payload: %#v", payload)
	}
	if payload["name"] != "volume" || payload["size"] != float64(10) {
		t.Fatalf("resource properties not forwarded: %#v", payload)
	}
	if st.Outputs["volume"].(map[string]interface{})["id"] != "id-orion.io/test.volume" {
		t.Fatalf("unexpected volume output: %#v", st.Outputs["volume"])
	}
	metadata, ok := st.Outputs["_resources"].(map[string]interface{})
	if !ok || len(metadata) != 2 {
		t.Fatalf("unexpected resource metadata: %#v", st.Outputs["_resources"])
	}
	if st.UpdatedAt.IsZero() {
		t.Fatal("create should update the stack timestamp")
	}

	if err := drv.Delete(context.Background(), st); err != nil {
		t.Fatalf("delete: %v", err)
	}
	deletes := operationLog(provider.snapshot()[2:])
	if len(deletes) != 2 || deletes[0] != "orion.io/test.volume#delete" || deletes[1] != "orion.io/test.server#delete" {
		t.Fatalf("unexpected delete order: %v", deletes)
	}
	if _, ok := st.Outputs["volume"]; ok {
		t.Fatalf("outputs not cleaned up: %#v", st.Outputs)
	}
	if _, ok := st.Outputs["_resources"]; ok {
		t.Fatalf("metadata not cleaned up: %#v", st.Outputs)
	}
	if err := drv.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestOrionDriverCreateRollsBackOnFailure(t *testing.T) {
	provider := &fakeProvider{failOps: map[string]string{"orion.io/test.server#create": "DENIED"}}
	endpoint := startFakeProvider(t, provider)
	drv, err := NewOrionDriver(Config{})
	if err != nil {
		t.Fatalf("new driver: %v", err)
	}
	st := &stack.Stack{ID: "stack-2"}
	template := nativeTemplate(endpoint, `
  volume:
    type: orion.io/test.volume
    endpoint: ENDPOINT
  server:
    type: orion.io/test.server
    endpoint: ENDPOINT
    depends_on: [volume]
`)
	err = drv.Create(context.Background(), st, template)
	if err == nil {
		t.Fatal("expected create failure")
	}
	if !strings.Contains(err.Error(), "create resource server") || !strings.Contains(err.Error(), "DENIED") {
		t.Fatalf("unexpected error: %v", err)
	}
	log := operationLog(provider.snapshot())
	found := false
	for _, call := range log {
		if call == "orion.io/test.volume#delete" {
			found = true
		}
	}
	if !found {
		t.Fatalf("created resources must be rolled back: %v", log)
	}
	if err := drv.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestOrionDriverUpdateReplacesAndPrunes(t *testing.T) {
	provider := &fakeProvider{failOps: map[string]string{"orion.io/test.volume#update": "CONFLICT"}}
	endpoint := startFakeProvider(t, provider)
	drv, err := NewOrionDriver(Config{})
	if err != nil {
		t.Fatalf("new driver: %v", err)
	}
	st := &stack.Stack{ID: "stack-3", Outputs: map[string]interface{}{
		"volume": map[string]interface{}{"id": "vol-1"},
		"_resources": map[string]interface{}{
			"volume": map[string]interface{}{"type": "orion.io/test.volume"},
			"orphan": map[string]interface{}{"type": "orion.io/test.orphan", "endpoint": endpoint},
		},
	}}
	template := nativeTemplate(endpoint, `
  volume:
    type: orion.io/test.volume
    endpoint: ENDPOINT
  server:
    type: orion.io/test.server
    endpoint: ENDPOINT
`)
	if err := drv.Update(context.Background(), st, template); err != nil {
		t.Fatalf("update: %v", err)
	}
	log := operationLog(provider.snapshot())
	want := []string{
		"orion.io/test.server#create",
		"orion.io/test.volume#update",
		"orion.io/test.volume#delete",
		"orion.io/test.volume#create",
		"orion.io/test.orphan#delete",
	}
	if strings.Join(log, ",") != strings.Join(want, ",") {
		t.Fatalf("unexpected call sequence:\n got %v\nwant %v", log, want)
	}
	if _, ok := st.Outputs["orphan"]; ok {
		t.Fatalf("orphan output should be removed: %#v", st.Outputs)
	}
	metadata := st.Outputs["_resources"].(map[string]interface{})
	if _, ok := metadata["orphan"]; ok {
		t.Fatalf("orphan metadata should be removed: %#v", metadata)
	}
	if _, ok := st.Outputs["server"]; !ok {
		t.Fatalf("new resource must be recorded: %#v", st.Outputs)
	}
	payload := provider.snapshot()[1].Payload.AsMap()
	if payload["id"] != "vol-1" {
		t.Fatalf("update must carry the existing id: %#v", payload)
	}
	if err := drv.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestOrionDriverUpdateErrors(t *testing.T) {
	t.Run("create of new resource fails", func(t *testing.T) {
		provider := &fakeProvider{failOps: map[string]string{"orion.io/test.server#create": "DENIED"}}
		endpoint := startFakeProvider(t, provider)
		drv, _ := NewOrionDriver(Config{})
		st := &stack.Stack{ID: "stack-4"}
		template := nativeTemplate(endpoint, `
  server:
    type: orion.io/test.server
    endpoint: ENDPOINT
`)
		err := drv.Update(context.Background(), st, template)
		if err == nil || !strings.Contains(err.Error(), "update resource server") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("prune of removed resource fails", func(t *testing.T) {
		provider := &fakeProvider{failOps: map[string]string{"orion.io/test.orphan#delete": "DENIED"}}
		endpoint := startFakeProvider(t, provider)
		drv, _ := NewOrionDriver(Config{})
		st := &stack.Stack{ID: "stack-5", Outputs: map[string]interface{}{
			"_resources": map[string]interface{}{
				"orphan": map[string]interface{}{"type": "orion.io/test.orphan", "endpoint": endpoint},
			},
		}}
		template := nativeTemplate(endpoint, `
  server:
    type: orion.io/test.server
    endpoint: ENDPOINT
`)
		err := drv.Update(context.Background(), st, template)
		if err == nil || !strings.Contains(err.Error(), "delete removed resource orphan") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("missing create id fails", func(t *testing.T) {
		provider := &fakeProvider{createNoID: true}
		endpoint := startFakeProvider(t, provider)
		drv, _ := NewOrionDriver(Config{})
		st := &stack.Stack{ID: "stack-6"}
		template := nativeTemplate(endpoint, `
  server:
    type: orion.io/test.server
    endpoint: ENDPOINT
`)
		err := drv.Create(context.Background(), st, template)
		if err == nil || !strings.Contains(err.Error(), "must contain id") {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestOrionDriverCreateRejectedWithoutErrorDetails(t *testing.T) {
	provider := &fakeProvider{rejectNoErr: map[string]bool{"orion.io/test.server#create": true}}
	endpoint := startFakeProvider(t, provider)
	drv, _ := NewOrionDriver(Config{})
	st := &stack.Stack{ID: "stack-7"}
	template := nativeTemplate(endpoint, `
  server:
    type: orion.io/test.server
    endpoint: ENDPOINT
`)
	err := drv.Create(context.Background(), st, template)
	if err == nil || !strings.Contains(err.Error(), "provider rejected create") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestOrionDriverDeletePaths(t *testing.T) {
	provider := &fakeProvider{}
	endpoint := startFakeProvider(t, provider)
	drv, _ := NewOrionDriver(Config{})

	if err := drv.Delete(context.Background(), &stack.Stack{ID: "nil-outputs"}); err != nil {
		t.Fatalf("delete without outputs: %v", err)
	}
	if err := drv.Delete(context.Background(), &stack.Stack{ID: "empty", Outputs: map[string]interface{}{}}); err != nil {
		t.Fatalf("delete without metadata: %v", err)
	}

	st := &stack.Stack{ID: "stack-8", Outputs: map[string]interface{}{
		"alpha": map[string]interface{}{"id": "a"},
		"beta":  map[string]interface{}{"id": "b"},
		"_resources": map[string]interface{}{
			"alpha": map[string]interface{}{"type": "orion.io/test.alpha", "endpoint": endpoint},
			"beta":  map[string]interface{}{"type": "orion.io/test.beta", "endpoint": endpoint},
		},
	}}
	if err := drv.Delete(context.Background(), st); err != nil {
		t.Fatalf("delete: %v", err)
	}
	log := operationLog(provider.snapshot())
	if len(log) != 2 || log[0] != "orion.io/test.beta#delete" || log[1] != "orion.io/test.alpha#delete" {
		t.Fatalf("resources must be deleted in reverse order: %v", log)
	}

	provider.failOps = map[string]string{"orion.io/test.alpha#delete": "DENIED"}
	st = &stack.Stack{ID: "stack-9", Outputs: map[string]interface{}{
		"_resources": map[string]interface{}{
			"alpha": map[string]interface{}{"type": "orion.io/test.alpha", "endpoint": endpoint},
		},
	}}
	err := drv.Delete(context.Background(), st)
	if err == nil || !strings.Contains(err.Error(), "delete resource alpha") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestOrionDriverNoopOperations(t *testing.T) {
	drv, _ := NewOrionDriver(Config{})
	st := &stack.Stack{ID: "stack-10"}
	if err := drv.Suspend(context.Background(), st); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	if err := drv.Resume(context.Background(), st); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if err := drv.Check(context.Background(), st); err != nil {
		t.Fatalf("check: %v", err)
	}
	outputs, err := drv.GetOutputs(context.Background(), st)
	if err != nil {
		t.Fatalf("get outputs: %v", err)
	}
	if len(outputs) != 0 {
		t.Fatalf("unexpected outputs: %#v", outputs)
	}
	st.Outputs = map[string]interface{}{"ip": "10.0.0.1"}
	outputs, err = drv.GetOutputs(context.Background(), st)
	if err != nil {
		t.Fatalf("get outputs: %v", err)
	}
	if outputs["ip"] != "10.0.0.1" {
		t.Fatalf("unexpected outputs: %#v", outputs)
	}
	if err := drv.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestOrionDriverInvokeValidation(t *testing.T) {
	provider := &fakeProvider{}
	endpoint := startFakeProvider(t, provider)
	drvHandle, _ := NewOrionDriver(Config{})
	drv := drvHandle.(*OrionDriver)
	st := &stack.Stack{ID: "stack-11"}

	if _, err := drv.invoke(context.Background(), st, "resource", nativeResource{}, "create", nil); err == nil {
		t.Fatal("expected missing type error")
	}
	t.Setenv("ORION_HEAT_PROVIDER_ENDPOINT", "")
	if _, err := drv.invoke(context.Background(), st, "resource", nativeResource{Type: "orion.io/test.unrouted"}, "create", nil); err == nil {
		t.Fatal("expected missing endpoint error")
	}
	_, err := drv.invoke(context.Background(), st, "resource", nativeResource{
		Type:        "orion.io/test.volume",
		ProviderURL: endpoint,
		Properties:  map[string]interface{}{"bad": make(chan int)},
	}, "create", nil)
	if err == nil || !strings.Contains(err.Error(), "encode resource resource") {
		t.Fatalf("unexpected encode error: %v", err)
	}
	if err := drv.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestOrionClientError(t *testing.T) {
	drvHandle, _ := NewOrionDriver(Config{})
	drv := drvHandle.(*OrionDriver)
	if _, err := drv.client(context.Background(), ""); err == nil {
		t.Fatal("expected client creation error")
	}
	if err := drv.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestParseNativeTemplateVariants(t *testing.T) {
	cases := []struct {
		name     string
		template *stack.Template
		wantErr  bool
	}{
		{"nil template", nil, true},
		{"empty content", &stack.Template{Content: "   \n"}, true},
		{"invalid yaml", &stack.Template{Content: "resources: ["}, true},
		{"missing resources", &stack.Template{Content: "outputs: {}"}, true},
		{"resources not object", &stack.Template{Content: "resources: []"}, true},
		{"resource not object", &stack.Template{Content: "resources:\n  a: 1\n"}, true},
		{"resource without type", &stack.Template{Content: "resources:\n  a: {}\n"}, true},
		{"cycle", &stack.Template{Content: "resources:\n  a:\n    type: t\n    depends_on: [b]\n  b:\n    type: t\n    depends_on: [a]\n"}, true},
		{"capitalized schema", &stack.Template{Content: "Resources:\n  net:\n    Type: orion.io/network.network\n    Properties:\n      cidr: 10.0.0.0/24\n  sub:\n    Type: orion.io/network.subnet\n    DependsOn: net\n"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := parseNativeTemplate(tc.template)
			if tc.wantErr && err == nil {
				t.Fatal("expected error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}

	doc, order, err := parseNativeTemplate(&stack.Template{Content: "resources:\n  net:\n    type: orion.io/network.network\n    provider: orion.io/network\n    endpoint: 127.0.0.1:1\n    properties:\n      cidr: 10.0.0.0/24\n"})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	resource := doc.Resources["net"]
	if resource.Type != "orion.io/network.network" || resource.ProviderName != "orion.io/network" || resource.ProviderURL != "127.0.0.1:1" {
		t.Fatalf("unexpected resource: %#v", resource)
	}
	if resource.Properties["cidr"] != "10.0.0.0/24" {
		t.Fatalf("unexpected properties: %#v", resource.Properties)
	}
	if len(order) != 1 || order[0] != "net" {
		t.Fatalf("unexpected order: %#v", order)
	}

	if err := ValidateNativeTemplate(&stack.Template{Content: "resources:\n  net:\n    type: orion.io/network.network\n"}); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if err := ValidateNativeTemplate(nil); err == nil {
		t.Fatal("expected validation error")
	}
}

func TestProviderEndpointResolution(t *testing.T) {
	t.Setenv("ORION_HEAT_PROVIDER_ENDPOINT_ORION_IO_TEST_VOLUME", "")
	t.Setenv("ORION_HEAT_PROVIDER_ENDPOINT_ORION_IO_STORAGE", "")
	t.Setenv("ORION_HEAT_PROVIDER_ENDPOINT", "")

	if got := providerEndpoint("orion.io/test.volume", "", " 127.0.0.1:9 "); got != "127.0.0.1:9" {
		t.Fatalf("explicit endpoint not honoured: %q", got)
	}
	t.Setenv("ORION_HEAT_PROVIDER_ENDPOINT_ORION_IO_TEST_VOLUME", "127.0.0.1:10")
	if got := providerEndpoint("orion.io/test.volume", "", ""); got != "127.0.0.1:10" {
		t.Fatalf("type endpoint not honoured: %q", got)
	}
	t.Setenv("ORION_HEAT_PROVIDER_ENDPOINT_ORION_IO_STORAGE", "127.0.0.1:11")
	if got := providerEndpoint("orion.io/test.unknown", "orion.io/storage", ""); got != "127.0.0.1:11" {
		t.Fatalf("provider endpoint not honoured: %q", got)
	}
	t.Setenv("ORION_HEAT_PROVIDER_ENDPOINT", "127.0.0.1:12")
	if got := providerEndpoint("orion.io/test.unknown", "", ""); got != "127.0.0.1:12" {
		t.Fatalf("global endpoint not honoured: %q", got)
	}
	t.Setenv("ORION_HEAT_PROVIDER_ENDPOINT", "")
	if got := providerEndpoint("orion.io/test.unknown", "", ""); got != "" {
		t.Fatalf("expected empty endpoint, got %q", got)
	}
}

func TestStringHelpers(t *testing.T) {
	if got := stringList("single"); len(got) != 1 || got[0] != "single" {
		t.Fatalf("unexpected string list: %#v", got)
	}
	if got := stringList(""); got != nil {
		t.Fatalf("empty string should yield nil: %#v", got)
	}
	if got := stringList([]interface{}{"a", 1, "b"}); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("unexpected list: %#v", got)
	}
	if got := stringList(nil); got != nil {
		t.Fatalf("nil should yield nil: %#v", got)
	}
	if got := stringList(5); got != nil {
		t.Fatalf("unsupported type should yield nil: %#v", got)
	}

	if got := stringOr("value", "fallback"); got != "value" {
		t.Fatalf("unexpected stringOr: %q", got)
	}
	if got := stringOr(5, "fallback"); got != "fallback" {
		t.Fatalf("unexpected stringOr for non-string: %q", got)
	}
	if got := stringOr("", "fallback"); got != "fallback" {
		t.Fatalf("unexpected stringOr for empty: %q", got)
	}

	if got := resourceState(nil, "x"); got != nil {
		t.Fatalf("expected nil state for nil stack: %#v", got)
	}
	if got := resourceState(&stack.Stack{}, "x"); got != nil {
		t.Fatalf("expected nil state without outputs: %#v", got)
	}
	if got := resourceState(&stack.Stack{Outputs: map[string]interface{}{"x": "not-a-map"}}, "x"); got != nil {
		t.Fatalf("expected nil state for non-map output: %#v", got)
	}
	state := resourceState(&stack.Stack{Outputs: map[string]interface{}{"x": map[string]interface{}{"id": "1"}}}, "x")
	if state["id"] != "1" {
		t.Fatalf("unexpected state: %#v", state)
	}
}
