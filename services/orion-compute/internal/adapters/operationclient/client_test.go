package operationclient

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	commonv1 "github.com/horizon/orion/gen/go/common/v1"
	operationv1 "github.com/horizon/orion/gen/go/operation/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type fakeOperationServer struct {
	operationv1.UnimplementedOperationServiceServer

	mu              sync.Mutex
	createErr       error
	getErr          error
	transitionErrs  []error
	createCalls     int
	getCalls        int
	transitionCalls int
	lastCreate      *operationv1.CreateOperationRequest
	lastTransition  *operationv1.TransitionOperationRequest
}

func (f *fakeOperationServer) CreateOperation(_ context.Context, req *operationv1.CreateOperationRequest) (*operationv1.Operation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createCalls++
	f.lastCreate = req
	if f.createErr != nil {
		return nil, f.createErr
	}
	return &operationv1.Operation{
		Id:            &commonv1.OperationID{Value: req.GetId()},
		ResourceType:  req.GetResourceType(),
		ResourceId:    &commonv1.ResourceID{Value: req.GetResourceId()},
		ProjectId:     &commonv1.ProjectID{Value: req.GetProjectId()},
		RequestId:     &commonv1.RequestID{Value: req.GetRequestId()},
		OperationType: req.GetOperationType(),
		State:         operationv1.OperationState_OPERATION_STATE_RUNNING,
		CurrentStep:   "created",
		Attempt:       1,
		CreatedAt:     timestamppb.New(time.Unix(100, 0).UTC()),
	}, nil
}

func (f *fakeOperationServer) GetOperation(_ context.Context, req *operationv1.GetOperationRequest) (*operationv1.Operation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getCalls++
	if f.getErr != nil {
		return nil, f.getErr
	}
	return &operationv1.Operation{Id: &commonv1.OperationID{Value: req.GetId()}}, nil
}

func (f *fakeOperationServer) TransitionOperation(_ context.Context, req *operationv1.TransitionOperationRequest) (*emptypb.Empty, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.transitionCalls++
	f.lastTransition = req
	if len(f.transitionErrs) > 0 {
		err := f.transitionErrs[0]
		f.transitionErrs = f.transitionErrs[1:]
		if err != nil {
			return nil, err
		}
	}
	return &emptypb.Empty{}, nil
}

func newTestClient(t *testing.T, server *fakeOperationServer) *Client {
	t.Helper()

	listener := bufconn.Listen(1024 * 1024)
	grpcServer := grpc.NewServer()
	operationv1.RegisterOperationServiceServer(grpcServer, server)
	go func() {
		_ = grpcServer.Serve(listener)
	}()
	t.Cleanup(grpcServer.Stop)

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listener.Dial()
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dial bufnet: %v", err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
	})

	return &Client{conn: conn, client: operationv1.NewOperationServiceClient(conn)}
}

func TestNewAndClose(t *testing.T) {
	t.Parallel()

	client := New("passthrough:///unused")
	if client.client == nil {
		t.Fatal("expected operation client")
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close returned error: %v", err)
	}
}

func TestCreateOperation(t *testing.T) {
	t.Parallel()

	server := &fakeOperationServer{}
	client := newTestClient(t, server)

	operation, err := client.CreateOperation(context.Background(), CreateOperationRequest{
		ID:            "op-1",
		ResourceType:  "server",
		ResourceID:    "srv-1",
		ProjectID:     "proj-1",
		RequestID:     "req-1",
		OperationType: "server.create",
	})
	if err != nil {
		t.Fatalf("CreateOperation returned error: %v", err)
	}
	if operation.ID != "op-1" || operation.ResourceID != "srv-1" || operation.ProjectID != "proj-1" || operation.RequestID != "req-1" {
		t.Fatalf("unexpected operation: %#v", operation)
	}
	if operation.State != "RUNNING" || operation.CurrentStep != "created" || operation.Attempt != 1 {
		t.Fatalf("unexpected operation state: %#v", operation)
	}
	if !operation.CreatedAt.Equal(time.Unix(100, 0).UTC()) {
		t.Fatalf("unexpected created at: %v", operation.CreatedAt)
	}
	if server.lastCreate.GetId() != "op-1" || server.lastCreate.GetOperationType() != "server.create" {
		t.Fatalf("unexpected request: %#v", server.lastCreate)
	}
}

