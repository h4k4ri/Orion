package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

type scriptedOutbox struct {
	entries          []*OutboxEntry
	claimErr         error
	markPublishedErr error
	markFailedErr    error
	markExhaustedErr error
	published        map[string]bool
	exhausted        map[string]bool
	failures         map[string]int
}

func newScriptedOutbox(entries ...*OutboxEntry) *scriptedOutbox {
	return &scriptedOutbox{
		entries:   entries,
		published: make(map[string]bool),
		exhausted: make(map[string]bool),
		failures:  make(map[string]int),
	}
}

func (o *scriptedOutbox) Enqueue(ctx context.Context, event *Event) error { return nil }

func (o *scriptedOutbox) ClaimPending(ctx context.Context, limit int) ([]*OutboxEntry, error) {
	if o.claimErr != nil {
		return nil, o.claimErr
	}
	return o.entries, nil
}

func (o *scriptedOutbox) MarkPublished(ctx context.Context, id string) error {
	if o.markPublishedErr != nil {
		return o.markPublishedErr
	}
	o.published[id] = true
	return nil
}

func (o *scriptedOutbox) MarkFailed(ctx context.Context, id string, err error) error {
	if o.markFailedErr != nil {
		return o.markFailedErr
	}
	o.failures[id]++
	return nil
}

func (o *scriptedOutbox) MarkExhausted(ctx context.Context, id string) error {
	if o.markExhaustedErr != nil {
		return o.markExhaustedErr
	}
	o.exhausted[id] = true
	return nil
}

type scriptedStore struct {
	appendErr error
	appended  []*Event
	getErr    error
	getEvent  *Event
}

func (s *scriptedStore) Append(ctx context.Context, event *Event) error {
	if s.appendErr != nil {
		return s.appendErr
	}
	s.appended = append(s.appended, event.Clone())
	return nil
}

func (s *scriptedStore) Get(ctx context.Context, id string) (*Event, error) {
	if s.getErr != nil {
		return nil, s.getErr
	}
	if s.getEvent != nil && s.getEvent.ID == id {
		return s.getEvent.Clone(), nil
	}
	return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
}

func (s *scriptedStore) List(ctx context.Context, filter EventFilter) ([]*Event, error) {
	return nil, nil
}

func validEntry(t *testing.T, id string) *OutboxEntry {
	t.Helper()
	ev := eventAt(id, KindResourceCreated, "project-1", time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC))
	return &OutboxEntry{Event: ev}
}

func TestNewDispatcherDefaults(t *testing.T) {
	d := NewDispatcher(nil, nil, nil, 0, 0)
	if d.interval != DefaultInterval {
		t.Fatalf("interval = %v, want %v", d.interval, DefaultInterval)
	}
	if d.maxAttempts != DefaultMaxAttempts {
		t.Fatalf("maxAttempts = %d, want %d", d.maxAttempts, DefaultMaxAttempts)
	}

	var nilDispatcher *Dispatcher
	nilDispatcher.Start(context.Background())
	nilDispatcher.Stop()
	if err := nilDispatcher.RunOnce(context.Background()); err != nil {
		t.Fatalf("nil dispatcher RunOnce: %v", err)
	}
}

func TestDispatcherClaimErrorIsWrapped(t *testing.T) {
	outbox := newScriptedOutbox()
	outbox.claimErr = errors.New("claim exploded")
	d := NewDispatcher(outbox, nil, nil, time.Millisecond, 3)

	err := d.RunOnce(context.Background())
	if err == nil || !errors.Is(err, outbox.claimErr) {
		t.Fatalf("RunOnce must wrap the claim error, got %v", err)
	}
}

func TestDispatcherInvalidIDDoesNotBurnAttempts(t *testing.T) {
	ev := eventAt("", KindResourceCreated, "project-1", time.Now())
	outbox := newScriptedOutbox(&OutboxEntry{Event: ev})
	publisher := &recordingPublisher{}
	d := NewDispatcher(outbox, nil, publisher, time.Millisecond, 3)

	if err := d.RunOnce(context.Background()); err == nil {
		t.Fatal("entry without id must fail")
	}
	if outbox.failures[""] != 0 {
		t.Fatalf("invalid id must not increment attempts, got %d", outbox.failures[""])
	}
	if publisher.attempts != 0 {
		t.Fatalf("invalid id must not be published, got %d attempts", publisher.attempts)
	}
}

