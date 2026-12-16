package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/horizon/orion/services/orion-operation/internal/domain"
	"github.com/horizon/orion/services/orion-operation/internal/ports"
)

type opStoreFake struct {
	ops           map[string]domain.Operation
	events        map[string][]domain.OperationEvent
	createResult  bool
	createErr     error
	getErr        error
	listErr       error
	eventsErr     error
	appendErr     error
	transitionErr error
	appended      []domain.OperationEvent
	outbox        []ports.OutboxEvent
	transitions   int
	sequence      int64
}

func newOpStore() *opStoreFake {
	return &opStoreFake{
		ops:          map[string]domain.Operation{},
		events:       map[string][]domain.OperationEvent{},
		createResult: true,
	}
}

func (s *opStoreFake) CreateOperation(_ context.Context, op domain.Operation) (bool, error) {
	if s.createErr != nil {
		return false, s.createErr
	}
	if !s.createResult {
		return false, nil
	}
	s.ops[op.ID] = op
	return true, nil
}

func (s *opStoreFake) GetOperation(_ context.Context, id string) (domain.Operation, error) {
	if s.getErr != nil {
		return domain.Operation{}, s.getErr
	}
	op, ok := s.ops[id]
	if !ok {
		return domain.Operation{}, ports.ErrOperationNotFound
	}
	return op, nil
}

func (s *opStoreFake) UpdateOperation(_ context.Context, op domain.Operation) error {
	s.ops[op.ID] = op
	return nil
}

func (s *opStoreFake) ListOperations(_ context.Context, projectID string) ([]domain.Operation, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	items := make([]domain.Operation, 0)
	for _, op := range s.ops {
		if op.ProjectID == projectID {
			items = append(items, op)
		}
	}
	return items, nil
}

func (s *opStoreFake) AppendEvent(_ context.Context, ev domain.OperationEvent) error {
	if s.appendErr != nil {
		return s.appendErr
	}
	s.appended = append(s.appended, ev)
	s.events[ev.OperationID] = append(s.events[ev.OperationID], ev)
	return nil
}

func (s *opStoreFake) GetNextSequence(context.Context, string) (int64, error) {
	s.sequence++
	return s.sequence, nil
}

func (s *opStoreFake) GetEvents(_ context.Context, operationID string) ([]domain.OperationEvent, error) {
	if s.eventsErr != nil {
		return nil, s.eventsErr
	}
	return s.events[operationID], nil
}

func (s *opStoreFake) InsertOutboxEvent(_ context.Context, ev ports.OutboxEvent) error {
	s.outbox = append(s.outbox, ev)
	return nil
}

func (s *opStoreFake) TransitionWithOutbox(_ context.Context, op domain.Operation, ev domain.OperationEvent, outbox ports.OutboxEvent) error {
	if s.transitionErr != nil {
		return s.transitionErr
	}
	s.transitions++
	op.Version++
	s.ops[op.ID] = op
	s.events[op.ID] = append(s.events[op.ID], ev)
	s.outbox = append(s.outbox, outbox)
	return nil
}

func (s *opStoreFake) ListUnpublishedOutbox(context.Context, int) ([]ports.OutboxEventRecord, error) {
	return nil, nil
}

func (s *opStoreFake) MarkOutboxPublished(context.Context, string) error { return nil }

func (s *opStoreFake) MarkOutboxFailed(context.Context, ports.OutboxEventRecord, string) error {
	return nil
}

func (s *opStoreFake) TryAcquireOutboxLeader(context.Context) (ports.LeaderRelease, bool, error) {
	return func() {}, false, nil
}

func seededOperation(store *opStoreFake, state domain.OperationState) domain.Operation {
	op := domain.Operation{
		ID:            "op-1",
		ResourceType:  "instance",
		ResourceID:    "srv-1",
		ProjectID:     "proj-1",
		RequestID:     "req-1",
		OperationType: "create",
		State:         state,
		Version:       1,
		CreatedAt:     time.Now().UTC(),
	}
	store.ops[op.ID] = op
	return op
}

