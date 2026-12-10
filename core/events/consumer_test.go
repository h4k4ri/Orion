package events

import (
	"context"
	"errors"
	"testing"
)

// TestConsumerDeduplicatesByID proves at-least-once delivery with consumer-side
// dedup: two deliveries of the same id reach the handler exactly once.
func TestConsumerDeduplicatesByID(t *testing.T) {
	ctx := context.Background()

	var handled []*Event
	consumer := NewConsumer(nil, func(ctx context.Context, ev *Event) error {
		handled = append(handled, ev)
		return nil
	})

	ev, err := NewEvent(KindResourceUpdated)
	if err != nil {
		t.Fatalf("NewEvent: %v", err)
	}

	if err := consumer.Deliver(ctx, ev); err != nil {
		t.Fatalf("first delivery: %v", err)
	}
	// At-least-once transport: the same event may arrive again.
	if err := consumer.Deliver(ctx, ev.Clone()); err != nil {
		t.Fatalf("duplicate delivery must be a no-op, got: %v", err)
	}
	if len(handled) != 1 {
		t.Fatalf("handler must be called once, got %d calls", len(handled))
	}
	if !consumer.Delivered(ev.ID) {
		t.Fatal("consumer must record the delivered id")
	}

	// A different id is a new delivery.
	other, _ := NewEvent(KindResourceDeleted)
	if err := consumer.Deliver(ctx, other); err != nil {
		t.Fatalf("delivery of a new id: %v", err)
	}
	if len(handled) != 2 {
		t.Fatalf("expected 2 handler calls, got %d", len(handled))
	}
}

// TestConsumerFailedDeliveryIsRetried proves a failed handler is not recorded,
// so the same id can be redelivered (at-least-once).
func TestConsumerFailedDeliveryIsRetried(t *testing.T) {
	ctx := context.Background()

	calls := 0
	consumer := NewConsumer(nil, func(ctx context.Context, ev *Event) error {
		calls++
		if calls == 1 {
			return errors.New("handler exploded")
		}
		return nil
	})

	ev, _ := NewEvent(KindOperationCompleted)
	if err := consumer.Deliver(ctx, ev); err == nil {
		t.Fatal("first delivery must surface the handler error")
	}
	if consumer.Delivered(ev.ID) {
		t.Fatal("failed delivery must not be recorded as delivered")
	}
	if err := consumer.Deliver(ctx, ev); err != nil {
		t.Fatalf("redelivery: %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected 2 handler calls (retry), got %d", calls)
	}
	if !consumer.Delivered(ev.ID) {
		t.Fatal("successful redelivery must be recorded")
	}
}
