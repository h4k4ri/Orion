package client

import (
	"context"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	v1 "github.com/horizon/orion/sdk/go/proto/plugin/v1"
	oriontls "github.com/horizon/orion/sdk/go/tls"
)

func startResourceServer(t *testing.T) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := grpc.NewServer()
	v1.RegisterResourceServiceServer(server, &v1.UnimplementedResourceServiceServer{})
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)
	return lis.Addr().String()
}

func TestClientCallsResourceService(t *testing.T) {
	endpoint := startResourceServer(t)
	c, err := New(context.Background(), Config{Endpoint: endpoint, Timeout: time.Second})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer c.Close()

	ctx := context.Background()
	calls := map[string]func() error{
		"CreateResource":      func() error { _, err := c.CreateResource(ctx, &v1.CreateResourceRequest{}); return err },
		"GetResource":         func() error { _, err := c.GetResource(ctx, &v1.GetResourceRequest{}); return err },
		"UpdateResource":      func() error { _, err := c.UpdateResource(ctx, &v1.UpdateResourceRequest{}); return err },
		"DeleteResource":      func() error { _, err := c.DeleteResource(ctx, &v1.DeleteResourceRequest{}); return err },
		"ListResources":       func() error { _, err := c.ListResources(ctx, &v1.ListResourcesRequest{}); return err },
		"ListResourcesByKind": func() error { _, err := c.ListResourcesByKind(ctx, &v1.ListResourcesByKindRequest{}); return err },
		"ImportResource":      func() error { _, err := c.ImportResource(ctx, &v1.ImportResourceRequest{}); return err },
		"CreateRelationship":  func() error { _, err := c.CreateRelationship(ctx, &v1.CreateRelationshipRequest{}); return err },
		"GetRelationship":     func() error { _, err := c.GetRelationship(ctx, &v1.GetRelationshipRequest{}); return err },
		"DeleteRelationship":  func() error { _, err := c.DeleteRelationship(ctx, &v1.DeleteRelationshipRequest{}); return err },
		"ListRelationships":   func() error { _, err := c.ListRelationships(ctx, &v1.ListRelationshipsRequest{}); return err },
		"ObserveResource":     func() error { _, err := c.ObserveResource(ctx, &v1.ObserveResourceRequest{}); return err },
		"DiscoverUnmanaged":   func() error { _, err := c.DiscoverUnmanaged(ctx, &v1.DiscoverUnmanagedRequest{}); return err },
	}
	for name, call := range calls {
		if err := call(); status.Code(err) != codes.Unimplemented {
			t.Fatalf("%s: expected Unimplemented, got %v", name, err)
		}
	}
}

func TestClientWithoutTimeout(t *testing.T) {
	endpoint := startResourceServer(t)
	c, err := New(context.Background(), Config{Endpoint: endpoint})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer c.Close()

	if _, err := c.GetResource(context.Background(), &v1.GetResourceRequest{}); status.Code(err) != codes.Unimplemented {
		t.Fatalf("expected Unimplemented, got %v", err)
	}
}

func TestNewClientRejectsInvalidTLS(t *testing.T) {
	_, err := New(context.Background(), Config{
		Endpoint:  "127.0.0.1:1",
		TLSConfig: &oriontls.TLSConfig{CaCert: "/nonexistent/ca.pem"},
	})
	if err == nil {
		t.Fatal("expected TLS configuration error")
	}
}
