package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/horizon/orion/sdk/go/plugin"
	pluginv1 "github.com/horizon/orion/sdk/go/proto/plugin/v1"
)

type fakeBackend struct {
	pluginv1.UnimplementedPluginExecutorServer
	mu       sync.Mutex
	requests []*pluginv1.InvokeRequest
	respond  func(*pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error)
}

func (f *fakeBackend) Invoke(ctx context.Context, req *pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	f.mu.Unlock()
	return f.respond(req)
}

func (f *fakeBackend) lastRequest(t *testing.T) *pluginv1.InvokeRequest {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		t.Fatal("backend received no requests")
	}
	return f.requests[len(f.requests)-1]
}

func startFakeBackend(t *testing.T, respond func(*pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error)) (*fakeBackend, string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := grpc.NewServer()
	backend := &fakeBackend{respond: respond}
	pluginv1.RegisterPluginExecutorServer(server, backend)
	go func() {
		_ = server.Serve(listener)
	}()
	t.Cleanup(server.Stop)
	return backend, listener.Addr().String()
}

func structResult(t *testing.T, values map[string]interface{}) *structpb.Struct {
	t.Helper()
	result, err := structpb.NewStruct(values)
	if err != nil {
		t.Fatalf("structpb: %v", err)
	}
	return result
}

func respondWithResult(t *testing.T, values map[string]interface{}) func(*pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
	result := structResult(t, values)
	return func(*pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
		return &pluginv1.InvokeResponse{Success: true, Result: result}, nil
	}
}

func setManilaEnv(t *testing.T, endpoint string) {
	t.Helper()
	t.Setenv("ORION_MANILA_CEPHFS_ENDPOINT", endpoint)
	t.Setenv("ORION_MANILA_NFS_ENDPOINT", endpoint)
	t.Setenv("ORION_MANILA_SMB_ENDPOINT", endpoint)
	t.Setenv("ORION_MANILA_GLUSTERFS_ENDPOINT", endpoint)
	t.Setenv("ORION_MANILA_DEFAULT_BACKEND", "")
	t.Setenv("ORION_MANILA_STATE_FILE", "")
}

func resourceRequest(payload string) *plugin.ResourceRequest {
	return &plugin.ResourceRequest{Payload: []byte(payload)}
}

func decodeResult(t *testing.T, resp *plugin.ResourceResponse) map[string]interface{} {
	t.Helper()
	var out map[string]interface{}
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		t.Fatalf("decode result %q: %v", string(resp.Result), err)
	}
	return out
}

func requireSuccess(t *testing.T, resp *plugin.ResourceResponse) {
	t.Helper()
	if !resp.Success {
		t.Fatalf("expected success, got error %+v", resp.Error)
	}
}

func requireFailure(t *testing.T, resp *plugin.ResourceResponse, contains string) {
	t.Helper()
	if resp.Success || resp.Error == nil {
		t.Fatalf("expected failure containing %q, got success=%v", contains, resp.Success)
	}
	if resp.Error.Code != "MANILA_ERROR" || !strings.Contains(resp.Error.Message, contains) {
		t.Fatalf("expected MANILA_ERROR containing %q, got %+v", contains, resp.Error)
	}
}

