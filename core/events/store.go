package events

import (
	"context"
	"errors"
	"time"
)

// ErrNotFound is returned when an event id does not exist in the store.
var ErrNotFound = errors.New("event not found")

// Store is the durable, append-only event log used for dedup and replay.
type Store interface {
	// Append persists event. It is idempotent by id: appending an id that
	// already exists succeeds and does not create a second record, so the
	// at-least-once dispatcher can safely re-append on retry.
	Append(ctx context.Context, event *Event) error
	// Get returns the event with the given id, or ErrNotFound.
	Get(ctx context.Context, id string) (*Event, error)
	// List returns the events matching filter ordered by occurredAt
	// ascending; it backs replay.
	List(ctx context.Context, filter EventFilter) ([]*Event, error)
}

// EventFilter selects events for replay. Zero values match everything.
type EventFilter struct {
	Types     []string
	ProjectID string
	Since     *time.Time
	Until     *time.Time
	Limit     int
}

// matches reports whether ev satisfies the filter.
func (f EventFilter) matches(ev *Event) bool {
	if len(f.Types) > 0 {
		found := false
		for _, t := range f.Types {
			if t == ev.Type {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if f.ProjectID != "" && ev.ProjectID != f.ProjectID {
		return false
	}
	if f.Since != nil && ev.OccurredAt.Before(*f.Since) {
		return false
	}
	if f.Until != nil && ev.OccurredAt.After(*f.Until) {
		return false
	}
	return true
}
