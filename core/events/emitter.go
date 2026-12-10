package events

import (
	"context"
	"fmt"
)

// Emitter enqueues events on the synchronous state-change path: the caller
// persists its change, then hands the envelope to the outbox so publication
// happens asynchronously with at-least-once semantics.
//
// The zero configuration (a nil *Emitter) is a no-op, so existing
// constructors keep working without an outbox.
type Emitter struct {
	outbox Outbox
}

// NewEmitter wraps outbox for synchronous enqueueing on state-change paths.
func NewEmitter(outbox Outbox) *Emitter {
	return &Emitter{outbox: outbox}
}

// Enqueue records ev on the outbox. A nil *Emitter (or nil outbox) ignores the
// event and returns nil; an invalid event returns an error.
func (e *Emitter) Enqueue(ctx context.Context, ev *Event) error {
	if e == nil || e.outbox == nil {
		return nil
	}
	if ev == nil {
		return fmt.Errorf("enqueue: event is nil")
	}
	return e.outbox.Enqueue(ctx, ev)
}
