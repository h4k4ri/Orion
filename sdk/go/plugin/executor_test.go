package plugin

import (
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/horizon/orion/sdk/go/health"
	"github.com/horizon/orion/sdk/go/middleware"
	v1 "github.com/horizon/orion/sdk/go/proto/plugin/v1"
	"github.com/horizon/orion/sdk/go/retry"
)

type stubChecker struct{ err error }

func (c stubChecker) Check(context.Context) error { return c.err }

func newExecutor(t *testing.T, setup func(*Plugin), opts ...ServerOption) (*Plugin, *Server, *executorServer) {
	t.Helper()
	p := New(Config{ID: "test", Name: "Test", Version: "v1"})
	if setup != nil {
		setup(p)
	}
	s := NewServer(p, "127.0.0.1:0", opts...)
	return p, s, &executorServer{plugin: p, parent: s}
}

func reserveAddress(t *testing.T) string {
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

func waitForServing(t *testing.T, address string) *Client {
	t.Helper()
	client, err := NewClient(context.Background(), ClientConfig{Endpoint: address, Timeout: time.Second})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := client.HealthCheck(context.Background(), &v1.HealthCheckRequest{}); err == nil {
			return client
		}
		if time.Now().After(deadline) {
			t.Fatalf("server did not become ready: %v", err)
		}
		time.Sleep(time.Millisecond)
	}
}

