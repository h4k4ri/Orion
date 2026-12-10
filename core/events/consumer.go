package events

import (
	"context"
	"fmt"
	"sync"
)

// Handler processes a delivered event. Returning an error signals the
// delivery failed and may be retried.
type Handler func(ctx context.Context, event *Event) error

// Consumer delivers events to a Handler with at-least-once semantics: a given
// event id is handed to the handler at most once per consumer instance, and
// deliveries whose handler failed are not recorded so they can be retried.
//
// The store, when configured, supplies the persisted envelope for replay so
// the handler always sees the canonical event; dedup itself is kept in memory.
type Consumer struct {
	store     Store
	handler   Handler
	mu        sync.Mutex
	delivered map[string]struct{}
}

// NewConsumer builds a consumer over store (may be nil) and handler.
func NewConsumer(store Store, handler Handler) *Consumer {
	return &Consumer{
		store:     store,
		handler:   handler,
		delivered: make(map[string]struct{}),
	}
}

// Deliver passes event to the handler unless its id was already delivered, in
// which case it returns nil without calling the handler (consumer-side dedup).
func (c *Consumer) Deliver(ctx context.Context, event *Event) error {
	if c == nil || event == nil {
		return nil
	}
	if c.handler == nil {
		return fmt.Errorf("deliver: consumer has no handler")
	}

	// Reserve the id atomically so concurrent deliveries of the same id reach
	// the handler only once.
	c.mu.Lock()
	if _, dup := c.delivered[event.ID]; dup {
		c.mu.Unlock()
		return nil
	}
	c.delivered[event.ID] = struct{}{}
	c.mu.Unlock()

	delivered := false
	defer func() {
		if !delivered {
			// The handler failed (or panicked): release the reservation so a
			// redelivery can be attempted again.
			c.mu.Lock()
			delete(c.delivered, event.ID)
			c.mu.Unlock()
		}
	}()

	if c.store != nil {
		if persisted, err := c.store.Get(ctx, event.ID); err == nil && persisted != nil {
			event = persisted
		}
	}
	if err := c.handler(ctx, event); err != nil {
		return err
	}
	delivered = true
	return nil
}

// Delivered reports whether the id was already handled successfully.
func (c *Consumer) Delivered(id string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.delivered[id]
	return ok
}
