package grpcadapter

import (
	"context"
	"errors"
	"testing"
	"time"

	operationv1 "github.com/horizon/orion/gen/go/operation/v1"
	"github.com/horizon/orion/services/orion-operation/internal/application"
	"github.com/horizon/orion/services/orion-operation/internal/domain"
	"github.com/horizon/orion/services/orion-operation/internal/ports"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type storeFake struct {
	ops           map[string]domain.Operation
	createErr     error
	getErr        error
	transitionErr error
}

func newStoreFake() *storeFake { return &storeFake{ops: map[string]domain.Operation{}} }

func (s *storeFake) CreateOperation(_ context.Context, op domain.Operation) (bool, error) {
	if s.createErr != nil {
		return false, s.createErr
	}
	s.ops[op.ID] = op
	return true, nil
}
func (s *storeFake) GetOperation(_ context.Context, id string) (domain.Operation, error) {
	if s.getErr != nil {
		return domain.Operation{}, s.getErr
	}
	op, ok := s.ops[id]
	if !ok {
		return domain.Operation{}, ports.ErrOperationNotFound
	}
	return op, nil
}
func (s *storeFake) UpdateOperation(_ context.Context, op domain.Operation) error {
	s.ops[op.ID] = op
	return nil
}
func (s *storeFake) ListOperations(context.Context, string) ([]domain.Operation, error) {
	return nil, nil
}
func (s *storeFake) AppendEvent(_ context.Context, ev domain.OperationEvent) error {
	op := s.ops[ev.OperationID]
	return s.UpdateOperation(context.Background(), op)
}
func (s *storeFake) GetNextSequence(context.Context, string) (int64, error) { return 1, nil }
func (s *storeFake) GetEvents(context.Context, string) ([]domain.OperationEvent, error) {
	return nil, nil
}
func (s *storeFake) InsertOutboxEvent(context.Context, ports.OutboxEvent) error { return nil }
func (s *storeFake) TransitionWithOutbox(_ context.Context, op domain.Operation, ev domain.OperationEvent, _ ports.OutboxEvent) error {
	if s.transitionErr != nil {
		return s.transitionErr
	}
	op.Version++
	s.ops[op.ID] = op
	return nil
}
func (s *storeFake) ListUnpublishedOutbox(context.Context, int) ([]ports.OutboxEventRecord, error) {
	return nil, nil
}
func (s *storeFake) MarkOutboxPublished(context.Context, string) error { return nil }
func (s *storeFake) MarkOutboxFailed(context.Context, ports.OutboxEventRecord, string) error {
	return nil
}
func (s *storeFake) TryAcquireOutboxLeader(context.Context) (ports.LeaderRelease, bool, error) {
	return func() {}, false, nil
}

func TestCreateOperation(t *testing.T) {
	store := newStoreFake()
	server := NewServer(application.NewService(store))

	op, err := server.CreateOperation(context.Background(), &operationv1.CreateOperationRequest{
		Id:            "op-1",
		ResourceType:  "instance",
		ResourceId:    "srv-1",
		ProjectId:     "proj-1",
		RequestId:     "req-1",
		OperationType: "create",
	})
	if err != nil {
		t.Fatalf("CreateOperation: %v", err)
	}
	if op.GetId().GetValue() != "op-1" || op.GetState() != operationv1.OperationState_OPERATION_STATE_PENDING || op.GetOperationType() != "create" {
		t.Fatalf("unexpected operation: %#v", op)
	}

	store.createErr = errors.New("db down")
	if _, err := server.CreateOperation(context.Background(), &operationv1.CreateOperationRequest{Id: "op-2"}); status.Code(err) != codes.Internal {
		t.Fatalf("expected internal error, got %v", err)
	}
}

func TestGetOperation(t *testing.T) {
	store := newStoreFake()
	server := NewServer(application.NewService(store))

	if _, err := server.GetOperation(context.Background(), &operationv1.GetOperationRequest{Id: "missing"}); status.Code(err) != codes.NotFound {
		t.Fatalf("expected not found, got %v", err)
	}

	now := time.Now().UTC()
	started := now.Add(-time.Minute)
	finished := now
	store.ops["op-1"] = domain.Operation{
		ID:            "op-1",
		ResourceType:  "instance",
		ResourceID:    "srv-1",
		ProjectID:     "proj-1",
		RequestID:     "req-1",
		OperationType: "create",
		State:         domain.StateFailed,
		CurrentStep:   domain.StepValidateIdentity,
		Attempt:       2,
		CreatedAt:     now,
		StartedAt:     &started,
		FinishedAt:    &finished,
		ErrorCode:     "E",
		ErrorMessage:  "boom",
		Events: []domain.OperationEvent{
			{ID: "ev-1", EventType: string(domain.EventTypeStateTransition), Payload: []byte("x")},
			{ID: "ev-2", EventType: string(domain.EventTypeCommandSent)},
			{ID: "ev-3", EventType: string(domain.EventTypeStepStarted)},
			{ID: "ev-4", EventType: "unknown"},
		},
	}
	op, err := server.GetOperation(context.Background(), &operationv1.GetOperationRequest{Id: "op-1"})
	if err != nil {
		t.Fatalf("GetOperation: %v", err)
	}
	if op.GetStartedAt() == nil || op.GetFinishedAt() == nil || op.GetErrorCode() != "E" || op.GetAttempt() != 2 {
		t.Fatalf("unexpected operation: %#v", op)
	}
	if len(op.GetEvents()) != 0 {
		t.Fatalf("expected store events to be empty, got %#v", op.GetEvents())
	}

	mapped := toProto(domain.Operation{
		ID:        "op-2",
		CreatedAt: now,
		Events: []domain.OperationEvent{
			{ID: "ev-1", EventType: string(domain.EventTypeStateTransition), Payload: []byte("x")},
			{ID: "ev-2", EventType: string(domain.EventTypeCommandSent)},
			{ID: "ev-3", EventType: string(domain.EventTypeStepStarted)},
			{ID: "ev-4", EventType: "unknown"},
		},
	})
	if len(mapped.GetEvents()) != 4 || mapped.GetEvents()[0].GetPayload() == nil || mapped.GetEvents()[3].GetEventType() != operationv1.EventType_EVENT_TYPE_ERROR {
		t.Fatalf("unexpected events: %#v", mapped.GetEvents())
	}

	store.getErr = errors.New("db down")
	if _, err := server.GetOperation(context.Background(), &operationv1.GetOperationRequest{Id: "op-1"}); status.Code(err) != codes.Internal {
		t.Fatalf("expected internal error, got %v", err)
	}
}

func TestTransitionOperation(t *testing.T) {
	store := newStoreFake()
	store.ops["op-1"] = domain.Operation{ID: "op-1", State: domain.StatePending, CreatedAt: time.Now().UTC()}
	server := NewServer(application.NewService(store))

	if _, err := server.TransitionOperation(context.Background(), &operationv1.TransitionOperationRequest{OperationId: "op-1", State: string(domain.StateValidating)}); err != nil {
		t.Fatalf("TransitionOperation: %v", err)
	}
	if store.ops["op-1"].State != domain.StateValidating {
		t.Fatalf("expected validating, got %q", store.ops["op-1"].State)
	}

	if _, err := server.TransitionOperation(context.Background(), &operationv1.TransitionOperationRequest{OperationId: "missing"}); status.Code(err) != codes.NotFound {
		t.Fatalf("expected not found, got %v", err)
	}
	if _, err := server.TransitionOperation(context.Background(), &operationv1.TransitionOperationRequest{OperationId: "op-1", State: string(domain.StateSucceeded)}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("expected failed precondition, got %v", err)
	}

	store.ops["op-2"] = domain.Operation{ID: "op-2", State: domain.StateSucceeded}
	if _, err := server.TransitionOperation(context.Background(), &operationv1.TransitionOperationRequest{OperationId: "op-2", State: string(domain.StateValidating)}); status.Code(err) != codes.Aborted {
		t.Fatalf("expected aborted, got %v", err)
	}

	store.ops["op-3"] = domain.Operation{ID: "op-3", State: domain.StatePending}
	store.transitionErr = errors.New("db down")
	if _, err := server.TransitionOperation(context.Background(), &operationv1.TransitionOperationRequest{OperationId: "op-3", State: string(domain.StateValidating)}); status.Code(err) != codes.Internal {
		t.Fatalf("expected internal error, got %v", err)
	}
}

func TestProtoMappings(t *testing.T) {
	states := map[domain.OperationState]operationv1.OperationState{
		domain.StatePending:           operationv1.OperationState_OPERATION_STATE_PENDING,
		domain.StateSucceeded:         operationv1.OperationState_OPERATION_STATE_SUCCEEDED,
		domain.StateFailed:            operationv1.OperationState_OPERATION_STATE_FAILED,
		domain.StateCancelled:         operationv1.OperationState_OPERATION_STATE_CANCELLED,
		domain.StateTimedOut:          operationv1.OperationState_OPERATION_STATE_TIMED_OUT,
		domain.StateCompensating:      operationv1.OperationState_OPERATION_STATE_RUNNING,
		domain.StateAllocatingNetwork: operationv1.OperationState_OPERATION_STATE_RUNNING,
	}
	for state, want := range states {
		if got := toProtoState(state); got != want {
			t.Fatalf("toProtoState(%s) = %v, want %v", state, got, want)
		}
	}

	eventTypes := map[string]operationv1.EventType{
		string(domain.EventTypeStateTransition): operationv1.EventType_EVENT_TYPE_STATE_TRANSITION,
		string(domain.EventTypeCommandSent):     operationv1.EventType_EVENT_TYPE_COMMAND_SENT,
		string(domain.EventTypeEventReceived):   operationv1.EventType_EVENT_TYPE_EVENT_RECEIVED,
		string(domain.EventTypeStepStarted):     operationv1.EventType_EVENT_TYPE_STEP_STARTED,
		string(domain.EventTypeStepFinished):    operationv1.EventType_EVENT_TYPE_STEP_FINISHED,
		"other":                                 operationv1.EventType_EVENT_TYPE_ERROR,
	}
	for eventType, want := range eventTypes {
		if got := toProtoEventType(eventType); got != want {
			t.Fatalf("toProtoEventType(%s) = %v, want %v", eventType, got, want)
		}
	}
}