func TestDispatcherNoPublisherLeavesEntryPending(t *testing.T) {
	entry := validEntry(t, "ev-1")
	outbox := newScriptedOutbox(entry)
	store := &scriptedStore{}
	d := NewDispatcher(outbox, store, nil, time.Millisecond, 3)

	err := d.RunOnce(context.Background())
	if err == nil {
		t.Fatal("dispatch without a publisher must fail")
	}
	if outbox.failures["ev-1"] != 0 {
		t.Fatalf("missing publisher must not burn an attempt, got %d", outbox.failures["ev-1"])
	}
	if len(store.appended) != 1 {
		t.Fatalf("event must still be appended to the store, got %d", len(store.appended))
	}
}

func TestDispatcherStoreAppendFailureIsRecorded(t *testing.T) {
	entry := validEntry(t, "ev-1")
	outbox := newScriptedOutbox(entry)
	store := &scriptedStore{appendErr: errors.New("db down")}
	d := NewDispatcher(outbox, store, &recordingPublisher{}, time.Millisecond, 3)

	err := d.RunOnce(context.Background())
	if err == nil || !errors.Is(err, store.appendErr) {
		t.Fatalf("RunOnce must surface the append failure, got %v", err)
	}
	if outbox.failures["ev-1"] != 1 {
		t.Fatalf("append failure must record one attempt, got %d", outbox.failures["ev-1"])
	}
}

func TestDispatcherMarshalFailureIsRecorded(t *testing.T) {
	ev := eventAt("ev-1", KindResourceCreated, "project-1", time.Now())
	ev.Data = json.RawMessage(`{not-json`)
	outbox := newScriptedOutbox(&OutboxEntry{Event: ev})
	publisher := &recordingPublisher{}
	d := NewDispatcher(outbox, nil, publisher, time.Millisecond, 3)

	if err := d.RunOnce(context.Background()); err == nil {
		t.Fatal("RunOnce must fail when the envelope cannot be marshalled")
	}
	if publisher.attempts != 0 {
		t.Fatalf("marshal failure must not publish, got %d attempts", publisher.attempts)
	}
	if outbox.failures["ev-1"] != 1 {
		t.Fatalf("marshal failure must record one attempt, got %d", outbox.failures["ev-1"])
	}
}

func TestDispatcherMarkPublishedFailureIsSurfaced(t *testing.T) {
	entry := validEntry(t, "ev-1")
	outbox := newScriptedOutbox(entry)
	outbox.markPublishedErr = errors.New("bookkeeping failed")
	d := NewDispatcher(outbox, nil, &recordingPublisher{}, time.Millisecond, 3)

	err := d.RunOnce(context.Background())
	if err == nil || !errors.Is(err, outbox.markPublishedErr) {
		t.Fatalf("RunOnce must surface the mark-published failure, got %v", err)
	}
	if outbox.failures["ev-1"] != 0 {
		t.Fatalf("mark-published failure must not increment attempts, got %d", outbox.failures["ev-1"])
	}
}

func TestDispatcherMarkFailedFailureIsJoined(t *testing.T) {
	entry := validEntry(t, "ev-1")
	outbox := newScriptedOutbox(entry)
	outbox.markFailedErr = errors.New("bookkeeping failed")
	publisher := &recordingPublisher{err: errors.New("nats down")}
	d := NewDispatcher(outbox, nil, publisher, time.Millisecond, 3)

	err := d.RunOnce(context.Background())
	if err == nil || !errors.Is(err, outbox.markFailedErr) || !errors.Is(err, publisher.err) {
		t.Fatalf("RunOnce must join the publish and bookkeeping failures, got %v", err)
	}
}

func TestDispatcherExhaustedBookkeepingFailureIsJoined(t *testing.T) {
	entry := validEntry(t, "ev-1")
	outbox := newScriptedOutbox(entry)
	outbox.markExhaustedErr = errors.New("retire failed")
	publisher := &recordingPublisher{err: errors.New("nats down")}
	d := NewDispatcher(outbox, nil, publisher, time.Millisecond, 1)

	err := d.RunOnce(context.Background())
	if err == nil || !errors.Is(err, outbox.markExhaustedErr) || !errors.Is(err, publisher.err) {
		t.Fatalf("RunOnce must join the exhaustion bookkeeping failure, got %v", err)
	}
	if outbox.failures["ev-1"] != 1 {
		t.Fatalf("expected one recorded failure, got %d", outbox.failures["ev-1"])
	}
}

func TestDispatcherStartIsIdempotent(t *testing.T) {
	d := NewDispatcher(newScriptedOutbox(), nil, &recordingPublisher{}, time.Hour, 1)
	ctx := context.Background()

	d.Start(ctx)
	d.Start(ctx)
	d.Stop()
	d.Stop()
}

