package operationclient

import (
	"context"
	"net"
	"testing"
	"time"

	commonv1 "github.com/horizon/orion/gen/go/common/v1"
	operationv1 "github.com/horizon/orion/gen/go/operation/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type fakeOperationService struct {
	operationv1.UnimplementedOperationServiceServer
	operation *operationv1.Operation
	err       error
	failures  int
	calls     int
}

func (f *fakeOperationService) GetOperation(_ context.Context, _ *operationv1.GetOperationRequest) (*operationv1.Operation, error) {
	f.calls++
	if f.calls <= f.failures {
		return nil, status.Error(codes.Unavailable, "operation store warming up")
	}
	if f.err != nil {
		return nil, f.err
	}
	return f.operation, nil
}

func newTestServer(t *testing.T, impl operationv1.OperationServiceServer) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := grpc.NewServer()
	operationv1.RegisterOperationServiceServer(server, impl)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	return listener.Addr().String()
}

func sampleOperation() *operationv1.Operation {
	created := timestamppb.New(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	started := timestamppb.New(created.AsTime().Add(time.Second))
	finished := timestamppb.New(created.AsTime().Add(2 * time.Second))
	return &operationv1.Operation{
		Id:            &commonv1.OperationID{Value: "op-1"},
		ResourceType:  "server",
		ResourceId:    &commonv1.ResourceID{Value: "srv-1"},
		ProjectId:     &commonv1.ProjectID{Value: "proj-1"},
		RequestId:     &commonv1.RequestID{Value: "req-1"},
		OperationType: "create",
		State:         operationv1.OperationState_OPERATION_STATE_SUCCEEDED,
		CurrentStep:   "finalize",
		Attempt:       2,
		CreatedAt:     created,
		StartedAt:     started,
		FinishedAt:    finished,
		ErrorCode:     "E_STEP",
		ErrorMessage:  "step failed once",
		Events: []*operationv1.OperationEvent{
			{
				Id:          &commonv1.ResourceID{Value: "evt-1"},
				OperationId: &commonv1.OperationID{Value: "op-1"},
				Sequence:    7,
				EventType:   operationv1.EventType_EVENT_TYPE_STATE_TRANSITION,
				FromState:   "PENDING",
				ToState:     "RUNNING",
				Step:        "schedule",
				CreatedAt:   created,
				Payload:     &anypb.Any{TypeUrl: "type.googleapis.com/test", Value: []byte("payload")},
			},
		},
	}
}

func TestGetOperation(t *testing.T) {
	impl := &fakeOperationService{operation: sampleOperation()}
	client := New(newTestServer(t, impl))
	defer client.Close()

	operation, err := client.GetOperation(context.Background(), "op-1")
	if err != nil {
		t.Fatalf("GetOperation: %v", err)
	}
	if operation.ID != "op-1" || operation.ResourceID != "srv-1" || operation.ProjectID != "proj-1" || operation.RequestID != "req-1" {
		t.Fatalf("unexpected identifiers: %+v", operation)
	}
	if operation.ResourceType != "server" || operation.OperationType != "create" || operation.State != "SUCCEEDED" {
		t.Fatalf("unexpected operation metadata: %+v", operation)
	}
	if operation.CurrentStep != "finalize" || operation.Attempt != 2 {
		t.Fatalf("unexpected step/attempt: %+v", operation)
	}
	if operation.StartedAt == nil || operation.FinishedAt == nil || operation.CreatedAt.IsZero() {
		t.Fatalf("timestamps not mapped: %+v", operation)
	}
	if operation.ErrorCode != "E_STEP" || operation.ErrorMessage != "step failed once" {
		t.Fatalf("error fields not mapped: %+v", operation)
	}
	if len(operation.Events) != 1 {
		t.Fatalf("events: got %d, want 1", len(operation.Events))
	}
	event := operation.Events[0]
	if event.ID != "evt-1" || event.OperationID != "op-1" || event.Sequence != 7 {
		t.Fatalf("unexpected event identifiers: %+v", event)
	}
	if event.EventType != "EVENT_TYPE_STATE_TRANSITION" || event.FromState != "PENDING" || event.ToState != "RUNNING" || event.Step != "schedule" {
		t.Fatalf("unexpected event payload: %+v", event)
	}
	if string(event.Payload) != "payload" || event.CreatedAt.IsZero() {
		t.Fatalf("unexpected event payload/created: %+v", event)
	}
	if impl.calls != 1 {
		t.Fatalf("calls: got %d, want 1", impl.calls)
	}
}

func TestGetOperationRetriesUnavailable(t *testing.T) {
	impl := &fakeOperationService{operation: sampleOperation(), failures: 2}
	client := New(newTestServer(t, impl))
	defer client.Close()

	operation, err := client.GetOperation(context.Background(), "op-1")
	if err != nil {
		t.Fatalf("GetOperation: %v", err)
	}
	if operation.ID != "op-1" {
		t.Fatalf("unexpected operation: %+v", operation)
	}
	if impl.calls != 3 {
		t.Fatalf("calls: got %d, want 3 after two retries", impl.calls)
	}
}

func TestGetOperationPropagatesError(t *testing.T) {
	impl := &fakeOperationService{err: status.Error(codes.NotFound, "operation not found")}
	client := New(newTestServer(t, impl))
	defer client.Close()

	if _, err := client.GetOperation(context.Background(), "missing"); err == nil {
		t.Fatal("got nil error")
	}
	if impl.calls != 1 {
		t.Fatalf("non-retryable errors must not be retried: got %d calls", impl.calls)
	}
}

func TestGetOperationTransportFailure(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()

	client := New(addr)
	defer client.Close()
	if _, err := client.GetOperation(context.Background(), "op-1"); err == nil {
		t.Fatal("got nil error against a closed listener")
	}
}

func TestFromProtoWithoutOptionalFields(t *testing.T) {
	operation := fromProto(&operationv1.Operation{State: operationv1.OperationState_OPERATION_STATE_RUNNING})
	if operation.State != "RUNNING" {
		t.Fatalf("state: got %q", operation.State)
	}
	if operation.ID != "" || operation.ResourceID != "" || operation.ProjectID != "" || operation.RequestID != "" {
		t.Fatalf("optional identifiers must stay empty: %+v", operation)
	}
	if operation.StartedAt != nil || operation.FinishedAt != nil {
		t.Fatalf("optional timestamps must stay nil: %+v", operation)
	}
	if len(operation.Events) != 0 {
		t.Fatalf("events: got %d, want 0", len(operation.Events))
	}
}

func TestFromProtoKeepsZeroTimestamps(t *testing.T) {
	operation := fromProto(&operationv1.Operation{
		CreatedAt: &timestamppb.Timestamp{},
		Events:    []*operationv1.OperationEvent{{Sequence: 1, CreatedAt: &timestamppb.Timestamp{}}},
	})
	epoch := time.Unix(0, 0).UTC()
	if !operation.CreatedAt.Equal(epoch) {
		t.Fatalf("zero timestamp must map to the epoch: %v", operation.CreatedAt)
	}
	if len(operation.Events) != 1 {
		t.Fatalf("events: got %d, want 1", len(operation.Events))
	}
	event := operation.Events[0]
	if event.ID != "" || event.OperationID != "" || event.Sequence != 1 || event.Payload != nil {
		t.Fatalf("unexpected event: %+v", event)
	}
	if !event.CreatedAt.Equal(epoch) {
		t.Fatalf("event created_at must map to the epoch: %v", event.CreatedAt)
	}
}

func TestStateName(t *testing.T) {
	cases := map[operationv1.OperationState]string{
		operationv1.OperationState_OPERATION_STATE_UNSPECIFIED: "RUNNING",
		operationv1.OperationState_OPERATION_STATE_PENDING:     "PENDING",
		operationv1.OperationState_OPERATION_STATE_RUNNING:     "RUNNING",
		operationv1.OperationState_OPERATION_STATE_SUCCEEDED:   "SUCCEEDED",
		operationv1.OperationState_OPERATION_STATE_FAILED:      "FAILED",
		operationv1.OperationState_OPERATION_STATE_CANCELLED:   "CANCELLED",
		operationv1.OperationState_OPERATION_STATE_TIMED_OUT:   "TIMED_OUT",
	}
	for state, want := range cases {
		if got := stateName(state); got != want {
			t.Fatalf("stateName(%v): got %q, want %q", state, got, want)
		}
	}
}

func TestRetryRPCStopsOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := retryRPC(ctx, func(context.Context) error {
		return status.Error(codes.Unavailable, "down")
	})
	if err == nil {
		t.Fatal("got nil error")
	}
}

func TestNewAndClose(t *testing.T) {
	client := New("127.0.0.1:1")
	if client == nil {
		t.Fatal("New returned nil")
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