func TestCreateOperationAppendsInitialEvent(t *testing.T) {
	store := newOpStore()
	service := NewService(store)

	op, err := service.CreateOperation(context.Background(), domain.CreateOperationRequest{ID: "op-1", ResourceType: "instance", ResourceID: "srv-1", ProjectID: "proj-1", OperationType: "create"})
	if err != nil {
		t.Fatalf("CreateOperation: %v", err)
	}
	if op.State != domain.StatePending || op.CreatedAt.IsZero() {
		t.Fatalf("unexpected operation: %#v", op)
	}
	if len(store.appended) != 1 || store.appended[0].EventType != string(domain.EventTypeStateTransition) || store.appended[0].ToState != string(domain.StatePending) {
		t.Fatalf("unexpected events: %#v", store.appended)
	}
}

func TestCreateOperationIdempotent(t *testing.T) {
	store := newOpStore()
	store.createResult = false
	seededOperation(store, domain.StatePending)
	service := NewService(store)

	op, err := service.CreateOperation(context.Background(), domain.CreateOperationRequest{ID: "op-1"})
	if err != nil {
		t.Fatalf("CreateOperation: %v", err)
	}
	if op.ID != "op-1" {
		t.Fatalf("expected existing operation, got %#v", op)
	}
}

func TestCreateOperationErrors(t *testing.T) {
	store := newOpStore()
	service := NewService(store)
	store.createErr = errors.New("db down")
	if _, err := service.CreateOperation(context.Background(), domain.CreateOperationRequest{ID: "op-1"}); err == nil {
		t.Fatal("expected create error")
	}

	store.createErr = nil
	store.appendErr = errors.New("db down")
	if _, err := service.CreateOperation(context.Background(), domain.CreateOperationRequest{ID: "op-2"}); err == nil {
		t.Fatal("expected append error")
	}
}

func TestTransitionToTracksLifecycle(t *testing.T) {
	store := newOpStore()
	seededOperation(store, domain.StatePending)
	service := NewService(store)

	if err := service.TransitionTo(context.Background(), "op-1", domain.StateValidating, domain.StepValidateIdentity, []byte(`{"a":1}`)); err != nil {
		t.Fatalf("TransitionTo: %v", err)
	}
	op := store.ops["op-1"]
	if op.State != domain.StateValidating || op.StartedAt == nil || op.FinishedAt != nil {
		t.Fatalf("unexpected operation: %#v", op)
	}
	if store.transitions != 1 || len(store.outbox) != 1 || store.outbox[0].Subject != "operation.state_changed" {
		t.Fatalf("unexpected transition bookkeeping: %#v", store.outbox)
	}

	steps := []domain.OperationState{
		domain.StateScheduling,
		domain.StateAllocatingNetwork,
		domain.StatePreparingStorage,
		domain.StateSpawning,
		domain.StateVerifying,
		domain.StateSucceeded,
	}
	for _, next := range steps {
		if err := service.TransitionTo(context.Background(), "op-1", next, "", nil); err != nil {
			t.Fatalf("TransitionTo(%s): %v", next, err)
		}
	}
	op = store.ops["op-1"]
	if op.FinishedAt == nil || op.State != domain.StateSucceeded {
		t.Fatalf("expected finished terminal operation, got %#v", op)
	}
}

func TestTransitionToErrors(t *testing.T) {
	store := newOpStore()
	service := NewService(store)

	if err := service.TransitionTo(context.Background(), "missing", domain.StateValidating, "", nil); !errors.Is(err, ErrOperationNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}

	seededOperation(store, domain.StateSucceeded)
	if err := service.TransitionTo(context.Background(), "op-1", domain.StateValidating, "", nil); !errors.Is(err, ErrAlreadyTerminal) {
		t.Fatalf("expected already terminal, got %v", err)
	}

	seededOperation(store, domain.StatePending)
	if err := service.TransitionTo(context.Background(), "op-1", domain.StatePreparingStorage, "", nil); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("expected invalid transition, got %v", err)
	}

	store.getErr = errors.New("db down")
	if err := service.TransitionTo(context.Background(), "op-1", domain.StateValidating, "", nil); err == nil {
		t.Fatal("expected get error")
	}
	store.getErr = nil

	store.transitionErr = errors.New("db down")
	if err := service.TransitionTo(context.Background(), "op-1", domain.StateValidating, "", nil); err == nil {
		t.Fatal("expected transition error")
	}
}

