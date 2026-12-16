package plugin

import (
	"context"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	v1 "github.com/horizon/orion/sdk/go/proto/plugin/v1"
	"github.com/horizon/orion/sdk/go/tls"
)

type stubResourceService struct {
	v1.UnimplementedResourceServiceServer
	failures int
	calls    int
}

func (s *stubResourceService) fail() error {
	s.calls++
	if s.failures > 0 {
		s.failures--
		return status.Error(codes.Unavailable, "try again")
	}
	return nil
}

func (s *stubResourceService) CreateResource(context.Context, *v1.CreateResourceRequest) (*v1.CreateResourceResponse, error) {
	return &v1.CreateResourceResponse{}, s.fail()
}

func (s *stubResourceService) GetResource(context.Context, *v1.GetResourceRequest) (*v1.Resource, error) {
	return &v1.Resource{}, s.fail()
}

func (s *stubResourceService) UpdateResource(context.Context, *v1.UpdateResourceRequest) (*v1.Resource, error) {
	return &v1.Resource{}, s.fail()
}

func (s *stubResourceService) DeleteResource(context.Context, *v1.DeleteResourceRequest) (*v1.Resource, error) {
	return &v1.Resource{}, s.fail()
}

func (s *stubResourceService) ListResources(context.Context, *v1.ListResourcesRequest) (*v1.ListResourcesResponse, error) {
	return &v1.ListResourcesResponse{}, s.fail()
}

func (s *stubResourceService) ListResourcesByKind(context.Context, *v1.ListResourcesByKindRequest) (*v1.ListResourcesResponse, error) {
	return &v1.ListResourcesResponse{}, s.fail()
}

func (s *stubResourceService) ImportResource(context.Context, *v1.ImportResourceRequest) (*v1.ImportResourceResponse, error) {
	return &v1.ImportResourceResponse{}, s.fail()
}

func (s *stubResourceService) CreateRelationship(context.Context, *v1.CreateRelationshipRequest) (*v1.ResourceRelationship, error) {
	return &v1.ResourceRelationship{}, s.fail()
}

func (s *stubResourceService) GetRelationship(context.Context, *v1.GetRelationshipRequest) (*v1.ResourceRelationship, error) {
	return &v1.ResourceRelationship{}, s.fail()
}

func (s *stubResourceService) DeleteRelationship(context.Context, *v1.DeleteRelationshipRequest) (*v1.ResourceRelationship, error) {
	return &v1.ResourceRelationship{}, s.fail()
}

func (s *stubResourceService) ListRelationships(context.Context, *v1.ListRelationshipsRequest) (*v1.ListRelationshipsResponse, error) {
	return &v1.ListRelationshipsResponse{}, s.fail()
}

func (s *stubResourceService) ObserveResource(context.Context, *v1.ObserveResourceRequest) (*v1.Resource, error) {
	return &v1.Resource{}, s.fail()
}

func (s *stubResourceService) DiscoverUnmanaged(context.Context, *v1.DiscoverUnmanagedRequest) (*v1.DiscoverResponse, error) {
	return &v1.DiscoverResponse{}, s.fail()
}

func startPluginServer(t *testing.T, p *Plugin, resources v1.ResourceServiceServer) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := grpc.NewServer()
	v1.RegisterPluginExecutorServer(server, &executorServer{plugin: p, parent: NewServer(p, lis.Addr().String())})
	v1.RegisterResourceServiceServer(server, resources)
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)
	return lis.Addr().String()
}

