package sdk

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/horizon/orion/sdk/go/health"
	"github.com/horizon/orion/sdk/go/plugin"
	v1 "github.com/horizon/orion/sdk/go/proto/plugin/v1"
	"github.com/horizon/orion/sdk/go/retry"
	oriontls "github.com/horizon/orion/sdk/go/tls"
)

type stubChecker struct{ err error }

func (c stubChecker) Check(context.Context) error { return c.err }

func freeAddress(t *testing.T) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	address := lis.Addr().String()
	if err := lis.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}
	return address
}

func newPlugin(t *testing.T) *plugin.Plugin {
	t.Helper()
	p := plugin.New(plugin.Config{ID: "test", Name: "Test", Version: "1.0.0"})
	if err := p.Resource("resource", "v1").Handle("create", func(context.Context, *plugin.ResourceRequest) (*plugin.ResourceResponse, error) {
		return &plugin.ResourceResponse{Success: true, Result: []byte(`{"id":"1"}`)}, nil
	}).Register(); err != nil {
		t.Fatalf("register resource: %v", err)
	}
	return p
}

func TestNewBuildsServerAndExposesHelpers(t *testing.T) {
	sdk, err := New(newPlugin(t), Config{
		Endpoint: "127.0.0.1:0",
		Health:   true,
		Metrics:  true,
		Timeout:  time.Second,
		Retry:    retry.DefaultConfig,
	})
	if err != nil {
		t.Fatalf("new sdk: %v", err)
	}
	defer sdk.Stop()

	sdk.RegisterHealthCheck("storage", stubChecker{})
	status, details := sdk.GetHealth()
	if status != health.StatusHealthy || details["storage"] != "healthy" {
		t.Fatalf("unexpected health status=%v details=%v", status, details)
	}

	sdk.RecordMetric("/orion.Plugin/Invoke", 25*time.Millisecond, true)
	snapshot := sdk.GetMetrics()
	if snapshot["/orion.Plugin/Invoke"].Requests != 1 {
		t.Fatalf("unexpected metrics %#v", snapshot)
	}

	if err := (&PluginSDK{}).Serve(context.Background()); err == nil {
		t.Fatal("expected error for uninitialized server")
	}
}

func TestGetHealthWithoutChecks(t *testing.T) {
	sdk, err := New(newPlugin(t), Config{Endpoint: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("new sdk: %v", err)
	}
	status, details := sdk.GetHealth()
	if status != health.StatusUnknown || details != nil {
		t.Fatalf("unexpected health status=%v details=%v", status, details)
	}
}

func TestServeAndWaitReportsListenError(t *testing.T) {
	sdk, err := New(newPlugin(t), Config{Endpoint: "not-a-valid-address"})
	if err != nil {
		t.Fatalf("new sdk: %v", err)
	}
	if err := sdk.ServeAndWait(); err == nil {
		t.Fatal("expected listen error")
	}
}

func TestServeAndClientRoundTrip(t *testing.T) {
	address := freeAddress(t)
	sdk, err := New(newPlugin(t), Config{
		Endpoint: address,
		Health:   true,
		Metrics:  true,
		Timeout:  2 * time.Second,
		Retry:    retry.DefaultConfig,
	})
	if err != nil {
		t.Fatalf("new sdk: %v", err)
	}
	defer sdk.Stop()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = sdk.Serve(ctx) }()

	client, err := NewClient(ClientConfig{Endpoint: address, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer client.Close()

	deadline := time.Now().Add(3 * time.Second)
	var healthResponse *v1.HealthCheckResponse
	for {
		healthResponse, err = client.HealthCheck(ctx, &v1.HealthCheckRequest{})
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server did not become ready: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.HasPrefix(healthResponse.Message, "unknown") {
		t.Fatalf("unexpected health response %#v", healthResponse)
	}

	response, err := client.Invoke(ctx, &v1.InvokeRequest{RequestId: "req-1", Resource: "resource", Operation: "create"})
	if err != nil || !response.Success || response.Result.AsMap()["id"] != "1" {
		t.Fatalf("unexpected invoke response %#v err %v", response, err)
	}

	operation, err := client.InvokeAsync(ctx, &v1.InvokeRequest{IdempotencyKey: "op-1", Resource: "resource", Operation: "create"})
	if err != nil || operation.OperationId != "op-1" {
		t.Fatalf("unexpected operation %#v err %v", operation, err)
	}
	if _, err := client.GetOperationStatus(ctx, &v1.GetOperationStatusRequest{OperationId: "op-1"}); err != nil {
		t.Fatalf("get operation status: %v", err)
	}
	if _, err := client.CancelOperation(ctx, &v1.CancelOperationRequest{OperationId: "op-1"}); err != nil {
		t.Fatalf("cancel operation: %v", err)
	}
	reconcile, err := client.Reconcile(ctx, &v1.ReconcileRequest{})
	if err != nil || reconcile.Error == nil || reconcile.Error.Code != "NOT_SUPPORTED" {
		t.Fatalf("unexpected reconcile response %#v err %v", reconcile, err)
	}
}

func TestNewClientRejectsInvalidTLS(t *testing.T) {
	_, err := NewClient(ClientConfig{
		Endpoint: "127.0.0.1:1",
		TLS:      &oriontls.Config{CaCertFile: "/nonexistent/ca.pem"},
	})
	if err == nil {
		t.Fatal("expected TLS configuration error")
	}
}
