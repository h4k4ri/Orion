package events

import (
	"context"
	"errors"
	"testing"
)

// TestMemoryOutboxEnqueueClaimMarkPublished covers the outbox lifecycle:
// enqueue (idempotent), claim pending with attempt count, mark published.
func TestMemoryOutboxEnqueueClaimMarkPublished(t *testing.T) {
	ctx := context.Background()
	outbox := NewMemoryOutbox()

	ev, err := NewEvent(KindResourceCreated)
	if err != nil {
		t.Fatalf("NewEvent: %v", err)
	}

	if err := outbox.Enqueue(ctx, ev); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if err := outbox.Enqueue(ctx, ev); err != nil {
		t.Fatalf("duplicate enqueue must be a success, got: %v", err)
	}

	claimed, err := outbox.ClaimPending(ctx, 10)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if len(claimed) != 1 {
		t.Fatalf("expected 1 claimed entry, got %d", len(claimed))
	}
	if claimed[0].Event.ID != ev.ID || claimed[0].Attempts != 0 {
		t.Fatalf("unexpected entry: %+v", claimed[0])
	}

	// A failed attempt increments the counter and records the error.
	if err := outbox.MarkFailed(ctx, ev.ID, errors.New("boom")); err != nil {
		t.Fatalf("mark failed: %v", err)
	}
	status, ok := outbox.Status(ev.ID)
	if !ok || status.Attempts != 1 || status.LastError == "" {
		t.Fatalf("expected attempts=1 with error, got %+v", status)
	}
	// The entry is still claimable while below maxAttempts.
	claimed, err = outbox.ClaimPending(ctx, 10)
	if err != nil || len(claimed) != 1 || claimed[0].Attempts != 1 {
		t.Fatalf("expected pending entry with attempts=1, got %d (%v)", len(claimed), err)
	}

	if err := outbox.MarkPublished(ctx, ev.ID); err != nil {
		t.Fatalf("mark published: %v", err)
	}
	claimed, err = outbox.ClaimPending(ctx, 10)
	if err != nil {
		t.Fatalf("claim after publish: %v", err)
	}
	if len(claimed) != 0 {
		t.Fatalf("published entry must not be claimed again, got %d", len(claimed))
	}
	status, _ = outbox.Status(ev.ID)
	if !status.Published {
		t.Fatalf("expected published status, got %+v", status)
	}

	if err := outbox.MarkPublished(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unknown id, got %v", err)
	}
}

// TestMemoryOutboxExhaustedNotClaimed proves MarkExhausted retires an entry.
func TestMemoryOutboxExhaustedNotClaimed(t *testing.T) {
	ctx := context.Background()
	outbox := NewMemoryOutbox()
	ev, _ := NewEvent(KindResourceDeleted)
	if err := outbox.Enqueue(ctx, ev); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if err := outbox.MarkExhausted(ctx, ev.ID); err != nil {
		t.Fatalf("mark exhausted: %v", err)
	}
	claimed, err := outbox.ClaimPending(ctx, 10)
	if err != nil || len(claimed) != 0 {
		t.Fatalf("exhausted entry must not be claimed, got %d (%v)", len(claimed), err)
	}
}
