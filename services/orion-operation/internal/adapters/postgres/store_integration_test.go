package postgres

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/horizon/orion/services/orion-operation/internal/domain"
	"github.com/horizon/orion/services/orion-operation/internal/ports"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The adapter is verified against a real PostgreSQL instance. Set
// ORION_TEST_DB_DSN to run it; the default test run skips when no database is
// available so unit tests stay hermetic.
func openTestStore(t *testing.T) (*Store, *pgxpool.Pool) {
	t.Helper()
	dsn := os.Getenv("ORION_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("ORION_TEST_DB_DSN not set; skipping PostgreSQL adapter integration test")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	store, err := New(ctx, pool)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return store, pool
}

func newOperation() domain.Operation {
	return domain.Operation{
		ID:            uuid.NewString(),
		ResourceType:  "instance",
		ResourceID:    "srv-" + uuid.NewString()[:8],
		ProjectID:     "proj-" + uuid.NewString()[:8],
		RequestID:     "req-" + uuid.NewString()[:8],
		OperationType: "create",
		State:         domain.StatePending,
		CreatedAt:     time.Now().UTC().Truncate(time.Microsecond),
	}
}

func TestStoreOperationLifecycle(t *testing.T) {
	store, _ := openTestStore(t)
	ctx := context.Background()
	op := newOperation()

	created, err := store.CreateOperation(ctx, op)
	if err != nil || !created {
		t.Fatalf("CreateOperation: %v %v", created, err)
	}
	created, err = store.CreateOperation(ctx, op)
	if err != nil || created {
		t.Fatalf("expected idempotent create, got %v %v", created, err)
	}

	got, err := store.GetOperation(ctx, op.ID)
	if err != nil {
		t.Fatalf("GetOperation: %v", err)
	}
	if got.ResourceType != "instance" || got.State != domain.StatePending || got.Version != 1 || got.StartedAt != nil || got.FinishedAt != nil {
		t.Fatalf("unexpected operation: %#v", got)
	}

	started := time.Now().UTC().Truncate(time.Microsecond)
	finished := started.Add(time.Minute)
	got.State = domain.StateSucceeded
	got.CurrentStep = domain.StepVerifyInstance
	got.Attempt = 2
	got.StartedAt = &started
	got.FinishedAt = &finished
	got.ErrorCode = ""
	got.ErrorMessage = ""
	if err := store.UpdateOperation(ctx, got); err != nil {
		t.Fatalf("UpdateOperation: %v", err)
	}
	updated, err := store.GetOperation(ctx, op.ID)
	if err != nil || updated.State != domain.StateSucceeded || updated.Attempt != 2 || updated.StartedAt == nil || updated.FinishedAt == nil {
		t.Fatalf("expected updated operation, got %#v (%v)", updated, err)
	}

	if err := store.UpdateOperation(ctx, got); !errors.Is(err, ports.ErrOptimisticLockConflict) {
		t.Fatalf("expected optimistic conflict, got %v", err)
	}

	ops, err := store.ListOperations(ctx, op.ProjectID)
	if err != nil || len(ops) != 1 || ops[0].ID != op.ID {
		t.Fatalf("ListOperations: %v %#v", err, ops)
	}

	if _, err := store.GetOperation(ctx, uuid.NewString()); !errors.Is(err, ports.ErrOperationNotFound) {
		t.Fatalf("expected operation not found, got %v", err)
	}
}

func TestStoreEventSequence(t *testing.T) {
	store, _ := openTestStore(t)
	ctx := context.Background()
	op := newOperation()
	if _, err := store.CreateOperation(ctx, op); err != nil {
		t.Fatalf("CreateOperation: %v", err)
	}

	first := domain.OperationEvent{ID: uuid.NewString(), OperationID: op.ID, EventType: string(domain.EventTypeStateTransition), ToState: string(domain.StatePending), CreatedAt: time.Now().UTC()}
	second := domain.OperationEvent{ID: uuid.NewString(), OperationID: op.ID, EventType: string(domain.EventTypeCommandSent), Step: string(domain.StepSendSpawnCommand), CreatedAt: time.Now().UTC()}
	if err := store.AppendEvent(ctx, first); err != nil {
		t.Fatalf("AppendEvent first: %v", err)
	}
	if err := store.AppendEvent(ctx, second); err != nil {
		t.Fatalf("AppendEvent second: %v", err)
	}

	sequence, err := store.GetNextSequence(ctx, op.ID)
	if err != nil || sequence != 3 {
		t.Fatalf("GetNextSequence: %v %d", err, sequence)
	}
	events, err := store.GetEvents(ctx, op.ID)
	if err != nil {
		t.Fatalf("GetEvents: %v", err)
	}
	if len(events) != 2 || events[0].Sequence != 1 || events[1].Sequence != 2 || events[1].Step != string(domain.StepSendSpawnCommand) {
		t.Fatalf("unexpected events: %#v", events)
	}
	if events[0].FromState != "" || events[0].ToState != string(domain.StatePending) {
		t.Fatalf("unexpected optional columns: %#v", events[0])
	}
}

func TestStoreTransitionWithOutbox(t *testing.T) {
	store, _ := openTestStore(t)
	ctx := context.Background()
	op := newOperation()
	if _, err := store.CreateOperation(ctx, op); err != nil {
		t.Fatalf("CreateOperation: %v", err)
	}
	current, err := store.GetOperation(ctx, op.ID)
	if err != nil {
		t.Fatalf("GetOperation: %v", err)
	}

	current.State = domain.StateValidating
	event := domain.OperationEvent{ID: uuid.NewString(), OperationID: op.ID, EventType: string(domain.EventTypeStateTransition), FromState: string(domain.StatePending), ToState: string(domain.StateValidating), CreatedAt: time.Now().UTC()}
	outbox := ports.OutboxEvent{ID: uuid.NewString(), AggregateType: "operation", AggregateID: op.ID, Subject: "operation.state_changed", Payload: []byte(`{"ok":true}`), TraceID: "trace-1"}
	if err := store.TransitionWithOutbox(ctx, current, event, outbox); err != nil {
		t.Fatalf("TransitionWithOutbox: %v", err)
	}

	updated, err := store.GetOperation(ctx, op.ID)
	if err != nil || updated.State != domain.StateValidating || updated.Version != 2 {
		t.Fatalf("expected transitioned operation, got %#v (%v)", updated, err)
	}
	events, err := store.GetEvents(ctx, op.ID)
	if err != nil || len(events) != 1 || events[0].Sequence != 1 {
		t.Fatalf("expected transition event, got %#v (%v)", events, err)
	}
	pending, err := store.ListUnpublishedOutbox(ctx, 10)
	if err != nil {
		t.Fatalf("ListUnpublishedOutbox: %v", err)
	}
	found := false
	for _, item := range pending {
		if item.ID == outbox.ID {
			found = true
			if item.Attempts != 0 || item.TraceID != "trace-1" {
				t.Fatalf("unexpected outbox record: %#v", item)
			}
		}
	}
	if !found {
		t.Fatal("expected outbox event recorded")
	}

	stale := current
	stale.State = domain.StateScheduling
	staleEvent := event
	staleEvent.ID = uuid.NewString()
	if err := store.TransitionWithOutbox(ctx, stale, staleEvent, outbox); !errors.Is(err, ports.ErrOptimisticLockConflict) {
		t.Fatalf("expected optimistic conflict, got %v", err)
	}
}

func TestStoreOutboxLifecycle(t *testing.T) {
	store, _ := openTestStore(t)
	ctx := context.Background()
	event := ports.OutboxEvent{ID: uuid.NewString(), AggregateType: "operation", AggregateID: "agg-1", Subject: "operation.succeeded", Payload: []byte(`{"ok":true}`)}
	if err := store.InsertOutboxEvent(ctx, event); err != nil {
		t.Fatalf("InsertOutboxEvent: %v", err)
	}

	pending, err := store.ListUnpublishedOutbox(ctx, 0)
	if err != nil {
		t.Fatalf("ListUnpublishedOutbox: %v", err)
	}
	found := false
	for _, item := range pending {
		if item.ID == event.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("expected unpublished event")
	}

	if err := store.MarkOutboxFailed(ctx, ports.OutboxEventRecord{OutboxEvent: event, Attempts: 0}, "temporary"); err != nil {
		t.Fatalf("MarkOutboxFailed retry: %v", err)
	}
	if err := store.MarkOutboxFailed(ctx, ports.OutboxEventRecord{OutboxEvent: event, Attempts: 9}, "permanent"); err != nil {
		t.Fatalf("MarkOutboxFailed dead letter: %v", err)
	}
	pending, err = store.ListUnpublishedOutbox(ctx, 10)
	if err != nil {
		t.Fatalf("ListUnpublishedOutbox: %v", err)
	}
	for _, item := range pending {
		if item.ID == event.ID {
			t.Fatal("expected event published after dead letter")
		}
	}
	if err := store.MarkOutboxPublished(ctx, event.ID); err != nil {
		t.Fatalf("MarkOutboxPublished: %v", err)
	}
}

func TestStoreOutboxLeaderElection(t *testing.T) {
	store, _ := openTestStore(t)
	ctx := context.Background()

	release, leader, err := store.TryAcquireOutboxLeader(ctx)
	if err != nil {
		t.Fatalf("TryAcquireOutboxLeader: %v", err)
	}
	if !leader || release == nil {
		t.Fatalf("expected leader lock, got leader=%v release=%v", leader, release)
	}

	_, second, err := store.TryAcquireOutboxLeader(ctx)
	if err != nil {
		t.Fatalf("TryAcquireOutboxLeader second: %v", err)
	}
	if second {
		t.Fatal("expected second leader acquisition to fail")
	}

	release()
	releaseAgain, leaderAgain, err := store.TryAcquireOutboxLeader(ctx)
	if err != nil {
		t.Fatalf("TryAcquireOutboxLeader after release: %v", err)
	}
	if !leaderAgain {
		t.Fatal("expected reacquisition after release")
	}
	releaseAgain()
}
