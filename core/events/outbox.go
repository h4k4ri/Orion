package events

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Outbox is the transactional queue that decouples a synchronous state change
// from its asynchronous publication (transactional outbox pattern).
type Outbox interface {
	// Enqueue records event for later publication. Enqueueing the same event
	// id twice is idempotent.
	Enqueue(ctx context.Context, event *Event) error
	// ClaimPending returns up to limit unpublished entries in creation order,
	// each with its current attempt count.
	ClaimPending(ctx context.Context, limit int) ([]*OutboxEntry, error)
	// MarkPublished flags the entry as successfully published.
	MarkPublished(ctx context.Context, id string) error
	// MarkFailed records a failed attempt, incrementing the attempt counter.
	MarkFailed(ctx context.Context, id string, err error) error
}

// OutboxEntry is a claimed, not-yet-published event. Attempts is the number of
// failed attempts recorded before this claim.
type OutboxEntry struct {
	Event    *Event
	Attempts int
}

// Exhauster is an optional extension implemented by outbox backends that can
// permanently retire an entry once the dispatcher gives up (attempts >=
// maxAttempts), so exhausted entries are never claimed again.
type Exhauster interface {
	MarkExhausted(ctx context.Context, id string) error
}

// OutboxStatus describes a single entry (test/observability helper).
type OutboxStatus struct {
	Attempts  int
	LastError string
	Published bool
	Exhausted bool
}

type outboxRecord struct {
	event       *Event
	attempts    int
	lastError   string
	published   bool
	exhausted   bool
	createdAt   time.Time
	publishedAt time.Time
}

// MemoryOutbox is an in-memory Outbox for tests and single-node setups.
// It is safe for concurrent use.
type MemoryOutbox struct {
	mu      sync.Mutex
	records map[string]*outboxRecord
	order   []string // insertion order (stands in for created_at)
}

// NewMemoryOutbox returns an empty in-memory outbox.
func NewMemoryOutbox() *MemoryOutbox {
	return &MemoryOutbox{records: make(map[string]*outboxRecord)}
}

// Enqueue records event for publication (idempotent by event id).
func (o *MemoryOutbox) Enqueue(ctx context.Context, event *Event) error {
	if event == nil {
		return fmt.Errorf("enqueue: event is nil")
	}
	if err := event.Validate(); err != nil {
		return fmt.Errorf("enqueue: %w", err)
	}

	o.mu.Lock()
	defer o.mu.Unlock()
	if _, exists := o.records[event.ID]; exists {
		return nil
	}
	o.records[event.ID] = &outboxRecord{
		event:     event.Clone(),
		createdAt: time.Now().UTC(),
	}
	o.order = append(o.order, event.ID)
	return nil
}

// ClaimPending returns up to limit pending (unpublished, unexhausted) entries
// in creation order. limit <= 0 means no limit.
func (o *MemoryOutbox) ClaimPending(ctx context.Context, limit int) ([]*OutboxEntry, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	var claimed []*OutboxEntry
	for _, id := range o.order {
		rec := o.records[id]
		if rec.published || rec.exhausted {
			continue
		}
		claimed = append(claimed, &OutboxEntry{
			Event:    rec.event.Clone(),
			Attempts: rec.attempts,
		})
		if limit > 0 && len(claimed) >= limit {
			break
		}
	}
	return claimed, nil
}

// MarkPublished flags the entry as published.
func (o *MemoryOutbox) MarkPublished(ctx context.Context, id string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	rec, ok := o.records[id]
	if !ok {
		return fmt.Errorf("%w: outbox entry %s", ErrNotFound, id)
	}
	rec.published = true
	rec.publishedAt = time.Now().UTC()
	rec.lastError = ""
	return nil
}

// MarkFailed records a failed attempt and increments the attempt counter.
func (o *MemoryOutbox) MarkFailed(ctx context.Context, id string, err error) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	rec, ok := o.records[id]
	if !ok {
		return fmt.Errorf("%w: outbox entry %s", ErrNotFound, id)
	}
	rec.attempts++
	if err != nil {
		rec.lastError = err.Error()
	}
	return nil
}

// MarkExhausted retires the entry so ClaimPending never returns it again.
func (o *MemoryOutbox) MarkExhausted(ctx context.Context, id string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	rec, ok := o.records[id]
	if !ok {
		return fmt.Errorf("%w: outbox entry %s", ErrNotFound, id)
	}
	rec.exhausted = true
	return nil
}

// Status returns the current state of an entry (test/observability helper).
func (o *MemoryOutbox) Status(id string) (OutboxStatus, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	rec, ok := o.records[id]
	if !ok {
		return OutboxStatus{}, false
	}
	return OutboxStatus{
		Attempts:  rec.attempts,
		LastError: rec.lastError,
		Published: rec.published,
		Exhausted: rec.exhausted,
	}, true
}