func TestCreateDefaultsToCephFS(t *testing.T) {
	backend, endpoint := startFakeBackend(t, respondWithResult(t, map[string]interface{}{"id": "share-1", "status": "available"}))
	setManilaEnv(t, endpoint)
	controller := newController()
	t.Setenv("ORION_MANILA_STATE_FILE", "")

	resp, err := controller.create(context.Background(), resourceRequest(`{"name":"share1","project_id":"proj-1"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	requireSuccess(t, resp)
	if result := decodeResult(t, resp); result["id"] != "share-1" {
		t.Fatalf("unexpected result: %v", result)
	}

	request := backend.lastRequest(t)
	if request.ProviderId != "cephfs" || request.Operation != "create" || request.Resource != "orion.io/storage.share" || request.ResourceVersion != "v1" {
		t.Fatalf("unexpected request: %+v", request)
	}
	if request.Payload.AsMap()["name"] != "share1" {
		t.Fatalf("unexpected payload: %v", request.Payload.AsMap())
	}

	controller.mu.RLock()
	record, ok := controller.shares["share-1"]
	controller.mu.RUnlock()
	if !ok || record.Backend != "cephfs" || record.ProjectID != "proj-1" || record.Name != "share1" {
		t.Fatalf("unexpected record: %+v ok=%v", record, ok)
	}
}

func TestCreateUsesExplicitBackend(t *testing.T) {
	backend, endpoint := startFakeBackend(t, respondWithResult(t, map[string]interface{}{"id": "share-2"}))
	setManilaEnv(t, endpoint)
	controller := newController()

	resp, _ := controller.create(context.Background(), resourceRequest(`{"name":"share2","backend":" NFS "}`))
	requireSuccess(t, resp)
	if request := backend.lastRequest(t); request.ProviderId != "nfs" {
		t.Fatalf("unexpected provider: %s", request.ProviderId)
	}
}

func TestCreateUsesConfiguredDefaultBackend(t *testing.T) {
	backend, endpoint := startFakeBackend(t, respondWithResult(t, map[string]interface{}{"id": "share-3"}))
	setManilaEnv(t, endpoint)
	t.Setenv("ORION_MANILA_DEFAULT_BACKEND", "SMB")
	controller := newController()

	resp, _ := controller.create(context.Background(), resourceRequest(`{"name":"share3"}`))
	requireSuccess(t, resp)
	if request := backend.lastRequest(t); request.ProviderId != "smb" {
		t.Fatalf("unexpected provider: %s", request.ProviderId)
	}
}

func TestCreateGeneratesIDWhenProviderOmitsIt(t *testing.T) {
	_, endpoint := startFakeBackend(t, respondWithResult(t, map[string]interface{}{"status": "available"}))
	setManilaEnv(t, endpoint)
	controller := newController()

	resp, _ := controller.create(context.Background(), resourceRequest(`{"name":"share4","backend":"glusterfs"}`))
	requireSuccess(t, resp)

	controller.mu.RLock()
	defer controller.mu.RUnlock()
	if len(controller.shares) != 1 {
		t.Fatalf("expected one record, got %d", len(controller.shares))
	}
	for id := range controller.shares {
		if !strings.HasPrefix(id, "share-") {
			t.Fatalf("unexpected generated id %q", id)
		}
	}
}

func TestCreateProviderReturnsNoResult(t *testing.T) {
	_, endpoint := startFakeBackend(t, func(*pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
		return &pluginv1.InvokeResponse{Success: true}, nil
	})
	setManilaEnv(t, endpoint)
	controller := newController()

	resp, _ := controller.create(context.Background(), resourceRequest(`{"name":"share5"}`))
	requireSuccess(t, resp)
	if string(resp.Result) != "{}" {
		t.Fatalf("unexpected result: %s", resp.Result)
	}
}

func TestCreateFailures(t *testing.T) {
	ctx := context.Background()

	_, endpoint := startFakeBackend(t, respondWithResult(t, map[string]interface{}{"id": "share-1"}))
	setManilaEnv(t, endpoint)
	controller := newController()

	resp, _ := controller.create(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON")

	resp, _ = controller.create(ctx, resourceRequest(`{}`))
	requireFailure(t, resp, "name is required")

	controller = newController()
	resp, _ = controller.create(ctx, resourceRequest(`{"name":"share1","backend":"unknown"}`))
	requireFailure(t, resp, "no endpoint configured")

	setManilaEnv(t, endpoint)
	_, failingEndpoint := startFakeBackend(t, func(*pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
		return &pluginv1.InvokeResponse{Success: false, Error: &pluginv1.OrionError{Code: "QUOTA", Message: "no space"}}, nil
	})
	setManilaEnv(t, failingEndpoint)
	controller = newController()
	resp, _ = controller.create(ctx, resourceRequest(`{"name":"share1"}`))
	requireFailure(t, resp, "QUOTA: no space")

	_, bareFailureEndpoint := startFakeBackend(t, func(*pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
		return &pluginv1.InvokeResponse{Success: false}, nil
	})
	setManilaEnv(t, bareFailureEndpoint)
	controller = newController()
	resp, _ = controller.create(ctx, resourceRequest(`{"name":"share1"}`))
	requireFailure(t, resp, "share provider operation failed")
}

func TestCreatePersistFailure(t *testing.T) {
	_, endpoint := startFakeBackend(t, respondWithResult(t, map[string]interface{}{"id": "share-1"}))
	setManilaEnv(t, endpoint)
	stateDir := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(stateDir, 0o750); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ORION_MANILA_STATE_FILE", stateDir)
	controller := newController()

	resp, _ := controller.create(context.Background(), resourceRequest(`{"name":"share1"}`))
	requireFailure(t, resp, "")
}

func TestCreatePersistsState(t *testing.T) {
	_, endpoint := startFakeBackend(t, respondWithResult(t, map[string]interface{}{"id": "share-1", "status": "available"}))
	setManilaEnv(t, endpoint)
	stateFile := filepath.Join(t.TempDir(), "nested", "state.json")
	t.Setenv("ORION_MANILA_STATE_FILE", stateFile)
	controller := newController()

	resp, _ := controller.create(context.Background(), resourceRequest(`{"name":"share1"}`))
	requireSuccess(t, resp)

	payload, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	var records map[string]shareRecord
	if err := json.Unmarshal(payload, &records); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	if records["share-1"].Name != "share1" {
		t.Fatalf("unexpected state: %v", records)
	}
	if info, err := os.Stat(stateFile); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("unexpected state file mode: %v", err)
	}
}

func TestGet(t *testing.T) {
	controller := newController()
	controller.shares["share-1"] = shareRecord{ID: "share-1", Backend: "cephfs", Result: map[string]interface{}{"id": "share-1"}}

	resp, _ := controller.get(context.Background(), resourceRequest(`{"id":"share-1"}`))
	requireSuccess(t, resp)
	if result := decodeResult(t, resp); result["id"] != "share-1" {
		t.Fatalf("unexpected result: %v", result)
	}

	resp, _ = controller.get(context.Background(), resourceRequest(`{"id":"missing"}`))
	requireFailure(t, resp, "share not found: missing")

	resp, _ = controller.get(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "id is required")

	resp, _ = controller.get(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON")
}

func TestList(t *testing.T) {
	controller := newController()

	resp, _ := controller.list(context.Background(), resourceRequest(""))
	requireSuccess(t, resp)
	if result := decodeResult(t, resp); result["total"] != float64(0) {
		t.Fatalf("unexpected result: %v", result)
	}

	controller.shares["a"] = shareRecord{ID: "a"}
	controller.shares["b"] = shareRecord{ID: "b"}
	resp, _ = controller.list(context.Background(), resourceRequest(""))
	requireSuccess(t, resp)
	result := decodeResult(t, resp)
	if result["total"] != float64(2) || len(result["items"].([]interface{})) != 2 {
		t.Fatalf("unexpected result: %v", result)
	}
}

func TestDelete(t *testing.T) {
	backend, endpoint := startFakeBackend(t, respondWithResult(t, map[string]interface{}{"status": "deleted"}))
	setManilaEnv(t, endpoint)
	controller := newController()
	controller.shares["share-1"] = shareRecord{ID: "share-1", Backend: "nfs"}

	resp, _ := controller.delete(context.Background(), resourceRequest(`{"id":"share-1"}`))
	requireSuccess(t, resp)
	if result := decodeResult(t, resp); result["status"] != "deleted" {
		t.Fatalf("unexpected result: %v", result)
	}
	if request := backend.lastRequest(t); request.Operation != "delete" || request.ProviderId != "nfs" {
		t.Fatalf("unexpected request: %+v", request)
	}
	controller.mu.RLock()
	_, ok := controller.shares["share-1"]
	controller.mu.RUnlock()
	if ok {
		t.Fatal("record not removed")
	}
}

func TestDeleteFailures(t *testing.T) {
	ctx := context.Background()
	_, endpoint := startFakeBackend(t, respondWithResult(t, map[string]interface{}{}))
	setManilaEnv(t, endpoint)
	controller := newController()

	resp, _ := controller.delete(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON")

	resp, _ = controller.delete(ctx, resourceRequest(`{}`))
	requireFailure(t, resp, "id is required")

	resp, _ = controller.delete(ctx, resourceRequest(`{"id":"missing"}`))
	requireFailure(t, resp, "share not found")

	controller.shares["share-1"] = shareRecord{ID: "share-1", Backend: "cephfs"}
	_, failingEndpoint := startFakeBackend(t, func(*pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
		return nil, errors.New("backend down")
	})
	setManilaEnv(t, failingEndpoint)
	controller = newController()
	controller.shares["share-1"] = shareRecord{ID: "share-1", Backend: "cephfs"}
	resp, _ = controller.delete(ctx, resourceRequest(`{"id":"share-1"}`))
	requireFailure(t, resp, "backend down")
}

func TestDeletePersistFailure(t *testing.T) {
	_, endpoint := startFakeBackend(t, respondWithResult(t, map[string]interface{}{}))
	setManilaEnv(t, endpoint)
	stateDir := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(stateDir, 0o750); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ORION_MANILA_STATE_FILE", stateDir)
	controller := newController()
	controller.shares["share-1"] = shareRecord{ID: "share-1", Backend: "cephfs"}

	resp, _ := controller.delete(context.Background(), resourceRequest(`{"id":"share-1"}`))
	requireFailure(t, resp, "")
}

func TestForward(t *testing.T) {
	backend, endpoint := startFakeBackend(t, respondWithResult(t, map[string]interface{}{"status": "ok"}))
	setManilaEnv(t, endpoint)
	ctx := context.Background()
	controller := newController()
	controller.shares["share-1"] = shareRecord{ID: "share-1", Backend: "glusterfs"}

	request := &plugin.ResourceRequest{Operation: "resize", Payload: []byte(`{"id":"share-1","size":5}`)}
	resp, _ := controller.forward(ctx, request)
	requireSuccess(t, resp)
	if last := backend.lastRequest(t); last.ProviderId != "glusterfs" || last.Operation != "resize" {
		t.Fatalf("unexpected request: %+v", last)
	}

	resp, _ = controller.forward(ctx, &plugin.ResourceRequest{Operation: "resize", Payload: []byte(`{"share_id":"share-1"}`)})
	requireSuccess(t, resp)
	if last := backend.lastRequest(t); last.ProviderId != "glusterfs" {
		t.Fatalf("unexpected provider: %s", last.ProviderId)
	}

	resp, _ = controller.forward(ctx, &plugin.ResourceRequest{Operation: "attach", Payload: []byte(`{"backend":"nfs"}`)})
	requireSuccess(t, resp)
	if last := backend.lastRequest(t); last.ProviderId != "nfs" {
		t.Fatalf("unexpected provider: %s", last.ProviderId)
	}

	resp, _ = controller.forward(ctx, &plugin.ResourceRequest{Operation: "attach", Payload: []byte(`{"id":"unknown"}`)})
	requireSuccess(t, resp)
	if last := backend.lastRequest(t); last.ProviderId != "cephfs" {
		t.Fatalf("unexpected provider: %s", last.ProviderId)
	}
}

func TestForwardFailures(t *testing.T) {
	ctx := context.Background()
	_, endpoint := startFakeBackend(t, respondWithResult(t, map[string]interface{}{}))
	setManilaEnv(t, endpoint)
	controller := newController()

	resp, _ := controller.forward(ctx, &plugin.ResourceRequest{Operation: "resize", Payload: []byte(`{`)})
	requireFailure(t, resp, "unexpected end of JSON")

	controller = newController()
	resp, _ = controller.forward(ctx, &plugin.ResourceRequest{Operation: "resize", Payload: []byte(`{"backend":"unknown"}`)})
	requireFailure(t, resp, "no endpoint configured")
}

func TestForwardRelationship(t *testing.T) {
	backend, endpoint := startFakeBackend(t, respondWithResult(t, map[string]interface{}{"device": "/dev/rbd0"}))
	setManilaEnv(t, endpoint)
	ctx := context.Background()
	controller := newController()
	controller.shares["share-1"] = shareRecord{ID: "share-1", Backend: "smb"}

	resp, err := controller.forwardRelationship(ctx, &plugin.RelationshipRequest{Operation: "prepare", SourceResourceID: "share-1", TargetResourceID: "inst-1", Payload: []byte(`{"protocol":"auto"}`)})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !resp.Success {
		t.Fatalf("expected success, got %+v", resp.Error)
	}
	var result map[string]string
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if result["device"] != "/dev/rbd0" {
		t.Fatalf("unexpected result: %v", result)
	}
	request := backend.lastRequest(t)
	if request.ProviderId != "smb" || request.Resource != "orion.io/storage.attachment" || request.Metadata["source_resource_id"] != "share-1" || request.Metadata["target_resource_id"] != "inst-1" {
		t.Fatalf("unexpected request: %+v", request)
	}

	resp, _ = controller.forwardRelationship(ctx, &plugin.RelationshipRequest{Operation: "release", SourceResourceID: "unknown"})
	if !resp.Success {
		t.Fatalf("expected success, got %+v", resp.Error)
	}
	if last := backend.lastRequest(t); last.ProviderId != "cephfs" {
		t.Fatalf("unexpected provider: %s", last.ProviderId)
	}
}

func TestForwardRelationshipNilResultAndFailures(t *testing.T) {
	_, endpoint := startFakeBackend(t, func(*pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
		return &pluginv1.InvokeResponse{Success: true}, nil
	})
	setManilaEnv(t, endpoint)
	ctx := context.Background()
	controller := newController()

	resp, _ := controller.forwardRelationship(ctx, &plugin.RelationshipRequest{Operation: "prepare", SourceResourceID: "share-1"})
	if !resp.Success || string(resp.Result) != "{}" {
		t.Fatalf("unexpected response: %+v", resp)
	}

	resp, _ = controller.forwardRelationship(ctx, &plugin.RelationshipRequest{Operation: "prepare", SourceResourceID: "share-1", Payload: []byte(`{`)})
	if resp.Success || resp.Error.Code != "MANILA_PROVIDER_ERROR" {
		t.Fatalf("expected MANILA_PROVIDER_ERROR, got %+v", resp)
	}

	_, failingEndpoint := startFakeBackend(t, func(*pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
		return &pluginv1.InvokeResponse{Success: false, Error: &pluginv1.OrionError{Code: "X", Message: "boom"}}, nil
	})
	setManilaEnv(t, failingEndpoint)
	controller = newController()
	resp, _ = controller.forwardRelationship(ctx, &plugin.RelationshipRequest{Operation: "prepare", SourceResourceID: "share-1"})
	if resp.Success || resp.Error.Code != "MANILA_PROVIDER_ERROR" || !strings.Contains(resp.Error.Message, "X: boom") {
		t.Fatalf("expected provider error, got %+v", resp)
	}

	_, bareEndpoint := startFakeBackend(t, func(*pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
		return &pluginv1.InvokeResponse{Success: false}, nil
	})
	setManilaEnv(t, bareEndpoint)
	controller = newController()
	resp, _ = controller.forwardRelationship(ctx, &plugin.RelationshipRequest{Operation: "prepare", SourceResourceID: "share-1"})
	if resp.Success || !strings.Contains(resp.Error.Message, "attachment provider operation failed") {
		t.Fatalf("expected provider failure, got %+v", resp)
	}
}

func TestInvokeStructFailure(t *testing.T) {
	_, endpoint := startFakeBackend(t, respondWithResult(t, map[string]interface{}{}))
	setManilaEnv(t, endpoint)
	controller := newController()

	_, err := controller.invoke(context.Background(), "cephfs", "create", map[string]interface{}{"bad": make(chan int)})
	if err == nil {
		t.Fatal("expected structpb error")
	}
}

func TestClientAndBackendEndpoint(t *testing.T) {
	_, endpoint := startFakeBackend(t, respondWithResult(t, map[string]interface{}{}))
	setManilaEnv(t, endpoint)
	ctx := context.Background()
	controller := newController()

	client, err := controller.client(ctx, "cephfs")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	again, err := controller.client(ctx, "cephfs")
	if err != nil || again != client {
		t.Fatalf("expected cached client, got %v %v", again, err)
	}

	if _, err := controller.client(ctx, "unknown"); err == nil {
		t.Fatal("expected error for unknown backend")
	}

	for _, backend := range []string{"cephfs", "nfs", "smb", "glusterfs", "unknown"} {
		if got := backendEndpoint(backend); got != endpoint && backend != "unknown" {
			t.Fatalf("unexpected endpoint for %s: %q", backend, got)
		}
	}
	if got := backendEndpoint("unknown"); got != "" {
		t.Fatalf("expected empty endpoint, got %q", got)
	}
	if got := backendEndpoint("CEPHFS"); got != endpoint {
		t.Fatalf("expected case-insensitive endpoint, got %q", got)
	}
}

func TestLoad(t *testing.T) {
	controller := newController()
	if err := controller.load(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	t.Setenv("ORION_MANILA_STATE_FILE", filepath.Join(t.TempDir(), "missing.json"))
	controller = newController()
	if err := controller.load(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	invalid := filepath.Join(t.TempDir(), "invalid.json")
	if err := os.WriteFile(invalid, []byte("not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ORION_MANILA_STATE_FILE", invalid)
	controller = newController()
	if err := controller.load(); err == nil {
		t.Fatal("expected decode error")
	}

	stateDir := filepath.Join(t.TempDir(), "dir")
	if err := os.MkdirAll(stateDir, 0o750); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ORION_MANILA_STATE_FILE", stateDir)
	controller = newController()
	if err := controller.load(); err == nil {
		t.Fatal("expected read error")
	}

	valid := filepath.Join(t.TempDir(), "valid.json")
	if err := os.WriteFile(valid, []byte(`{"share-1":{"id":"share-1","backend":"nfs","name":"s1"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ORION_MANILA_STATE_FILE", valid)
	controller = newController()
	if err := controller.load(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	controller.mu.RLock()
	defer controller.mu.RUnlock()
	if controller.shares["share-1"].Backend != "nfs" {
		t.Fatalf("unexpected shares: %v", controller.shares)
	}
}

func TestPersistLockedFailures(t *testing.T) {
	controller := newController()
	if err := controller.persistLocked(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ORION_MANILA_STATE_FILE", filepath.Join(file, "state.json"))
	controller = newController()
	if err := controller.persistLocked(); err == nil {
		t.Fatal("expected mkdir error")
	}

	stateDir := filepath.Join(t.TempDir(), "dir")
	if err := os.MkdirAll(stateDir, 0o750); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ORION_MANILA_STATE_FILE", stateDir)
	controller = newController()
	if err := controller.persistLocked(); err == nil {
		t.Fatal("expected rename error")
	}
}

func TestDecodeStringValueAndEnvOr(t *testing.T) {
	var target map[string]interface{}
	if err := decode(nil, &target); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := decode([]byte(`{`), &target); err == nil {
		t.Fatal("expected decode error")
	}

	if got := stringValue("text"); got != "text" {
		t.Fatalf("got %q", got)
	}
	if got := stringValue(42); got != "" {
		t.Fatalf("got %q", got)
	}

	t.Setenv("ORION_MANILA_TEST", "  value  ")
	if got := envOr("ORION_MANILA_TEST", "fallback"); got != "value" {
		t.Fatalf("got %q", got)
	}
	t.Setenv("ORION_MANILA_TEST", "   ")
	if got := envOr("ORION_MANILA_TEST", "fallback"); got != "fallback" {
		t.Fatalf("got %q", got)
	}
}

func TestResponseHelpers(t *testing.T) {
	resp := success(map[string]string{"k": "v"})
	requireSuccess(t, resp)
	if string(resp.Result) != `{"k":"v"}` {
		t.Fatalf("unexpected result: %s", resp.Result)
	}

	fail := failure(errors.New("boom"))
	if fail.Success || fail.Error.Code != "MANILA_ERROR" || fail.Error.Message != "boom" {
		t.Fatalf("unexpected failure: %+v", fail)
	}
}
