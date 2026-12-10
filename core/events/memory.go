package events

import (
	"context"
	"fmt"
	"sort"
	"sync"
)

// MemoryStore is an in-memory Store used by tests and single-node setups.
// It is safe for concurrent use and deduplicates by event id.
type MemoryStore struct {
	mu     sync.RWMutex
	byID   map[string]*Event
	ids    []string // insertion order, kept deterministic for replay
}

// NewMemoryStore returns an empty in-memory store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{byID: make(map[string]*Event)}
}

// Append stores event, ignoring duplicates (idempotent by id).
func (s *MemoryStore) Append(ctx context.Context, event *Event) error {
	if event == nil {
		return fmt.Errorf("append: event is nil")
	}
	if err := event.Validate(); err != nil {
		return fmt.Errorf("append: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.byID[event.ID]; exists {
		return nil // dedup: same id twice is a success, not an error
	}
	s.byID[event.ID] = event.Clone()
	s.ids = append(s.ids, event.ID)
	return nil
}

// Get returns a copy of the stored event, or ErrNotFound.
func (s *MemoryStore) Get(ctx context.Context, id string) (*Event, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ev, ok := s.byID[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return ev.Clone(), nil
}

// List returns events matching filter, ordered by occurredAt ascending.
func (s *MemoryStore) List(ctx context.Context, filter EventFilter) ([]*Event, error) {
	s.mu.RLock()
	matched := make([]*Event, 0, len(s.ids))
	for _, id := range s.ids {
		ev := s.byID[id]
		if filter.matches(ev) {
			matched = append(matched, ev.Clone())
		}
	}
	s.mu.RUnlock()

	sort.SliceStable(matched, func(i, j int) bool {
		return matched[i].OccurredAt.Before(matched[j].OccurredAt)
	})

	if filter.Limit > 0 && len(matched) > filter.Limit {
		matched = matched[:filter.Limit]
	}
	return matched, nil
}

// Count returns the number of stored events (test/observability helper).
func (s *MemoryStore) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.ids)
}
