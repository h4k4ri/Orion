package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Publisher delivers a marshalled event to a subject (NATS, in-memory fake,
// ...). Implementations must be safe for use from the dispatch loop.
type Publisher interface {
	Publish(ctx context.Context, subject string, payload []byte) error
}

const (
	// dispatchBatch is the maximum number of outbox entries claimed per tick.
	dispatchBatch = 64
	// DefaultInterval is used when a dispatcher is created with interval <= 0.
	DefaultInterval = 100 * time.Millisecond
	// DefaultMaxAttempts is used when a dispatcher is created with
	// maxAttempts <= 0.
	DefaultMaxAttempts = 5
)

// Dispatcher drains the outbox: claim pending entries, append each event to
// the store (idempotent dedup), publish it, then mark it published. Failures
// are recorded with an incremented attempt count; once attempts reach
// maxAttempts the entry is retired (exhausted) so it is never claimed again —
// there is no infinite retry loop.
type Dispatcher struct {
	outbox      Outbox
	store       Store
	publisher   Publisher
	interval    time.Duration
	maxAttempts int

	mu      sync.Mutex
	running bool
	stopCh  chan struct{}
	doneCh  chan struct{}
}

// NewDispatcher builds a dispatcher. interval <= 0 falls back to
// DefaultInterval and maxAttempts <= 0 to DefaultMaxAttempts.
func NewDispatcher(outbox Outbox, store Store, publisher Publisher, interval time.Duration, maxAttempts int) *Dispatcher {
	if interval <= 0 {
		interval = DefaultInterval
	}
	if maxAttempts <= 0 {
		maxAttempts = DefaultMaxAttempts
	}
	return &Dispatcher{
		outbox:      outbox,
		store:       store,
		publisher:   publisher,
		interval:    interval,
		maxAttempts: maxAttempts,
	}
}

// Start launches the background dispatch loop. It is a no-op when the
// dispatcher is already running. The loop stops when ctx is cancelled or
// Stop is called.
func (d *Dispatcher) Start(ctx context.Context) {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.running {
		d.mu.Unlock()
		return
	}
	d.stopCh = make(chan struct{})
	d.doneCh = make(chan struct{})
	d.running = true
	stopCh, doneCh := d.stopCh, d.doneCh
	d.mu.Unlock()

	go func() {
		defer func() {
			d.mu.Lock()
			d.running = false
			d.mu.Unlock()
			close(doneCh)
		}()

		ticker := time.NewTicker(d.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stopCh:
				return
			case <-ticker.C:
				_ = d.RunOnce(ctx)
			}
		}
	}()
}

// Stop stops the loop started by Start and waits for it to exit. Stopping an
// idle dispatcher is a no-op.
func (d *Dispatcher) Stop() {
	if d == nil {
		return
	}
	d.mu.Lock()
	if !d.running {
		d.mu.Unlock()
		return
	}
	close(d.stopCh)
	doneCh := d.doneCh
	d.mu.Unlock()
	<-doneCh
}

// RunOnce performs a single dispatch tick without starting any goroutine, so
// it is directly testable:
//
//  1. claim pending outbox entries;
//  2. append each event to the store (idempotent — a duplicate id is a
//     success, which is what makes at-least-once publication safe);
//  3. publish on SubjectFor(type);
//  4. mark published, or mark failed with an incremented attempt count and
//     retire the entry once attempts >= maxAttempts.
//
// It returns the errors encountered during the tick (nil when everything
// succeeded); failed entries stay or become claimable again until they are
// exhausted.
func (d *Dispatcher) RunOnce(ctx context.Context) error {
	if d == nil || d.outbox == nil {
		return nil
	}
	entries, err := d.outbox.ClaimPending(ctx, dispatchBatch)
	if err != nil {
		return fmt.Errorf("claim pending: %w", err)
	}

	var errs []error
	for _, entry := range entries {
		if err := d.dispatch(ctx, entry); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// dispatch runs the claim -> append -> publish -> mark pipeline for one entry.
func (d *Dispatcher) dispatch(ctx context.Context, entry *OutboxEntry) error {
	if entry == nil || entry.Event == nil {
		return nil
	}
	ev := entry.Event

	if ev.ID == "" {
		// Without an id the entry cannot be addressed for retries; surface
		// the problem instead of spinning on it.
		return fmt.Errorf("dispatch: %w", ev.Validate())
	}
	if err := ev.Validate(); err != nil {
		return d.fail(ctx, entry, err)
	}

	if d.store != nil {
		if err := d.store.Append(ctx, ev); err != nil {
			return d.fail(ctx, entry, fmt.Errorf("append %s: %w", ev.ID, err))
		}
	}

	if d.publisher == nil {
		// No publisher configured: leave the entry pending for a later run
		// instead of burning attempts.
		return fmt.Errorf("dispatch: no publisher configured")
	}

	subject := SubjectFor(ev.Type)
	payload, err := json.Marshal(ev)
	if err != nil {
		return d.fail(ctx, entry, fmt.Errorf("marshal %s: %w", ev.ID, err))
	}
	if err := d.publisher.Publish(ctx, subject, payload); err != nil {
		return d.fail(ctx, entry, fmt.Errorf("publish %s: %w", subject, err))
	}

	if err := d.outbox.MarkPublished(ctx, ev.ID); err != nil {
		return fmt.Errorf("mark published %s: %w", ev.ID, err)
	}
	return nil
}

// fail records the failed attempt (MarkFailed increments the stored attempt
// count) and retires the entry once it reaches maxAttempts.
func (d *Dispatcher) fail(ctx context.Context, entry *OutboxEntry, cause error) error {
	if err := d.outbox.MarkFailed(ctx, entry.Event.ID, cause); err != nil {
		return errors.Join(cause, fmt.Errorf("mark failed %s: %w", entry.Event.ID, err))
	}
	// MarkFailed just incremented the counter, so the entry now has
	// entry.Attempts+1 failures.
	if entry.Attempts+1 >= d.maxAttempts {
		if ex, ok := d.outbox.(Exhauster); ok {
			if err := ex.MarkExhausted(ctx, entry.Event.ID); err != nil {
				return errors.Join(cause, fmt.Errorf("mark exhausted %s: %w", entry.Event.ID, err))
			}
		}
	}
	return cause
}