func waitForOperation(t *testing.T, e *executorServer, id string) *v1.OperationStatus {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		status, err := e.GetOperationStatus(context.Background(), &v1.GetOperationStatusRequest{OperationId: id})
		if err != nil {
			t.Fatalf("get operation status: %v", err)
		}
		if status.State != v1.OperationState_OPERATION_STATE_RUNNING &&
			status.State != v1.OperationState_OPERATION_STATE_PENDING &&
			status.State != v1.OperationState_OPERATION_STATE_CANCELLING {
			return status
		}
		if time.Now().After(deadline) {
			t.Fatalf("operation %s did not complete", id)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestInvokeRejectsNilRequest(t *testing.T) {
	_, _, executor := newExecutor(t, nil)
	response, err := executor.Invoke(context.Background(), nil)
	if err != nil {
		t.Fatalf("unexpected transport error: %v", err)
	}
	if response.Error == nil || response.Error.Code != "INVALID_REQUEST" {
		t.Fatalf("unexpected response %#v", response)
	}
}

func TestInvokeUnsupportedOperation(t *testing.T) {
	_, _, executor := newExecutor(t, nil)
	response, err := executor.Invoke(context.Background(), &v1.InvokeRequest{
		RequestId: "req-1", Resource: "orion.io/missing.contract", Operation: "create",
	})
	if err != nil {
		t.Fatalf("unexpected transport error: %v", err)
	}
	if response.Error == nil || response.Error.Code != "NOT_SUPPORTED" {
		t.Fatalf("unexpected response %#v", response)
	}
	if !strings.Contains(response.Error.Message, "orion.io/missing.contract") {
		t.Fatalf("unexpected message %q", response.Error.Message)
	}
}

func TestInvokeResourceHandlerOutcomes(t *testing.T) {
	t.Run("handler error", func(t *testing.T) {
		_, _, executor := newExecutor(t, func(p *Plugin) {
			_ = p.Resource("resource", "v1").Handle("create", func(context.Context, *ResourceRequest) (*ResourceResponse, error) {
				return nil, status.Error(codes.Internal, "backend unavailable")
			}).Register()
		})
		response, _ := executor.Invoke(context.Background(), &v1.InvokeRequest{Resource: "resource", Operation: "create"})
		if response.Error == nil || response.Error.Code != "INTERNAL" || !strings.Contains(response.Error.Message, "backend unavailable") {
			t.Fatalf("unexpected response %#v", response)
		}
	})

	t.Run("nil response", func(t *testing.T) {
		_, _, executor := newExecutor(t, func(p *Plugin) {
			_ = p.Resource("resource", "v1").Handle("create", func(context.Context, *ResourceRequest) (*ResourceResponse, error) {
				return nil, nil
			}).Register()
		})
		response, _ := executor.Invoke(context.Background(), &v1.InvokeRequest{Resource: "resource", Operation: "create"})
		if response.Error == nil || response.Error.Code != "INVALID_RESPONSE" {
			t.Fatalf("unexpected response %#v", response)
		}
	})

	t.Run("handler error payload", func(t *testing.T) {
		_, _, executor := newExecutor(t, func(p *Plugin) {
			_ = p.Resource("resource", "v1").Handle("create", func(context.Context, *ResourceRequest) (*ResourceResponse, error) {
				return &ResourceResponse{Success: false, Error: &Error{Code: "QUOTA", Message: "quota exceeded"}}, nil
			}).Register()
		})
		response, _ := executor.Invoke(context.Background(), &v1.InvokeRequest{Resource: "resource", Operation: "create"})
		if response.Success || response.Error == nil || response.Error.Code != "QUOTA" {
			t.Fatalf("unexpected response %#v", response)
		}
	})
}

func TestInvokePassesPayloadAndConvertsResults(t *testing.T) {
	var payload string
	_, _, executor := newExecutor(t, func(p *Plugin) {
		_ = p.Resource("resource", "v1").
			Handle("object", func(_ context.Context, req *ResourceRequest) (*ResourceResponse, error) {
				payload = string(req.Payload)
				return &ResourceResponse{Success: true, Result: []byte(`{"id":"1"}`)}, nil
			}).
			Handle("invalid", func(context.Context, *ResourceRequest) (*ResourceResponse, error) {
				return &ResourceResponse{Success: true, Result: []byte("not-json")}, nil
			}).
			Handle("array", func(context.Context, *ResourceRequest) (*ResourceResponse, error) {
				return &ResourceResponse{Success: true, Result: []byte(`[1,2]`)}, nil
			}).
			Handle("empty", func(context.Context, *ResourceRequest) (*ResourceResponse, error) {
				return &ResourceResponse{Success: true}, nil
			}).
			Register()
	})

	response, _ := executor.Invoke(context.Background(), &v1.InvokeRequest{Resource: "resource", Operation: "object"})
	if response.Success == false || response.Result.AsMap()["id"] != "1" {
		t.Fatalf("unexpected response %#v", response)
	}
	if payload != "{}" {
		t.Fatalf("expected empty payload to be a JSON object, got %q", payload)
	}

	input, _ := structpb.NewStruct(map[string]interface{}{"name": "data"})
	response, _ = executor.Invoke(context.Background(), &v1.InvokeRequest{Resource: "resource", Operation: "object", Payload: input})
	if response.Success == false || !strings.Contains(payload, "data") {
		t.Fatalf("unexpected payload %q", payload)
	}

	response, _ = executor.Invoke(context.Background(), &v1.InvokeRequest{Resource: "resource", Operation: "invalid"})
	if response.Result.AsMap()["value"] != "not-json" {
		t.Fatalf("unexpected response %#v", response)
	}

	response, _ = executor.Invoke(context.Background(), &v1.InvokeRequest{Resource: "resource", Operation: "array"})
	if values, ok := response.Result.AsMap()["value"].([]interface{}); !ok || len(values) != 2 {
		t.Fatalf("unexpected response %#v", response)
	}

	response, _ = executor.Invoke(context.Background(), &v1.InvokeRequest{Resource: "resource", Operation: "empty"})
	if response.Success == false || len(response.Result.AsMap()) != 0 {
		t.Fatalf("unexpected response %#v", response)
	}
}

func TestInvokeRelationshipServiceAndWorkflowErrors(t *testing.T) {
	_, _, executor := newExecutor(t, func(p *Plugin) {
		_ = p.Relationship("relationship", "source").
			Handle("fail", func(context.Context, *RelationshipRequest) (*RelationshipResponse, error) {
				return nil, status.Error(codes.Internal, "failed")
			}).
			Handle("nil", func(context.Context, *RelationshipRequest) (*RelationshipResponse, error) {
				return nil, nil
			}).
			Register()
		_ = p.Service("service", "v1").
			Handle("fail", func(context.Context, *ServiceRequest) (*ServiceResponse, error) {
				return nil, status.Error(codes.Internal, "failed")
			}).
			Handle("nil", func(context.Context, *ServiceRequest) (*ServiceResponse, error) {
				return nil, nil
			}).
			Register()
		_ = p.Workflow("workflow", "v1").
			Handle("fail", func(context.Context, *WorkflowRequest) (*WorkflowResponse, error) {
				return nil, status.Error(codes.Internal, "failed")
			}).
			Handle("nil", func(context.Context, *WorkflowRequest) (*WorkflowResponse, error) {
				return nil, nil
			}).
			Register()
	})

	cases := []struct {
		resource, operation string
	}{
		{resource: "relationship", operation: "source:fail"},
		{resource: "relationship", operation: "source:nil"},
		{resource: "service", operation: "fail"},
		{resource: "service", operation: "nil"},
		{resource: "workflow", operation: "fail"},
		{resource: "workflow", operation: "nil"},
	}
	for _, tc := range cases {
		response, err := executor.Invoke(context.Background(), &v1.InvokeRequest{Resource: tc.resource, Operation: tc.operation})
		if err != nil {
			t.Fatalf("%s/%s: unexpected transport error: %v", tc.resource, tc.operation, err)
		}
		if response.Error == nil {
			t.Fatalf("%s/%s: expected error response, got %#v", tc.resource, tc.operation, response)
		}
		if strings.HasSuffix(tc.operation, "fail") && response.Error.Code != "INTERNAL" {
			t.Fatalf("%s/%s: expected INTERNAL, got %#v", tc.resource, tc.operation, response.Error)
		}
		if strings.HasSuffix(tc.operation, "nil") && response.Error.Code != "INVALID_RESPONSE" {
			t.Fatalf("%s/%s: expected INVALID_RESPONSE, got %#v", tc.resource, tc.operation, response.Error)
		}
	}
}

func TestInvokeAppliesTimeout(t *testing.T) {
	_, _, executor := newExecutor(t, func(p *Plugin) {
		_ = p.Resource("resource", "v1").Handle("slow", func(ctx context.Context, _ *ResourceRequest) (*ResourceResponse, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}).Register()
	}, WithTimeout(5*time.Millisecond))

	response, err := executor.Invoke(context.Background(), &v1.InvokeRequest{Resource: "resource", Operation: "slow"})
	if err != nil {
		t.Fatalf("unexpected transport error: %v", err)
	}
	if response.Error == nil || response.Error.Code != "INTERNAL" || !strings.Contains(response.Error.Message, "deadline exceeded") {
		t.Fatalf("unexpected response %#v", response)
	}
}

func TestInvokeRetriesTransientFailures(t *testing.T) {
	calls := 0
	_, _, executor := newExecutor(t, func(p *Plugin) {
		_ = p.Resource("resource", "v1").Handle("create", func(context.Context, *ResourceRequest) (*ResourceResponse, error) {
			calls++
			if calls < 2 {
				return nil, status.Error(codes.Unavailable, "try again")
			}
			return &ResourceResponse{Success: true, Result: []byte(`{"id":"1"}`)}, nil
		}).Register()
	}, WithRetry(retry.Config{MaxAttempts: 3, InitialDelay: time.Millisecond, MaxDelay: time.Millisecond}))

	response, err := executor.Invoke(context.Background(), &v1.InvokeRequest{Resource: "resource", Operation: "create"})
	if err != nil || !response.Success {
		t.Fatalf("unexpected response %#v err %v", response, err)
	}
	if calls != 2 {
		t.Fatalf("expected one retry, got %d calls", calls)
	}
}

func TestInvokeRetriesExhausted(t *testing.T) {
	calls := 0
	_, _, executor := newExecutor(t, func(p *Plugin) {
		_ = p.Resource("resource", "v1").Handle("create", func(context.Context, *ResourceRequest) (*ResourceResponse, error) {
			calls++
			return nil, status.Error(codes.Unavailable, "down")
		}).Register()
	}, WithRetry(retry.Config{MaxAttempts: 2, InitialDelay: time.Millisecond, MaxDelay: time.Millisecond}))

	response, _ := executor.Invoke(context.Background(), &v1.InvokeRequest{Resource: "resource", Operation: "create"})
	if response.Error == nil || !strings.Contains(response.Error.Message, "retry exhausted after 2 attempts") {
		t.Fatalf("unexpected response %#v", response)
	}
	if calls != 2 {
		t.Fatalf("unexpected call count %d", calls)
	}
}

func TestWithRetryDefaultsInvalidConfig(t *testing.T) {
	_, server, _ := newExecutor(t, nil, WithRetry(retry.Config{}))
	if !server.retryEnabled || server.retryConfig.MaxAttempts != retry.DefaultConfig.MaxAttempts {
		t.Fatalf("expected default retry config, got %+v", server.retryConfig)
	}
}

func TestInvokeAsyncCompletesOperation(t *testing.T) {
	var fail bool
	_, _, executor := newExecutor(t, func(p *Plugin) {
		_ = p.Resource("resource", "v1").Handle("create", func(context.Context, *ResourceRequest) (*ResourceResponse, error) {
			if fail {
				return &ResourceResponse{Success: false, Error: &Error{Code: "QUOTA", Message: "quota exceeded"}}, nil
			}
			return &ResourceResponse{Success: true, Result: []byte(`{"id":"1"}`)}, nil
		}).Register()
	})

	operation, err := executor.InvokeAsync(context.Background(), &v1.InvokeRequest{RequestId: "req-1", Resource: "resource", Operation: "create"})
	if err != nil {
		t.Fatalf("invoke async: %v", err)
	}
	if operation.OperationId != "req-1" || operation.State != v1.OperationState_OPERATION_STATE_RUNNING {
		t.Fatalf("unexpected operation %#v", operation)
	}

	final := waitForOperation(t, executor, "req-1")
	if final.State != v1.OperationState_OPERATION_STATE_SUCCEEDED || final.ProgressPercent != 100 {
		t.Fatalf("unexpected final operation %#v", final)
	}
	if final.Result.AsMap()["id"] != "1" || final.CompletedAt == nil {
		t.Fatalf("unexpected final operation %#v", final)
	}

	fail = true
	if _, err := executor.InvokeAsync(context.Background(), &v1.InvokeRequest{RequestId: "req-2", Resource: "resource", Operation: "create"}); err != nil {
		t.Fatalf("invoke async: %v", err)
	}
	final = waitForOperation(t, executor, "req-2")
	if final.State != v1.OperationState_OPERATION_STATE_FAILED || final.Error == nil || final.Error.Code != "QUOTA" {
		t.Fatalf("unexpected failed operation %#v", final)
	}
}

func TestInvokeAsyncUsesIdempotencyKeyAndGeneratedID(t *testing.T) {
	_, _, executor := newExecutor(t, func(p *Plugin) {
		_ = p.Resource("resource", "v1").Handle("create", func(context.Context, *ResourceRequest) (*ResourceResponse, error) {
			return &ResourceResponse{Success: true}, nil
		}).Register()
	})

	request := &v1.InvokeRequest{IdempotencyKey: "idem-1", RequestId: "req-1", Resource: "resource", Operation: "create"}
	first, err := executor.InvokeAsync(context.Background(), request)
	if err != nil {
		t.Fatalf("invoke async: %v", err)
	}
	second, err := executor.InvokeAsync(context.Background(), request)
	if err != nil {
		t.Fatalf("invoke async: %v", err)
	}
	if first.OperationId != "idem-1" || second.OperationId != "idem-1" {
		t.Fatalf("unexpected operation ids %q %q", first.OperationId, second.OperationId)
	}
	if first == second {
		t.Fatal("duplicate invocation must return a cloned operation")
	}
	waitForOperation(t, executor, "idem-1")

	generated, err := executor.InvokeAsync(context.Background(), &v1.InvokeRequest{Resource: "resource", Operation: "create"})
	if err != nil {
		t.Fatalf("invoke async: %v", err)
	}
	if !strings.HasPrefix(generated.OperationId, "operation-") {
		t.Fatalf("unexpected generated operation id %q", generated.OperationId)
	}
	waitForOperation(t, executor, generated.OperationId)
}

func TestInvokeAsyncRequiresRequest(t *testing.T) {
	_, _, executor := newExecutor(t, nil)
	if _, err := executor.InvokeAsync(context.Background(), nil); err == nil || status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument, got %v", err)
	}
}

func TestInvokeAsyncCancellation(t *testing.T) {
	started := make(chan struct{}, 1)
	_, _, executor := newExecutor(t, func(p *Plugin) {
		_ = p.Resource("resource", "v1").Handle("slow", func(ctx context.Context, _ *ResourceRequest) (*ResourceResponse, error) {
			started <- struct{}{}
			<-ctx.Done()
			return nil, ctx.Err()
		}).Register()
	})

	if _, err := executor.InvokeAsync(context.Background(), &v1.InvokeRequest{IdempotencyKey: "op-cancel", Resource: "resource", Operation: "slow"}); err != nil {
		t.Fatalf("invoke async: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not start")
	}

	cancelled, err := executor.CancelOperation(context.Background(), &v1.CancelOperationRequest{OperationId: "op-cancel"})
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if cancelled.State != v1.OperationState_OPERATION_STATE_CANCELLING {
		t.Fatalf("unexpected state %v", cancelled.State)
	}

	final := waitForOperation(t, executor, "op-cancel")
	if final.State != v1.OperationState_OPERATION_STATE_CANCELLED || final.Error == nil || final.Error.Code != "CANCELLED" {
		t.Fatalf("unexpected final operation %#v", final)
	}

	again, err := executor.CancelOperation(context.Background(), &v1.CancelOperationRequest{OperationId: "op-cancel"})
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if again.State != v1.OperationState_OPERATION_STATE_CANCELLED {
		t.Fatalf("expected terminal state to be preserved, got %v", again.State)
	}
}

func TestOperationStatusAndCancelUnknown(t *testing.T) {
	_, _, executor := newExecutor(t, nil)

	statusValue, err := executor.GetOperationStatus(context.Background(), &v1.GetOperationStatusRequest{OperationId: "missing"})
	if err != nil {
		t.Fatalf("get status: %v", err)
	}
	if statusValue.State != v1.OperationState_OPERATION_STATE_UNSPECIFIED || statusValue.Error.Code != "NOT_FOUND" {
		t.Fatalf("unexpected status %#v", statusValue)
	}

	cancelled, err := executor.CancelOperation(context.Background(), &v1.CancelOperationRequest{OperationId: "missing"})
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if cancelled.Error == nil || cancelled.Error.Code != "NOT_FOUND" {
		t.Fatalf("unexpected cancel response %#v", cancelled)
	}
}

func TestReconcileIsOwnedByCore(t *testing.T) {
	_, _, executor := newExecutor(t, nil)
	response, err := executor.Reconcile(context.Background(), &v1.ReconcileRequest{})
	if err != nil || response.Error == nil || response.Error.Code != "NOT_SUPPORTED" {
		t.Fatalf("unexpected reconcile response %#v err %v", response, err)
	}
}

func TestHealthCheck(t *testing.T) {
	_, _, executor := newExecutor(t, nil)
	response, err := executor.HealthCheck(context.Background(), &v1.HealthCheckRequest{})
	if err != nil || !response.Healthy || response.Message != "ok" {
		t.Fatalf("unexpected health response %#v err %v", response, err)
	}

	healthy := health.NewGRPCServer()
	healthy.Register("storage", stubChecker{})
	_, _, executor = newExecutor(t, nil, WithHealthServer(healthy))
	response, _ = executor.HealthCheck(context.Background(), &v1.HealthCheckRequest{})
	if !response.Healthy || response.Message != "healthy" {
		t.Fatalf("unexpected healthy response %#v", response)
	}

	unhealthy := health.NewGRPCServer()
	unhealthy.Register("database", stubChecker{err: status.Error(codes.Unavailable, "down")})
	_, _, executor = newExecutor(t, nil, WithHealthServer(unhealthy))
	response, _ = executor.HealthCheck(context.Background(), &v1.HealthCheckRequest{})
	if response.Healthy || !strings.HasPrefix(response.Message, "unhealthy") {
		t.Fatalf("unexpected unhealthy response %#v", response)
	}

	empty := health.NewGRPCServer()
	_, _, executor = newExecutor(t, nil, WithHealthServer(empty))
	response, _ = executor.HealthCheck(context.Background(), &v1.HealthCheckRequest{})
	if response.Healthy || !strings.HasPrefix(response.Message, "unknown") {
		t.Fatalf("unexpected check error response %#v", response)
	}
}

func TestProtocolHelpers(t *testing.T) {
	if role, operation := splitRelationshipOperation("source:attach"); role != "source" || operation != "attach" {
		t.Fatalf("unexpected split %q %q", role, operation)
	}
	if role, operation := splitRelationshipOperation("attach"); role != "" || operation != "attach" {
		t.Fatalf("unexpected split %q %q", role, operation)
	}
	if toProtoError(nil) != nil {
		t.Fatal("expected nil proto error")
	}
	if converted := toProtoError(&Error{Code: "CODE", Message: "message"}); converted.Code != "CODE" || converted.Message != "message" {
		t.Fatalf("unexpected converted error %#v", converted)
	}
}

func TestServeListenError(t *testing.T) {
	p := New(Config{ID: "test"})
	if err := NewServer(p, "not-a-valid-address").Serve(context.Background()); err == nil {
		t.Fatal("expected listen error")
	}
}

func TestServeRejectsRunningServerAndStops(t *testing.T) {
	p := New(Config{ID: "test"})
	address := reserveAddress(t)
	server := NewServer(p, address)
	server.Stop()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- server.Serve(ctx) }()

	waitForServing(t, address)

	if err := server.Serve(ctx); err == nil || err.Error() != "server already running" {
		t.Fatalf("expected already running error, got %v", err)
	}

	server.Stop()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("unexpected serve error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not stop")
	}
}