func TestFailRecordsError(t *testing.T) {
	store := newOpStore()
	seededOperation(store, domain.StateSpawning)
	service := NewService(store)

	if err := service.Fail(context.Background(), "op-1", "SPAWN_FAILED", "boom"); err != nil {
		t.Fatalf("Fail: %v", err)
	}
	op := store.ops["op-1"]
	if op.State != domain.StateFailed || op.ErrorCode != "SPAWN_FAILED" || op.ErrorMessage != "boom" || op.FinishedAt == nil {
		t.Fatalf("unexpected operation: %#v", op)
	}
	if len(store.events["op-1"]) != 1 || len(store.events["op-1"][0].Payload) == 0 {
		t.Fatalf("expected failure event payload, got %#v", store.events["op-1"])
	}
}

func TestFailErrors(t *testing.T) {
	store := newOpStore()
	service := NewService(store)
	if err := service.Fail(context.Background(), "missing", "x", "y"); !errors.Is(err, ErrOperationNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}

	seededOperation(store, domain.StateFailed)
	if err := service.Fail(context.Background(), "op-1", "x", "y"); !errors.Is(err, ErrAlreadyTerminal) {
		t.Fatalf("expected already terminal, got %v", err)
	}

	seededOperation(store, domain.StateSpawning)
	store.transitionErr = errors.New("db down")
	if err := service.Fail(context.Background(), "op-1", "x", "y"); err == nil {
		t.Fatal("expected transition error")
	}
	store.transitionErr = nil
	store.getErr = errors.New("db down")
	if err := service.Fail(context.Background(), "op-1", "x", "y"); err == nil {
		t.Fatal("expected get error")
	}
}

func TestSucceedMarksOperationTerminal(t *testing.T) {
	store := newOpStore()
	seededOperation(store, domain.StateVerifying)
	service := NewService(store)

	if err := service.Succeed(context.Background(), "op-1"); err != nil {
		t.Fatalf("Succeed: %v", err)
	}
	op := store.ops["op-1"]
	if op.State != domain.StateSucceeded || op.FinishedAt == nil {
		t.Fatalf("unexpected operation: %#v", op)
	}
}

func TestSucceedErrors(t *testing.T) {
	store := newOpStore()
	service := NewService(store)
	if err := service.Succeed(context.Background(), "missing"); !errors.Is(err, ErrOperationNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}

	seededOperation(store, domain.StateCompensated)
	if err := service.Succeed(context.Background(), "op-1"); !errors.Is(err, ErrAlreadyTerminal) {
		t.Fatalf("expected already terminal, got %v", err)
	}

	seededOperation(store, domain.StateVerifying)
	store.transitionErr = errors.New("db down")
	if err := service.Succeed(context.Background(), "op-1"); err == nil {
		t.Fatal("expected transition error")
	}
	store.transitionErr = nil
	store.getErr = errors.New("db down")
	if err := service.Succeed(context.Background(), "op-1"); err == nil {
		t.Fatal("expected get error")
	}
}

func TestStartCompensation(t *testing.T) {
	store := newOpStore()
	seededOperation(store, domain.StateAllocatingNetwork)
	service := NewService(store)

	if err := service.StartCompensation(context.Background(), "op-1"); err != nil {
		t.Fatalf("StartCompensation: %v", err)
	}
	op := store.ops["op-1"]
	if op.State != domain.StateCompensating || op.CurrentStep != domain.StepCompensateNetwork {
		t.Fatalf("unexpected operation: %#v", op)
	}
}

