package events

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"
)

// recordingPublisher is an in-memory Publisher that records every attempt.
type recordingPublisher struct {
	mu       sync.Mutex
	err      error // when set, Publish fails
	attempts int
	subjects []string
	payloads [][]byte
}

func (p *recordingPublisher) Publish(ctx context.Context, subject string, payload []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.attempts++
	if p.err != nil {
		return p.err
	}
	p.subjects = append(p.subjects, subject)
	p.payloads = append(p.payloads, append([]byte(nil), payload...))
	return nil
}

func (p *recordingPublisher) published() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.subjects)
}

func (p *recordingPublisher) failedAttempts() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.attempts - len(p.subjects)
}

// TestDispatcherRunOnceSuccess claims, appends to the store, publishes on the
// derived subject and marks the entry published — all in one synchronous tick.
func TestDispatcherRunOnceSuccess(t *testing.T) {
	ctx := context.Background()
	outbox := NewMemoryOutbox()
	store := NewMemoryStore()
	publisher := &recordingPublisher{}
	dispatcher := NewDispatcher(outbox, store, publisher, time.Millisecond, 3)

	ev, err := NewWithData(KindResourceCreated, SourceCore, "tenant-1", "project-1", "orion-1", "key-1",
		map[string]any{"kind": "orion.io/storage.volume", "state": "PENDING"})
	if err != nil {
		t.Fatalf("NewWithData: %v", err)
	}
	if err := outbox.Enqueue(ctx, ev); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	if err := dispatcher.RunOnce(ctx); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}

	if got := publisher.published(); got != 1 {
		t.Fatalf("expected 1 publication, got %d", got)
	}
	wantSubject := "orion.event.resource.created.v1"
	if publisher.subjects[0] != wantSubject {
		t.Fatalf("subject = %q, want %q", publisher.subjects[0], wantSubject)
	}
	var received Event
	if err := json.Unmarshal(publisher.payloads[0], &received); err != nil {
		t.Fatalf("payload is not a JSON envelope: %v", err)
	}
	if received.ID != ev.ID || received.Type != ev.Type {
		t.Fatalf("payload does not round-trip the envelope: %+v", received)
	}

	stored, err := store.Get(ctx, ev.ID)
	if err != nil {
		t.Fatalf("event must be durable in the store: %v", err)
	}
	if stored.ProjectID != "project-1" {
		t.Fatalf("stored event lost context: %+v", stored)
	}

	status, ok := outbox.Status(ev.ID)
	if !ok || !status.Published || status.Attempts != 0 {
		t.Fatalf("expected published entry with 0 attempts, got %+v", status)
	}
	if pending, _ := outbox.ClaimPending(ctx, 10); len(pending) != 0 {
		t.Fatalf("published entry still pending: %d", len(pending))
	}
}

// TestDispatcherRunOnceFailure proves a failed publish records the error with
// an incremented attempt count and that, once attempts reach maxAttempts, the
// entry is exhausted and never claimed (or published) again.
func TestDispatcherRunOnceFailure(t *testing.T) {
	ctx := context.Background()
	outbox := NewMemoryOutbox()
	store := NewMemoryStore()
	publisher := &recordingPublisher{err: context.DeadlineExceeded}
	const maxAttempts = 2
	dispatcher := NewDispatcher(outbox, store, publisher, time.Millisecond, maxAttempts)

	ev, err := NewEvent(KindOperationCompleted)
	if err != nil {
		t.Fatalf("NewEvent: %v", err)
	}
	if err := outbox.Enqueue(ctx, ev); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	// First failure: recorded, still pending.
	if err := dispatcher.RunOnce(ctx); err == nil {
		t.Fatal("RunOnce must surface the publish failure")
	}
	status, ok := outbox.Status(ev.ID)
	if !ok || status.Attempts != 1 || status.LastError == "" || status.Published || status.Exhausted {
		t.Fatalf("after 1st failure expected attempts=1 with error, got %+v", status)
	}
	if pending, _ := outbox.ClaimPending(ctx, 10); len(pending) != 1 || pending[0].Attempts != 1 {
		t.Fatalf("entry must remain claimable with attempts=1, got %d", len(pending))
	}

	// Second failure reaches maxAttempts: the entry is retired.
	if err := dispatcher.RunOnce(ctx); err == nil {
		t.Fatal("RunOnce must surface the publish failure")
	}
	status, _ = outbox.Status(ev.ID)
	if status.Attempts != maxAttempts || !status.Exhausted {
		t.Fatalf("after 2nd failure expected attempts=%d exhausted, got %+v", maxAttempts, status)
	}

	// No infinite loop: further ticks neither claim nor publish the entry.
	if err := dispatcher.RunOnce(ctx); err != nil {
		t.Fatalf("exhausted entry must not fail later ticks: %v", err)
	}
	if got := publisher.attempts; got != maxAttempts {
		t.Fatalf("expected exactly %d publish attempts, got %d", maxAttempts, got)
	}
	if pending, _ := outbox.ClaimPending(ctx, 10); len(pending) != 0 {
		t.Fatalf("exhausted entry must not be claimed again, got %d", len(pending))
	}
}