func TestConsumerNilAndMissingHandler(t *testing.T) {
	ctx := context.Background()
	var consumer *Consumer
	if err := consumer.Deliver(ctx, eventAt("e", KindResourceCreated, "p", time.Now())); err != nil {
		t.Fatalf("nil consumer must be a no-op, got %v", err)
	}
	if consumer.Delivered("e") {
		t.Fatal("nil consumer must not report deliveries")
	}

	withoutHandler := NewConsumer(nil, nil)
	if err := withoutHandler.Deliver(ctx, eventAt("e", KindResourceCreated, "p", time.Now())); err == nil {
		t.Fatal("consumer without handler must fail")
	}
	if err := withoutHandler.Deliver(ctx, nil); err != nil {
		t.Fatalf("nil event must be a no-op, got %v", err)
	}
}

func TestConsumerPanicReleasesDedupReservation(t *testing.T) {
	ctx := context.Background()
	calls := 0
	consumer := NewConsumer(nil, func(ctx context.Context, ev *Event) error {
		calls++
		if calls == 1 {
			panic("handler exploded")
		}
		return nil
	})
	ev := eventAt("ev-1", KindResourceCreated, "p", time.Now())

	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected the handler panic to propagate")
			}
		}()
		_ = consumer.Deliver(ctx, ev)
	}()

	if consumer.Delivered(ev.ID) {
		t.Fatal("panicking delivery must not be recorded as delivered")
	}
	if err := consumer.Deliver(ctx, ev); err != nil {
		t.Fatalf("redelivery after panic: %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected the handler to run twice, got %d", calls)
	}
}

func TestConsumerConcurrentDuplicateDeliveryRunsHandlerOnce(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	calls := 0
	consumer := NewConsumer(nil, func(ctx context.Context, ev *Event) error {
		mu.Lock()
		calls++
		mu.Unlock()
		return nil
	})
	ev := eventAt("ev-1", KindResourceCreated, "p", time.Now())

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := consumer.Deliver(ctx, ev.Clone()); err != nil {
				t.Errorf("deliver: %v", err)
			}
		}()
	}
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("concurrent duplicates must reach the handler once, got %d", calls)
	}
}

func TestConsumerUsesPersistedEnvelopeForReplay(t *testing.T) {
	ctx := context.Background()
	stored := eventAt("ev-1", KindResourceCreated, "project-1", time.Now())
	stored.CorrelationID = "canonical"
	store := &scriptedStore{getEvent: stored}

	var seen *Event
	consumer := NewConsumer(store, func(ctx context.Context, ev *Event) error {
		seen = ev
		return nil
	})

	redelivered := eventAt("ev-1", KindResourceCreated, "project-1", time.Now())
	redelivered.CorrelationID = "transport-copy"
	if err := consumer.Deliver(ctx, redelivered); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if seen == nil || seen.CorrelationID != "canonical" {
		t.Fatalf("handler must see the stored envelope, got %+v", seen)
	}
}

func TestMemoryStoreAppendRejectsNilAndInvalid(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()

	if err := store.Append(ctx, nil); err == nil {
		t.Fatal("append nil must fail")
	}
	if err := store.Append(ctx, &Event{ID: "ev-1"}); err == nil {
		t.Fatal("append invalid event must fail")
	}
	if _, err := store.Get(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get must wrap ErrNotFound, got %v", err)
	}
}

func TestMemoryOutboxBookkeepingRequiresExistingEntry(t *testing.T) {
	ctx := context.Background()
	outbox := NewMemoryOutbox()

	if err := outbox.MarkPublished(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mark published: %v", err)
	}
	if err := outbox.MarkFailed(ctx, "missing", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mark failed: %v", err)
	}
	if err := outbox.MarkExhausted(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mark exhausted: %v", err)
	}
	if _, ok := outbox.Status("missing"); ok {
		t.Fatal("status of unknown entry must be false")
	}
	if err := outbox.Enqueue(ctx, nil); err == nil {
		t.Fatal("enqueue nil must fail")
	}
	if _, err := outbox.ClaimPending(ctx, 0); err != nil {
		t.Fatalf("claim empty outbox: %v", err)
	}
}

func TestMemoryOutboxFailedWithoutCauseKeepsLastError(t *testing.T) {
	ctx := context.Background()
	outbox := NewMemoryOutbox()
	ev := eventAt("ev-1", KindResourceCreated, "p", time.Now())
	if err := outbox.Enqueue(ctx, ev); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if err := outbox.MarkFailed(ctx, ev.ID, errors.New("first")); err != nil {
		t.Fatalf("mark failed: %v", err)
	}
	if err := outbox.MarkFailed(ctx, ev.ID, nil); err != nil {
		t.Fatalf("mark failed without cause: %v", err)
	}
	status, _ := outbox.Status(ev.ID)
	if status.Attempts != 2 || status.LastError != "first" {
		t.Fatalf("expected attempts=2 preserving the last error, got %+v", status)
	}
}