func TestStartCompensationErrors(t *testing.T) {
	store := newOpStore()
	service := NewService(store)
	if err := service.StartCompensation(context.Background(), "missing"); !errors.Is(err, ErrOperationNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}

	seededOperation(store, domain.StateSucceeded)
	if err := service.StartCompensation(context.Background(), "op-1"); !errors.Is(err, ErrAlreadyTerminal) {
		t.Fatalf("expected already terminal, got %v", err)
	}

	seededOperation(store, domain.StateSpawning)
	store.transitionErr = errors.New("db down")
	if err := service.StartCompensation(context.Background(), "op-1"); err == nil {
		t.Fatal("expected transition error")
	}
	store.transitionErr = nil
	store.getErr = errors.New("db down")
	if err := service.StartCompensation(context.Background(), "op-1"); err == nil {
		t.Fatal("expected get error")
	}
}

func TestGetOperationIncludesEvents(t *testing.T) {
	store := newOpStore()
	seededOperation(store, domain.StatePending)
	store.events["op-1"] = []domain.OperationEvent{{ID: "ev-1", OperationID: "op-1"}}
	service := NewService(store)

	op, err := service.GetOperation(context.Background(), "op-1")
	if err != nil {
		t.Fatalf("GetOperation: %v", err)
	}
	if len(op.Events) != 1 || op.Events[0].ID != "ev-1" {
		t.Fatalf("expected events, got %#v", op.Events)
	}
}

func TestGetOperationErrors(t *testing.T) {
	store := newOpStore()
	service := NewService(store)
	if _, err := service.GetOperation(context.Background(), "missing"); !errors.Is(err, ErrOperationNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}

	store.getErr = errors.New("db down")
	if _, err := service.GetOperation(context.Background(), "op-1"); err == nil {
		t.Fatal("expected get error")
	}

	store.getErr = nil
	seededOperation(store, domain.StatePending)
	store.eventsErr = errors.New("db down")
	if _, err := service.GetOperation(context.Background(), "op-1"); err == nil {
		t.Fatal("expected events error")
	}
}

func TestListOperations(t *testing.T) {
	store := newOpStore()
	seededOperation(store, domain.StatePending)
	service := NewService(store)

	items, err := service.ListOperations(context.Background(), "proj-1")
	if err != nil || len(items) != 1 {
		t.Fatalf("ListOperations: %v %#v", err, items)
	}
	store.listErr = errors.New("db down")
	if _, err := service.ListOperations(context.Background(), "proj-1"); err == nil {
		t.Fatal("expected list error")
	}
}

func TestOperationStateMachine(t *testing.T) {
	terminal := []domain.OperationState{domain.StateSucceeded, domain.StateFailed, domain.StateCancelled, domain.StateTimedOut, domain.StateCompensated}
	for _, state := range terminal {
		if !state.IsTerminal() {
			t.Fatalf("%s should be terminal", state)
		}
	}
	active := []domain.OperationState{domain.StatePending, domain.StateValidating, domain.StateScheduling, domain.StateAllocatingNetwork, domain.StatePreparingStorage, domain.StateSpawning, domain.StateVerifying, domain.StateCompensating}
	for _, state := range active {
		if state.IsTerminal() {
			t.Fatalf("%s should not be terminal", state)
		}
	}

	if !domain.StatePending.CanTransitionTo(domain.StateValidating) {
		t.Fatal("expected pending -> validating")
	}
	if domain.StatePending.CanTransitionTo(domain.StateSucceeded) {
		t.Fatal("pending must not jump to succeeded")
	}
	if domain.StateSucceeded.CanTransitionTo(domain.StatePending) {
		t.Fatal("terminal state must not transition")
	}
	if !domain.StateVerifying.CanTransitionTo(domain.StateCompensating) {
		t.Fatal("expected verifying -> compensating")
	}
	if !domain.StateCompensating.CanTransitionTo(domain.StateCompensated) {
		t.Fatal("expected compensating -> compensated")
	}
}
