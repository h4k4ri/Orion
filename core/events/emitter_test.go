package events

import (
	"context"
	"testing"
)

// TestEmitterNilSafe proves a nil *Emitter (the default for existing
// constructors that do not wire an outbox) silently ignores events instead of
// panicking, and that a configured emitter enqueues them.
func TestEmitterNilSafe(t *testing.T) {
	ctx := context.Background()

	ev, err := NewEvent(KindResourceCreated)
	if err != nil {
		t.Fatalf("NewEvent: %v", err)
	}

	var nilEmitter *Emitter
	if err := nilEmitter.Enqueue(ctx, ev); err != nil {
		t.Fatalf("nil emitter must be a no-op, got: %v", err)
	}

	// Emitter without an outbox is also a no-op.
	if err := NewEmitter(nil).Enqueue(ctx, ev); err != nil {
		t.Fatalf("emitter without outbox must be a no-op, got: %v", err)
	}

	// Configured emitter forwards to the outbox.
	outbox := NewMemoryOutbox()
	if err := NewEmitter(outbox).Enqueue(ctx, ev); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	pending, err := outbox.ClaimPending(ctx, 10)
	if err != nil || len(pending) != 1 || pending[0].Event.ID != ev.ID {
		t.Fatalf("expected the event in the outbox, got %d entries (%v)", len(pending), err)
	}

	if err := NewEmitter(outbox).Enqueue(ctx, nil); err == nil {
		t.Fatal("enqueueing a nil event must fail")
	}
}