func TestPluginServeHonoursEnvironment(t *testing.T) {
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "nested", "plugin.json")
	t.Setenv("ORION_PLUGIN_MANIFEST", manifestPath)
	t.Setenv("ORION_PLUGIN_ENDPOINT", "not-a-valid-address")

	p := New(Config{ID: "test", Name: "Test", Version: "1.0.0"})
	if err := p.Serve(context.Background(), "127.0.0.1:0"); err == nil {
		t.Fatal("expected listen error from overridden endpoint")
	}
	if _, err := os.Stat(manifestPath); err != nil {
		t.Fatalf("expected manifest to be written: %v", err)
	}
}

func TestPluginServeReportsManifestError(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "file")
	if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	t.Setenv("ORION_PLUGIN_MANIFEST", filepath.Join(filePath, "plugin.json"))

	p := New(Config{ID: "test"})
	err := p.Serve(context.Background(), "127.0.0.1:0")
	if err == nil || !strings.Contains(err.Error(), "write plugin manifest") {
		t.Fatalf("expected manifest error, got %v", err)
	}
}

func TestServeAppliesInterceptorsAndLogger(t *testing.T) {
	p := New(Config{ID: "test"})
	address := reserveAddress(t)
	logger := middleware.NewLogging(slog.New(slog.NewTextHandler(io.Discard, nil)))
	server := NewServer(p, address,
		WithUnaryInterceptor(func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
			return handler(ctx, req)
		}),
		WithStreamInterceptor(func(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
			return handler(srv, ss)
		}),
		WithLogger(logger),
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- server.Serve(ctx) }()

	waitForServing(t, address)

	server.Stop()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("unexpected serve error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not stop")
	}
}
