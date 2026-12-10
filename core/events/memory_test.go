package events

import (
	"context"
	"testing"
	"time"
)

// eventAt builds a valid envelope with an explicit timestamp, for replay tests.
func eventAt(id, eventType, projectID string, at time.Time) *Event {
	return &Event{
		ID:         id,
		Type:       eventType,
		Version:    Version,
		Source:     SourceCore,
		ProjectID:  projectID,
		OccurredAt: at,
	}
}

// TestMemoryStoreAppendDeduplicatesByID proves Append is idempotent: the same
// id twice yields a single record and no error.
func TestMemoryStoreAppendDeduplicatesByID(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()

	ev, err := NewEvent(KindResourceCreated)
	if err != nil {
		t.Fatalf("NewEvent: %v", err)
	}

	if err := store.Append(ctx, ev); err != nil {
		t.Fatalf("first append: %v", err)
	}
	if err := store.Append(ctx, ev); err != nil {
		t.Fatalf("duplicate append must be a success, got error: %v", err)
	}
	if err := store.Append(ctx, ev.Clone()); err != nil {
		t.Fatalf("duplicate append (clone) must be a success, got error: %v", err)
	}

	if got := store.Count(); got != 1 {
		t.Fatalf("expected 1 stored event after dedup, got %d", got)
	}
	stored, err := store.Get(ctx, ev.ID)
	if err != nil || stored.ID != ev.ID {
		t.Fatalf("Get(%s) = %v, %v", ev.ID, stored, err)
	}
	if _, err := store.Get(ctx, "missing"); err == nil {
		t.Fatal("Get must fail for an unknown id")
	}
}

// TestMemoryStoreListReplayFilter proves replay filtering by type, project and
// time window, with ordering and limit.
func TestMemoryStoreListReplayFilter(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()

	base := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	created := eventAt("ev-1", KindResourceCreated, "project-1", base)
	completed := eventAt("ev-2", KindOperationCompleted, "project-1", base.Add(time.Hour))
	otherProject := eventAt("ev-3", KindResourceCreated, "project-2", base.Add(2*time.Hour))

	for _, ev := range []*Event{created, completed, otherProject} {
		if err := store.Append(ctx, ev); err != nil {
			t.Fatalf("append %s: %v", ev.ID, err)
		}
	}

	// Type filter.
	got, err := store.List(ctx, EventFilter{Types: []string{KindResourceCreated}})
	if err != nil {
		t.Fatalf("list by type: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("type filter: expected 2 events, got %d", len(got))
	}

	// Type + time window (base+30m .. base+90m) keeps only ev-2.
	since := base.Add(30 * time.Minute)
	until := base.Add(90 * time.Minute)
	got, err = store.List(ctx, EventFilter{
		Types: []string{KindOperationCompleted},
		Since: &since,
		Until: &until,
	})
	if err != nil {
		t.Fatalf("list by window: %v", err)
	}
	if len(got) != 1 || got[0].ID != "ev-2" {
		t.Fatalf("window filter: expected [ev-2], got %v", ids(got))
	}

	// Project filter.
	got, err = store.List(ctx, EventFilter{ProjectID: "project-1"})
	if err != nil {
		t.Fatalf("list by project: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("project filter: expected 2 events, got %d", len(got))
	}

	// Ordering (occurredAt ascending) + limit.
	got, err = store.List(ctx, EventFilter{Limit: 2})
	if err != nil {
		t.Fatalf("list with limit: %v", err)
	}
	if len(got) != 2 || got[0].ID != "ev-1" || got[1].ID != "ev-2" {
		t.Fatalf("expected [ev-1 ev-2] ordered by occurredAt, got %v", ids(got))
	}
}

func ids(events []*Event) []string {
	out := make([]string, len(events))
	for i, ev := range events {
		out[i] = ev.ID
	}
	return out
}