func TestCreateOperationWrapsServerError(t *testing.T) {
	t.Parallel()

	client := newTestClient(t, &fakeOperationServer{createErr: status.Error(codes.InvalidArgument, "bad request")})
	_, err := client.CreateOperation(context.Background(), CreateOperationRequest{})
	if status.Code(err) != codes.InvalidArgument || err.Error() != "create operation: rpc error: code = InvalidArgument desc = bad request" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestGetOperation(t *testing.T) {
	t.Parallel()

	client := newTestClient(t, &fakeOperationServer{})
	operation, err := client.GetOperation(context.Background(), "op-1")
	if err != nil {
		t.Fatalf("GetOperation returned error: %v", err)
	}
	if operation.ID != "op-1" {
		t.Fatalf("unexpected operation: %#v", operation)
	}
}

func TestGetOperationWrapsServerError(t *testing.T) {
	t.Parallel()

	client := newTestClient(t, &fakeOperationServer{getErr: status.Error(codes.NotFound, "missing")})
	_, err := client.GetOperation(context.Background(), "op-1")
	if status.Code(err) != codes.NotFound || err.Error() != "get operation: rpc error: code = NotFound desc = missing" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestTransitionOperation(t *testing.T) {
	t.Parallel()

	server := &fakeOperationServer{}
	client := newTestClient(t, server)

	err := client.TransitionOperation(context.Background(), "op-1", "SPAWNING", "send_spawn_command", []byte("payload"))
	if err != nil {
		t.Fatalf("TransitionOperation returned error: %v", err)
	}
	if server.transitionCalls != 1 {
		t.Fatalf("unexpected transition calls: %d", server.transitionCalls)
	}
	if server.lastTransition.GetOperationId() != "op-1" || server.lastTransition.GetState() != "SPAWNING" || server.lastTransition.GetStep() != "send_spawn_command" || string(server.lastTransition.GetPayload()) != "payload" {
		t.Fatalf("unexpected transition request: %#v", server.lastTransition)
	}
}

func TestTransitionOperationRetriesUnavailable(t *testing.T) {
	t.Parallel()

	server := &fakeOperationServer{
		transitionErrs: []error{
			status.Error(codes.Unavailable, "try again"),
			nil,
		},
	}
	client := newTestClient(t, server)

	if err := client.TransitionOperation(context.Background(), "op-1", "RUNNING", "", nil); err != nil {
		t.Fatalf("TransitionOperation returned error: %v", err)
	}
	if server.transitionCalls != 2 {
		t.Fatalf("expected retry, got %d calls", server.transitionCalls)
	}
}

func TestTransitionOperationDoesNotRetryInvalidArgument(t *testing.T) {
	t.Parallel()

	server := &fakeOperationServer{transitionErrs: []error{status.Error(codes.InvalidArgument, "bad")}}
	client := newTestClient(t, server)

	err := client.TransitionOperation(context.Background(), "op-1", "BAD", "", nil)
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unexpected error: %v", err)
	}
	if server.transitionCalls != 1 {
		t.Fatalf("expected single call, got %d", server.transitionCalls)
	}
}

func TestFailOperation(t *testing.T) {
	t.Parallel()

	server := &fakeOperationServer{}
	client := newTestClient(t, server)

	if err := client.FailOperation(context.Background(), "op-1", "boom"); err != nil {
		t.Fatalf("FailOperation returned error: %v", err)
	}
	if server.lastTransition.GetState() != "FAILED" || string(server.lastTransition.GetPayload()) != "boom" {
		t.Fatalf("unexpected transition: %#v", server.lastTransition)
	}
}

func TestFailOperationWrapsServerError(t *testing.T) {
	t.Parallel()

	server := &fakeOperationServer{transitionErrs: []error{status.Error(codes.PermissionDenied, "denied")}}
	client := newTestClient(t, server)

	err := client.FailOperation(context.Background(), "op-1", "boom")
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestFromProtoHandlesMissingOptionalFields(t *testing.T) {
	t.Parallel()

	result := fromProto(&operationv1.Operation{
		ResourceType:  "server",
		OperationType: "server.create",
		State:         operationv1.OperationState_OPERATION_STATE_PENDING,
		CurrentStep:   "validate",
		Attempt:       2,
	})
	if result.ID != "" || result.ResourceID != "" || result.ProjectID != "" || result.RequestID != "" {
		t.Fatalf("expected empty identifiers: %#v", result)
	}
	if result.State != "PENDING" || result.CurrentStep != "validate" || result.Attempt != 2 {
		t.Fatalf("unexpected result: %#v", result)
	}
	if !result.CreatedAt.IsZero() {
		t.Fatalf("expected zero created at: %v", result.CreatedAt)
	}
}

func TestStateName(t *testing.T) {
	t.Parallel()

	tests := map[operationv1.OperationState]string{
		operationv1.OperationState_OPERATION_STATE_UNSPECIFIED: "RUNNING",
		operationv1.OperationState_OPERATION_STATE_PENDING:     "PENDING",
		operationv1.OperationState_OPERATION_STATE_RUNNING:     "RUNNING",
		operationv1.OperationState_OPERATION_STATE_SUCCEEDED:   "SUCCEEDED",
		operationv1.OperationState_OPERATION_STATE_FAILED:      "FAILED",
		operationv1.OperationState_OPERATION_STATE_CANCELLED:   "CANCELLED",
		operationv1.OperationState_OPERATION_STATE_TIMED_OUT:   "TIMED_OUT",
	}
	for state, want := range tests {
		if got := stateName(state); got != want {
			t.Fatalf("stateName(%v) = %q, want %q", state, got, want)
		}
	}
}
