package plugin

import (
	"context"
	"testing"

	v1 "github.com/horizon/orion/sdk/go/proto/plugin/v1"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestExecutorServerInvokesResourceHandler(t *testing.T) {
	p := New(Config{ID: "test", Name: "Test", Version: "v1"})
	p.Resource("orion.io/storage.volume", "v1").
		Handle("create", func(context.Context, *ResourceRequest) (*ResourceResponse, error) {
			return &ResourceResponse{Success: true, Result: []byte(`{"id":"vol-1"}`)}, nil
		}).Register()

	s := NewServer(p, "127.0.0.1:0")
	server := &executorServer{plugin: p, parent: s}
	requestPayload, _ := structpb.NewStruct(map[string]interface{}{"name": "volume"})
	response, err := server.Invoke(context.Background(), &v1.InvokeRequest{
		RequestId: "req-1", Resource: "orion.io/storage.volume", ResourceVersion: "v1", Operation: "create", Payload: requestPayload,
	})
	if err != nil || !response.Success {
		t.Fatalf("invoke failed: err=%v response=%v", err, response)
	}
	if response.Result.AsMap()["id"] != "vol-1" {
		t.Fatalf("unexpected result: %#v", response.Result.AsMap())
	}
}

func TestExecutorServerInvokesRelationshipHandler(t *testing.T) {
	p := New(Config{ID: "test", Name: "Test", Version: "v1"})
	p.Relationship("orion.io/storage.attachment", "source").
		Handle("prepare", func(context.Context, *RelationshipRequest) (*RelationshipResponse, error) {
			return &RelationshipResponse{Success: true, Result: []byte(`{"connection":{"protocol":"mock"}}`)}, nil
		}).Register()

	s := NewServer(p, "127.0.0.1:0")
	server := &executorServer{plugin: p, parent: s}
	response, err := server.Invoke(context.Background(), &v1.InvokeRequest{
		RequestId: "req-2", Resource: "orion.io/storage.attachment", Operation: "source:prepare",
		Metadata: map[string]string{"source_resource_id": "vol-1"},
	})
	if err != nil || !response.Success {
		t.Fatalf("relationship invoke failed: err=%v response=%v", err, response)
	}
}

func TestExecutorServerInvokesServiceHandler(t *testing.T) {
	p := New(Config{ID: "test", Name: "Test", Version: "v1"})
	if err := p.Service("orion.io/billing.report", "v1").
		Handle("getProjectCosts", func(context.Context, *ServiceRequest) (*ServiceResponse, error) {
			return &ServiceResponse{Success: true, Result: []byte(`{"total":42}`)}, nil
		}).Register(); err != nil {
		t.Fatalf("register service: %v", err)
	}

	s := NewServer(p, "127.0.0.1:0")
	server := &executorServer{plugin: p, parent: s}
	requestPayload, _ := structpb.NewStruct(map[string]interface{}{"projectId": "project-01"})
	response, err := server.Invoke(context.Background(), &v1.InvokeRequest{
		RequestId: "req-3", Resource: "orion.io/billing.report", ResourceVersion: "v1",
		Operation: "getProjectCosts", Payload: requestPayload,
	})
	if err != nil || !response.Success {
		t.Fatalf("service invoke failed: err=%v response=%v", err, response)
	}
	if response.Result.AsMap()["total"] != float64(42) {
		t.Fatalf("unexpected service result: %#v", response.Result.AsMap())
	}
}

func TestExecutorServerReportsRoleMismatch(t *testing.T) {
	p := New(Config{ID: "test", Name: "Test", Version: "v1"})
	if err := p.Relationship("orion.io/storage.attachment", "source").
		Handle("prepare", func(context.Context, *RelationshipRequest) (*RelationshipResponse, error) {
			return &RelationshipResponse{Success: true}, nil
		}).Register(); err != nil {
		t.Fatalf("register relationship: %v", err)
	}

	s := NewServer(p, "127.0.0.1:0")
	server := &executorServer{plugin: p, parent: s}
	response, err := server.Invoke(context.Background(), &v1.InvokeRequest{
		RequestId: "req-4", Resource: "orion.io/storage.attachment", Operation: "target:attach",
	})
	if err != nil {
		t.Fatalf("invoke returned error: %v", err)
	}
	if response.Success || response.Error == nil || response.Error.Code != "ROLE_MISMATCH" {
		t.Fatalf("expected ROLE_MISMATCH, got success=%v err=%v", response.Success, response.Error)
	}
}

func TestExecutorServerDispatchesByContractVersion(t *testing.T) {
	p := New(Config{ID: "test", Name: "Test", Version: "v1"})
	if err := p.Resource("orion.io/storage.volume", "v1").
		Handle("create", func(context.Context, *ResourceRequest) (*ResourceResponse, error) {
			return &ResourceResponse{Success: true, Result: []byte(`{"version":"v1"}`)}, nil
		}).Register(); err != nil {
		t.Fatalf("register v1: %v", err)
	}
	if err := p.Resource("orion.io/storage.volume", "v2").
		Handle("create", func(context.Context, *ResourceRequest) (*ResourceResponse, error) {
			return &ResourceResponse{Success: true, Result: []byte(`{"version":"v2"}`)}, nil
		}).Register(); err != nil {
		t.Fatalf("register v2: %v", err)
	}

	s := NewServer(p, "127.0.0.1:0")
	server := &executorServer{plugin: p, parent: s}
	response, err := server.Invoke(context.Background(), &v1.InvokeRequest{
		RequestId: "req-5", Resource: "orion.io/storage.volume", ResourceVersion: "v2", Operation: "create",
	})
	if err != nil || !response.Success {
		t.Fatalf("invoke failed: err=%v response=%v", err, response)
	}
	if response.Result.AsMap()["version"] != "v2" {
		t.Fatalf("expected the v2 handler, got %#v", response.Result.AsMap())
	}
}

func TestExecutorServerInvokesWorkflowHandler(t *testing.T) {
	p := New(Config{ID: "test", Name: "Test", Version: "v1"})
	if err := p.Workflow("orion.io/automation.stack", "v1").
		Handle("apply", func(context.Context, *WorkflowRequest) (*WorkflowResponse, error) {
			return &WorkflowResponse{Success: true, Result: []byte(`{"execution":"exec-1"}`)}, nil
		}).Register(); err != nil {
		t.Fatalf("register workflow: %v", err)
	}

	s := NewServer(p, "127.0.0.1:0")
	server := &executorServer{plugin: p, parent: s}
	requestPayload, _ := structpb.NewStruct(map[string]interface{}{"stack": "demo"})
	response, err := server.Invoke(context.Background(), &v1.InvokeRequest{
		RequestId: "req-6", Resource: "orion.io/automation.stack", ResourceVersion: "v1",
		Operation: "apply", Payload: requestPayload,
	})
	if err != nil || !response.Success {
		t.Fatalf("workflow invoke failed: err=%v response=%v", err, response)
	}
	if response.Result.AsMap()["execution"] != "exec-1" {
		t.Fatalf("unexpected workflow result: %#v", response.Result.AsMap())
	}
}