func newTestClient(t *testing.T, endpoint string, retryConfig *RetryConfig, timeout time.Duration) *Client {
	t.Helper()
	client, err := NewClient(context.Background(), ClientConfig{Endpoint: endpoint, Timeout: timeout, Retry: retryConfig})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestClientExecutorAndResourceCalls(t *testing.T) {
	p := New(Config{ID: "test", Name: "Test", Version: "v1"})
	if err := p.Resource("resource", "v1").Handle("create", func(context.Context, *ResourceRequest) (*ResourceResponse, error) {
		return &ResourceResponse{Success: true, Result: []byte(`{"id":"1"}`)}, nil
	}).Register(); err != nil {
		t.Fatalf("register resource: %v", err)
	}

	endpoint := startPluginServer(t, p, &stubResourceService{})
	client := newTestClient(t, endpoint, &RetryConfig{MaxAttempts: 2, InitialDelay: time.Millisecond, MaxDelay: time.Millisecond}, time.Second)
	ctx := context.Background()

	response, err := client.Invoke(ctx, &v1.InvokeRequest{RequestId: "req-1", Resource: "resource", Operation: "create"})
	if err != nil || !response.Success {
		t.Fatalf("unexpected invoke response %#v err %v", response, err)
	}

	operation, err := client.InvokeAsync(ctx, &v1.InvokeRequest{RequestId: "req-2", Resource: "resource", Operation: "create"})
	if err != nil || operation.OperationId != "req-2" {
		t.Fatalf("unexpected operation %#v err %v", operation, err)
	}
	if _, err := client.GetOperationStatus(ctx, &v1.GetOperationStatusRequest{OperationId: "req-2"}); err != nil {
		t.Fatalf("get operation status: %v", err)
	}
	if _, err := client.CancelOperation(ctx, &v1.CancelOperationRequest{OperationId: "req-2"}); err != nil {
		t.Fatalf("cancel operation: %v", err)
	}
	if reconcile, err := client.Reconcile(ctx, &v1.ReconcileRequest{}); err != nil || reconcile.Error == nil {
		t.Fatalf("unexpected reconcile response %#v err %v", reconcile, err)
	}
	if health, err := client.HealthCheck(ctx, &v1.HealthCheckRequest{}); err != nil || !health.Healthy {
		t.Fatalf("unexpected health response %#v err %v", health, err)
	}

	resourceCalls := map[string]func() error{
		"CreateResource":      func() error { _, err := client.CreateResource(ctx, &v1.CreateResourceRequest{}); return err },
		"GetResource":         func() error { _, err := client.GetResource(ctx, &v1.GetResourceRequest{}); return err },
		"UpdateResource":      func() error { _, err := client.UpdateResource(ctx, &v1.UpdateResourceRequest{}); return err },
		"DeleteResource":      func() error { _, err := client.DeleteResource(ctx, &v1.DeleteResourceRequest{}); return err },
		"ListResources":       func() error { _, err := client.ListResources(ctx, &v1.ListResourcesRequest{}); return err },
		"ListResourcesByKind": func() error { _, err := client.ListResourcesByKind(ctx, &v1.ListResourcesByKindRequest{}); return err },
		"ImportResource":      func() error { _, err := client.ImportResource(ctx, &v1.ImportResourceRequest{}); return err },
		"CreateRelationship":  func() error { _, err := client.CreateRelationship(ctx, &v1.CreateRelationshipRequest{}); return err },
		"GetRelationship":     func() error { _, err := client.GetRelationship(ctx, &v1.GetRelationshipRequest{}); return err },
		"DeleteRelationship":  func() error { _, err := client.DeleteRelationship(ctx, &v1.DeleteRelationshipRequest{}); return err },
		"ListRelationships":   func() error { _, err := client.ListRelationships(ctx, &v1.ListRelationshipsRequest{}); return err },
		"ObserveResource":     func() error { _, err := client.ObserveResource(ctx, &v1.ObserveResourceRequest{}); return err },
		"DiscoverUnmanaged":   func() error { _, err := client.DiscoverUnmanaged(ctx, &v1.DiscoverUnmanagedRequest{}); return err },
	}
	for name, call := range resourceCalls {
		if err := call(); err != nil {
			t.Fatalf("%s: unexpected error %v", name, err)
		}
	}
}

func TestClientRetriesTransientFailures(t *testing.T) {
	p := New(Config{ID: "test"})
	resources := &stubResourceService{failures: 1}
	endpoint := startPluginServer(t, p, resources)
	client := newTestClient(t, endpoint, &RetryConfig{MaxAttempts: 3, InitialDelay: time.Millisecond, MaxDelay: time.Millisecond}, time.Second)

	if _, err := client.GetResource(context.Background(), &v1.GetResourceRequest{}); err != nil {
		t.Fatalf("expected retry to recover, got %v", err)
	}
	if resources.calls != 2 {
		t.Fatalf("expected one retry, got %d calls", resources.calls)
	}
}

func TestClientUsesDefaultsWithoutRetryConfigOrTimeout(t *testing.T) {
	p := New(Config{ID: "test"})
	endpoint := startPluginServer(t, p, &stubResourceService{})
	client := newTestClient(t, endpoint, &RetryConfig{}, 0)

	if health, err := client.HealthCheck(context.Background(), &v1.HealthCheckRequest{}); err != nil || !health.Healthy {
		t.Fatalf("unexpected health response %#v err %v", health, err)
	}
}

func TestNewClientRejectsInvalidTLS(t *testing.T) {
	_, err := NewClient(context.Background(), ClientConfig{
		Endpoint:  "127.0.0.1:1",
		TLSConfig: &tls.TLSConfig{CaCert: "/nonexistent/ca.pem"},
	})
	if err == nil {
		t.Fatal("expected TLS configuration error")
	}
}
