package nats

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/horizon/orion/libs/go/kit/events"
	"github.com/horizon/orion/libs/go/kit/natsx"
	"github.com/horizon/orion/libs/go/kit/task"
	"github.com/horizon/orion/services/orion-operation/internal/application"
	"github.com/horizon/orion/services/orion-operation/internal/domain"
	"github.com/horizon/orion/services/orion-operation/internal/ports"
	"github.com/nats-io/nats.go"
)

type storeFake struct {
	ops           map[string]domain.Operation
	getErr        error
	transitionErr error
	events        []domain.OperationEvent
}

func newStoreFake() *storeFake { return &storeFake{ops: map[string]domain.Operation{}} }

func (s *storeFake) CreateOperation(_ context.Context, op domain.Operation) (bool, error) {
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
	s.events = append(s.events, ev)
	return nil
}
func (s *storeFake) GetNextSequence(context.Context, string) (int64, error) { return 1, nil }
func (s *storeFake) GetEvents(context.Context, string) ([]domain.OperationEvent, error) {
	return s.events, nil
}
func (s *storeFake) InsertOutboxEvent(context.Context, ports.OutboxEvent) error { return nil }
func (s *storeFake) TransitionWithOutbox(_ context.Context, op domain.Operation, ev domain.OperationEvent, _ ports.OutboxEvent) error {
	if s.transitionErr != nil {
		return s.transitionErr
	}
	op.Version++
	s.ops[op.ID] = op
	s.events = append(s.events, ev)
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

func newHandler(store *storeFake) *EventHandler {
	return NewEventHandler(application.NewService(store), &natsx.Client{})
}

func taskMessage(t *testing.T, event events.TaskEvent) *nats.Msg {
	t.Helper()
	data, err := json.Marshal(event)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return &nats.Msg{Data: data, Header: nats.Header{}}
}

func TestHandleEventIgnoresUnknownPayloads(t *testing.T) {
	handler := newHandler(newStoreFake())
	if err := handler.HandleEvent(&nats.Msg{Data: []byte("not-json"), Header: nats.Header{}}); err != nil {
		t.Fatalf("HandleEvent: %v", err)
	}
	if err := handler.HandleEvent(&nats.Msg{Data: []byte(`{"event_type":"task.succeeded"}`), Header: nats.Header{}}); err != nil {
		t.Fatalf("HandleEvent empty task: %v", err)
	}
}

func TestHandleEventSkipsTaskWithoutOperation(t *testing.T) {
	handler := newHandler(newStoreFake())
	message := taskMessage(t, events.TaskEvent{EventType: events.TaskSucceeded, Task: task.Task{ID: "task-1", Kind: "instance.create"}})
	if err := handler.HandleEvent(message); err != nil {
		t.Fatalf("HandleEvent: %v", err)
	}
}

func TestHandleEventFailsOperation(t *testing.T) {
	store := newStoreFake()
	store.ops["op-1"] = domain.Operation{ID: "op-1", State: domain.StateSpawning, CreatedAt: time.Now().UTC()}
	handler := newHandler(store)

	message := taskMessage(t, events.TaskEvent{
		EventType:   events.TaskFailed,
		OperationID: "op-1",
		Task:        task.Task{ID: "task-1", Kind: "instance.create", ErrorCode: "E", ErrorMessage: "boom"},
	})
	if err := handler.HandleEvent(message); err != nil {
		t.Fatalf("HandleEvent: %v", err)
	}
	if store.ops["op-1"].State != domain.StateFailed {
		t.Fatalf("expected failed operation, got %#v", store.ops["op-1"])
	}
}

func TestHandleEventFallsBackToTaskRequestID(t *testing.T) {
	store := newStoreFake()
	store.ops["req-1"] = domain.Operation{ID: "req-1", State: domain.StateSpawning, CreatedAt: time.Now().UTC()}
	handler := newHandler(store)

	message := taskMessage(t, events.TaskEvent{
		EventType: events.TaskFailed,
		Task:      task.Task{ID: "task-1", Kind: "instance.create", RequestID: "req-1"},
	})
	if err := handler.HandleEvent(message); err != nil {
		t.Fatalf("HandleEvent: %v", err)
	}
	if store.ops["req-1"].State != domain.StateFailed {
		t.Fatalf("expected failed operation, got %#v", store.ops["req-1"])
	}
}

func TestHandleEventSucceedsSpawnedInstance(t *testing.T) {
	store := newStoreFake()
	store.ops["op-1"] = domain.Operation{ID: "op-1", State: domain.StateSpawning, CreatedAt: time.Now().UTC()}
	handler := newHandler(store)

	message := taskMessage(t, events.TaskEvent{
		EventType:     events.TaskSucceeded,
		OperationID:   "op-1",
		ObservedState: "running",
		Task:          task.Task{ID: "task-1", Kind: "instance.create"},
	})
	if err := handler.HandleEvent(message); err != nil {
		t.Fatalf("HandleEvent: %v", err)
	}
	op := store.ops["op-1"]
	if op.State != domain.StateSucceeded {
		t.Fatalf("expected succeeded operation, got %#v", op)
	}
	if len(store.events) != 2 {
		t.Fatalf("expected verifying and succeeded events, got %#v", store.events)
	}
}

func TestHandleEventBuildSucceededAndAlreadyTerminal(t *testing.T) {
	store := newStoreFake()
	store.ops["op-1"] = domain.Operation{ID: "op-1", State: domain.StateVerifying, CreatedAt: time.Now().UTC()}
	handler := newHandler(store)

	message := taskMessage(t, events.TaskEvent{
		EventType:     events.TaskSucceeded,
		OperationID:   "op-1",
		ObservedState: "active",
		Task:          task.Task{ID: "task-1", Kind: "image.build"},
	})
	if err := handler.HandleEvent(message); err != nil {
		t.Fatalf("HandleEvent: %v", err)
	}
	if store.ops["op-1"].State != domain.StateSucceeded {
		t.Fatalf("expected succeeded operation, got %#v", store.ops["op-1"])
	}
}

func TestHandleEventIgnoresMissingOperation(t *testing.T) {
	store := newStoreFake()
	handler := newHandler(store)

	message := taskMessage(t, events.TaskEvent{
		EventType:   events.TaskSucceeded,
		OperationID: "missing",
		Task:        task.Task{ID: "task-1", Kind: "instance.create"},
	})
	if err := handler.HandleEvent(message); err != nil {
		t.Fatalf("HandleEvent: %v", err)
	}
}

func TestHandleEventReturnsTransitionError(t *testing.T) {
	store := newStoreFake()
	store.ops["op-1"] = domain.Operation{ID: "op-1", State: domain.StateSpawning, CreatedAt: time.Now().UTC()}
	store.transitionErr = errors.New("db down")
	handler := newHandler(store)

	message := taskMessage(t, events.TaskEvent{
		EventType:   events.TaskSucceeded,
		OperationID: "op-1",
		Task:        task.Task{ID: "task-1", Kind: "instance.create"},
	})
	if err := handler.HandleEvent(message); err == nil {
		t.Fatal("expected transition error")
	}
}

func TestHandleEventResourceEvent(t *testing.T) {
	handler := newHandler(newStoreFake())
	data, err := json.Marshal(events.ResourceEvent{EventType: "volume.created", ResourceType: "volume", ResourceID: "vol-1"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := handler.HandleEvent(&nats.Msg{Data: data, Header: nats.Header{}}); err != nil {
		t.Fatalf("HandleEvent: %v", err)
	}
}

func TestHandleTaskEventGetOperationFailureIsIgnored(t *testing.T) {
	store := newStoreFake()
	store.getErr = errors.New("db down")
	handler := newHandler(store)

	message := taskMessage(t, events.TaskEvent{
		EventType:   events.TaskSucceeded,
		OperationID: "op-1",
		Task:        task.Task{ID: "task-1", Kind: "instance.create"},
	})
	if err := handler.HandleEvent(message); err != nil {
		t.Fatalf("HandleEvent: %v", err)
	}
}
