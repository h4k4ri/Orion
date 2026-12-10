package events

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// TestEndToEndEmitterToConsumer walks the whole pipeline in memory:
//
//	Emitter -> Outbox -> Dispatcher.RunOnce -> Store -> Consumer
//
// and asserts the at-least-once semantics end to end: one publication on the
// derived subject, one durable record despite retries, and one handler call
// despite redelivery.
func TestEndToEndEmitterToConsumer(t *testing.T) {
	ctx := context.Background()

	outbox := NewMemoryOutbox()
	store := NewMemoryStore()
	emitter := NewEmitter(outbox)
	publisher := &recordingPublisher{}
	dispatcher := NewDispatcher(outbox, store, publisher, time.Millisecond, 3)

	var delivered []*Event
	consumer := NewConsumer(store, func(ctx context.Context, ev *Event) error {
		delivered = append(delivered, ev)
		return nil
	})

	// 1. Synchronous state-change path enqueues the envelope.
	ev, err := NewWithData(KindResourceCreated, SourceCore, "tenant-1", "project-1", "orion-1", "idem-key-1",
		map[string]any{"kind": "orion.io/storage.volume", "providerId": "prov-1", "state": "PENDING"})
	if err != nil {
		t.Fatalf("NewWithData: %v", err)
	}
	if err := emitter.Enqueue(ctx, ev); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	// 2. A single dispatch tick appends to the store, publishes and marks.
	if err := dispatcher.RunOnce(ctx); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if got := publisher.published(); got != 1 {
		t.Fatalf("expected 1 publication, got %d", got)
	}
	if publisher.subjects[0] != "orion.event.resource.created.v1" {
		t.Fatalf("unexpected subject %q", publisher.subjects[0])
	}

	// 3. The event is durable (replay source for the consumer).
	stored, err := store.Get(ctx, ev.ID)
	if err != nil {
		t.Fatalf("event must be in the store: %v", err)
	}
	if stored.CorrelationID != "idem-key-1" || stored.TenantID != "tenant-1" {
		t.Fatalf("stored envelope lost context: %+v", stored)
	}
	var roundTrip Event
	if err := json.Unmarshal(publisher.payloads[0], &roundTrip); err != nil {
		t.Fatalf("published payload is not an envelope: %v", err)
	}
	if roundTrip.ID != ev.ID {
		t.Fatalf("published payload id = %q, want %q", roundTrip.ID, ev.ID)
	}

	// 4. Consumer sees it once, even with a duplicated delivery.
	if err := consumer.Deliver(ctx, stored); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if err := consumer.Deliver(ctx, stored); err != nil {
		t.Fatalf("duplicate deliver: %v", err)
	}
	if len(delivered) != 1 {
		t.Fatalf("expected 1 handler call, got %d", len(delivered))
	}

	// 5. Re-running the dispatcher neither republishes nor duplicates the store.
	if err := dispatcher.RunOnce(ctx); err != nil {
		t.Fatalf("second RunOnce: %v", err)
	}
	if got := publisher.published(); got != 1 {
		t.Fatalf("expected still 1 publication, got %d", got)
	}
	if got := store.Count(); got != 1 {
		t.Fatalf("expected 1 durable event, got %d", got)
	}
}

// TestDispatcherStartStopDrainsOutbox proves the background loop publishes
// pending entries and stops cleanly.
func TestDispatcherStartStopDrainsOutbox(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	outbox := NewMemoryOutbox()
	store := NewMemoryStore()
	publisher := &recordingPublisher{}
	dispatcher := NewDispatcher(outbox, store, publisher, 5*time.Millisecond, 3)

	ev, _ := NewEvent(KindResourceDeleted)
	if err := outbox.Enqueue(ctx, ev); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	dispatcher.Start(ctx)
	deadline := time.Now().Add(2 * time.Second)
	for publisher.published() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	dispatcher.Stop()

	if got := publisher.published(); got != 1 {
		t.Fatalf("background loop must publish once, got %d", got)
	}
	// Stop is idempotent and Start after Stop works.
	dispatcher.Stop()
	dispatcher.Start(ctx)
	dispatcher.Stop()

	status, _ := outbox.Status(ev.ID)
	if !status.Published {
		t.Fatalf("expected published status, got %+v", status)
	}
}
