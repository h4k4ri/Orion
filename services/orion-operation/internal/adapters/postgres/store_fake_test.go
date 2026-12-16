package postgres

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/horizon/orion/services/orion-operation/internal/domain"
	"github.com/horizon/orion/services/orion-operation/internal/ports"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

var errDriver = errors.New("driver failure")

type fakeRow struct {
	values []any
	err    error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	return fillDest(dest, r.values)
}

type fakeRows struct {
	pgx.Rows
	values  [][]any
	index   int
	err     error
	scanErr error
	closed  bool
}

func (r *fakeRows) Close()     { r.closed = true }
func (r *fakeRows) Err() error { return r.err }
func (r *fakeRows) Next() bool { return r.index < len(r.values) }
func (r *fakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	values := r.values[r.index]
	r.index++
	return fillDest(dest, values)
}

type fakeTx struct {
	pgx.Tx
	execErrs   []error
	execCalls  int
	queryRow   pgx.Row
	queryRowFn func(string) pgx.Row
	queryRows  pgx.Rows
	queryErr   error
	commitErr  error
	rows       []int64
}

func (t *fakeTx) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	t.execCalls++
	if len(t.execErrs) >= t.execCalls && t.execErrs[t.execCalls-1] != nil {
		return pgconn.CommandTag{}, t.execErrs[t.execCalls-1]
	}
	affected := int64(1)
	if len(t.rows) >= t.execCalls {
		affected = t.rows[t.execCalls-1]
	}
	return pgconn.NewCommandTag(fmt.Sprintf("UPDATE %d", affected)), nil
}
func (t *fakeTx) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	if t.queryRowFn != nil {
		return t.queryRowFn(sql)
	}
	return t.queryRow
}
func (t *fakeTx) Query(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
	if t.queryErr != nil {
		return nil, t.queryErr
	}
	return t.queryRows, nil
}
func (t *fakeTx) Commit(context.Context) error   { return t.commitErr }
func (t *fakeTx) Rollback(context.Context) error { return nil }

type fakePool struct {
	execErr  error
	queryErr error
	tag      pgconn.CommandTag
	row      pgx.Row
	rows     pgx.Rows
	rowFn    func(string) pgx.Row
	queryFn  func(string) (pgx.Rows, error)
	beginErr error
	tx       pgx.Tx
}

func (p *fakePool) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	if p.execErr != nil {
		return pgconn.CommandTag{}, p.execErr
	}
	if p.tag.String() == "" {
		return pgconn.NewCommandTag("UPDATE 1"), nil
	}
	return p.tag, nil
}
func (p *fakePool) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	if p.queryFn != nil {
		return p.queryFn(sql)
	}
	if p.queryErr != nil {
		return nil, p.queryErr
	}
	return p.rows, nil
}
func (p *fakePool) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	if p.rowFn != nil {
		return p.rowFn(sql)
	}
	return p.row
}
func (p *fakePool) Begin(context.Context) (pgx.Tx, error) {
	if p.beginErr != nil {
		return nil, p.beginErr
	}
	return p.tx, nil
}

type fakeLeaderConn struct {
	row      pgx.Row
	execErr  error
	released bool
}

func (c *fakeLeaderConn) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	if c.execErr != nil {
		return pgconn.CommandTag{}, c.execErr
	}
	return pgconn.NewCommandTag("SELECT 1"), nil
}
func (c *fakeLeaderConn) QueryRow(context.Context, string, ...any) pgx.Row { return c.row }
func (c *fakeLeaderConn) Release()                                         { c.released = true }

func fillDest(dest []any, values []any) error {
	if len(dest) != len(values) {
		return fmt.Errorf("scan: %d destinations for %d values", len(dest), len(values))
	}
	for i, target := range dest {
		value := values[i]
		if value == nil {
			continue
		}
		switch pointer := target.(type) {
		case *string:
			text, ok := value.(string)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not string", i, value)
			}
			*pointer = text
		case *int:
			number, ok := value.(int)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not int", i, value)
			}
			*pointer = number
		case *int64:
			number, ok := value.(int64)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not int64", i, value)
			}
			*pointer = number
		case *bool:
			flag, ok := value.(bool)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not bool", i, value)
			}
			*pointer = flag
		case *time.Time:
			stamp, ok := value.(time.Time)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not time.Time", i, value)
			}
			*pointer = stamp
		case *[]byte:
			data, ok := value.([]byte)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not []byte", i, value)
			}
			*pointer = data
		case *pgtype.Timestamptz:
			stamp, ok := value.(time.Time)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not time.Time", i, value)
			}
			*pointer = pgtype.Timestamptz{Time: stamp, Valid: true}
		case **string:
			text, ok := value.(string)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not string", i, value)
			}
			*pointer = &text
		case *domain.OperationState:
			text, ok := value.(string)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not string", i, value)
			}
			*pointer = domain.OperationState(text)
		case *domain.OperationStep:
			text, ok := value.(string)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not string", i, value)
			}
			*pointer = domain.OperationStep(text)
		default:
			return fmt.Errorf("scan: unsupported destination %T", target)
		}
	}
	return nil
}

func testStore(pool pgxPool) *Store { return &Store{pool: pool, schema: "orion_operation"} }

func operationRow(state string, started, finished any) []any {
	return []any{
		"op-1", "instance", "srv-1", "proj-1", "req-1", "create",
		state, "validate_identity", 2, int64(1), time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC),
		started, finished, "E", "boom",
	}
}

func TestCreateOperationStore(t *testing.T) {
	ctx := context.Background()
	op := domain.Operation{ID: "op-1", ResourceType: "instance", CreatedAt: time.Now().UTC()}

	created, err := testStore(&fakePool{tag: pgconn.NewCommandTag("INSERT 0 1")}).CreateOperation(ctx, op)
	if err != nil || !created {
		t.Fatalf("CreateOperation: %v %v", created, err)
	}
	created, err = testStore(&fakePool{tag: pgconn.NewCommandTag("INSERT 0 0")}).CreateOperation(ctx, op)
	if err != nil || created {
		t.Fatalf("expected duplicate create: %v %v", created, err)
	}
	if _, err := testStore(&fakePool{execErr: errDriver}).CreateOperation(ctx, op); !errors.Is(err, errDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}
}

func TestGetOperationStore(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	got, err := testStore(&fakePool{row: fakeRow{values: operationRow("PENDING", nil, nil)}}).GetOperation(ctx, "op-1")
	if err != nil {
		t.Fatalf("GetOperation: %v", err)
	}
	if got.ID != "op-1" || got.State != domain.StatePending || got.CurrentStep != domain.StepValidateIdentity || got.StartedAt != nil || got.ErrorCode != "E" {
		t.Fatalf("unexpected operation: %#v", got)
	}

	withTimes := fakeRow{values: operationRow("FAILED", now, now.Add(time.Minute))}
	got, err = testStore(&fakePool{row: withTimes}).GetOperation(ctx, "op-1")
	if err != nil || got.StartedAt == nil || got.FinishedAt == nil {
		t.Fatalf("expected timestamps, got %#v (%v)", got, err)
	}

	noErrors := operationRow("PENDING", nil, nil)
	noErrors[13], noErrors[14] = nil, nil
	if _, err := testStore(&fakePool{row: fakeRow{values: noErrors}}).GetOperation(ctx, "op-1"); err != nil {
		t.Fatalf("GetOperation without errors: %v", err)
	}

	if _, err := testStore(&fakePool{row: fakeRow{err: pgx.ErrNoRows}}).GetOperation(ctx, "missing"); !errors.Is(err, ports.ErrOperationNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
	if _, err := testStore(&fakePool{row: fakeRow{err: errDriver}}).GetOperation(ctx, "op-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
}

func TestUpdateOperationStore(t *testing.T) {
	ctx := context.Background()
	op := domain.Operation{ID: "op-1"}
	if err := testStore(&fakePool{tag: pgconn.NewCommandTag("UPDATE 1")}).UpdateOperation(ctx, op); err != nil {
		t.Fatalf("UpdateOperation: %v", err)
	}
	if err := testStore(&fakePool{tag: pgconn.NewCommandTag("UPDATE 0")}).UpdateOperation(ctx, op); !errors.Is(err, ports.ErrOptimisticLockConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	if err := testStore(&fakePool{execErr: errDriver}).UpdateOperation(ctx, op); !errors.Is(err, errDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}
}

func TestListOperationsStore(t *testing.T) {
	ctx := context.Background()
	row := operationRow("PENDING", nil, nil)
	items, err := testStore(&fakePool{rows: &fakeRows{values: [][]any{row}}}).ListOperations(ctx, "proj-1")
	if err != nil || len(items) != 1 || items[0].ID != "op-1" {
		t.Fatalf("ListOperations: %v %#v", err, items)
	}
	if _, err := testStore(&fakePool{queryErr: errDriver}).ListOperations(ctx, "proj-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected query error, got %v", err)
	}
	if _, err := testStore(&fakePool{rows: &fakeRows{values: [][]any{row}, scanErr: errDriver}}).ListOperations(ctx, "proj-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	if _, err := testStore(&fakePool{rows: &fakeRows{err: errDriver}}).ListOperations(ctx, "proj-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected rows error, got %v", err)
	}
}

func TestAppendEventStore(t *testing.T) {
	ctx := context.Background()
	event := domain.OperationEvent{ID: "ev-1", OperationID: "op-1", CreatedAt: time.Now()}
	if err := testStore(&fakePool{tx: &fakeTx{queryRow: fakeRow{values: []any{int64(1)}}}}).AppendEvent(ctx, event); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}
	if err := testStore(&fakePool{beginErr: errDriver}).AppendEvent(ctx, event); !errors.Is(err, errDriver) {
		t.Fatalf("expected begin error, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{execErrs: []error{errDriver}}}).AppendEvent(ctx, event); !errors.Is(err, errDriver) {
		t.Fatalf("expected lock error, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{queryRow: fakeRow{err: errDriver}}}).AppendEvent(ctx, event); !errors.Is(err, errDriver) {
		t.Fatalf("expected sequence error, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{queryRow: fakeRow{values: []any{int64(1)}}, execErrs: []error{nil, errDriver}}}).AppendEvent(ctx, event); !errors.Is(err, errDriver) {
		t.Fatalf("expected insert error, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{queryRow: fakeRow{values: []any{int64(1)}}, commitErr: errDriver}}).AppendEvent(ctx, event); !errors.Is(err, errDriver) {
		t.Fatalf("expected commit error, got %v", err)
	}
}

func TestGetNextSequenceAndEventsStore(t *testing.T) {
	ctx := context.Background()
	if sequence, err := testStore(&fakePool{row: fakeRow{values: []any{int64(4)}}}).GetNextSequence(ctx, "op-1"); err != nil || sequence != 4 {
		t.Fatalf("GetNextSequence: %v %d", err, sequence)
	}
	if _, err := testStore(&fakePool{row: fakeRow{err: errDriver}}).GetNextSequence(ctx, "op-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}

	now := time.Now()
	row := []any{"ev-1", "op-1", int64(1), "STATE_TRANSITION", "PENDING", "VALIDATING", "validate_identity", []byte(`{}`), now}
	events, err := testStore(&fakePool{rows: &fakeRows{values: [][]any{row}}}).GetEvents(ctx, "op-1")
	if err != nil || len(events) != 1 || events[0].FromState != "PENDING" || events[0].Step != "validate_identity" {
		t.Fatalf("GetEvents: %v %#v", err, events)
	}

	nullRow := []any{"ev-2", "op-1", int64(2), "COMMAND_SENT", nil, nil, nil, nil, now}
	if _, err := testStore(&fakePool{rows: &fakeRows{values: [][]any{nullRow}}}).GetEvents(ctx, "op-1"); err != nil {
		t.Fatalf("GetEvents nulls: %v", err)
	}
	if _, err := testStore(&fakePool{queryErr: errDriver}).GetEvents(ctx, "op-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected query error, got %v", err)
	}
	if _, err := testStore(&fakePool{rows: &fakeRows{values: [][]any{row}, scanErr: errDriver}}).GetEvents(ctx, "op-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	if _, err := testStore(&fakePool{rows: &fakeRows{err: errDriver}}).GetEvents(ctx, "op-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected rows error, got %v", err)
	}
}

func TestOutboxInsertAndTransition(t *testing.T) {
	ctx := context.Background()
	outbox := ports.OutboxEvent{ID: "obox-1", AggregateID: "op-1", Subject: "operation.succeeded", Payload: []byte(`{}`)}
	event := domain.OperationEvent{ID: "ev-1", OperationID: "op-1"}
	op := domain.Operation{ID: "op-1", State: domain.StateSucceeded}

	if err := testStore(&fakePool{}).InsertOutboxEvent(ctx, outbox); err != nil {
		t.Fatalf("InsertOutboxEvent: %v", err)
	}
	if err := testStore(&fakePool{execErr: errDriver}).InsertOutboxEvent(ctx, outbox); !errors.Is(err, errDriver) {
		t.Fatalf("expected insert error, got %v", err)
	}

	if err := testStore(&fakePool{tx: &fakeTx{queryRow: fakeRow{values: []any{int64(2)}}}}).TransitionWithOutbox(ctx, op, event, outbox); err != nil {
		t.Fatalf("TransitionWithOutbox: %v", err)
	}
	cases := []struct {
		name string
		pool pgxPool
	}{
		{"begin", &fakePool{beginErr: errDriver}},
		{"lock", &fakePool{tx: &fakeTx{execErrs: []error{errDriver}}}},
		{"sequence", &fakePool{tx: &fakeTx{queryRow: fakeRow{err: errDriver}}}},
		{"event insert", &fakePool{tx: &fakeTx{queryRow: fakeRow{values: []any{int64(2)}}, execErrs: []error{nil, errDriver}}}},
		{"update", &fakePool{tx: &fakeTx{queryRow: fakeRow{values: []any{int64(2)}}, execErrs: []error{nil, nil, errDriver}}}},
		{"conflict", &fakePool{tx: &fakeTx{queryRow: fakeRow{values: []any{int64(2)}}, rows: []int64{1, 1, 0}}}},
		{"outbox insert", &fakePool{tx: &fakeTx{queryRow: fakeRow{values: []any{int64(2)}}, execErrs: []error{nil, nil, nil, errDriver}}}},
		{"commit", &fakePool{tx: &fakeTx{queryRow: fakeRow{values: []any{int64(2)}}, commitErr: errDriver}}},
	}
	for _, tc := range cases {
		if err := testStore(tc.pool).TransitionWithOutbox(ctx, op, event, outbox); err == nil {
			t.Fatalf("%s: expected error", tc.name)
		}
	}
}

func TestOutboxPublicationStore(t *testing.T) {
	ctx := context.Background()
	row := []any{"obox-1", "operation", "op-1", "operation.succeeded", []byte(`{}`), "trace-1", 3}
	if events, err := testStore(&fakePool{rows: &fakeRows{values: [][]any{row}}}).ListUnpublishedOutbox(ctx, 0); err != nil || len(events) != 1 || events[0].Attempts != 3 || events[0].TraceID != "trace-1" {
		t.Fatalf("ListUnpublishedOutbox: %v %#v", err, events)
	}
	if _, err := testStore(&fakePool{rows: &fakeRows{values: [][]any{row}}}).ListUnpublishedOutbox(ctx, 1000); err != nil {
		t.Fatalf("ListUnpublishedOutbox limit: %v", err)
	}
	if _, err := testStore(&fakePool{queryErr: errDriver}).ListUnpublishedOutbox(ctx, 10); !errors.Is(err, errDriver) {
		t.Fatalf("expected query error, got %v", err)
	}
	if _, err := testStore(&fakePool{rows: &fakeRows{values: [][]any{row}, scanErr: errDriver}}).ListUnpublishedOutbox(ctx, 10); !errors.Is(err, errDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	if _, err := testStore(&fakePool{rows: &fakeRows{err: errDriver}}).ListUnpublishedOutbox(ctx, 10); !errors.Is(err, errDriver) {
		t.Fatalf("expected rows error, got %v", err)
	}

	if err := testStore(&fakePool{}).MarkOutboxPublished(ctx, "obox-1"); err != nil {
		t.Fatalf("MarkOutboxPublished: %v", err)
	}
	if err := testStore(&fakePool{execErr: errDriver}).MarkOutboxPublished(ctx, "obox-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected publish error, got %v", err)
	}
}

func TestMarkOutboxFailedStore(t *testing.T) {
	ctx := context.Background()
	record := ports.OutboxEventRecord{OutboxEvent: ports.OutboxEvent{ID: "obox-1"}, Attempts: 2}

	if err := testStore(&fakePool{tx: &fakeTx{}}).MarkOutboxFailed(ctx, record, "temporary"); err != nil {
		t.Fatalf("MarkOutboxFailed retry: %v", err)
	}
	if err := testStore(&fakePool{beginErr: errDriver}).MarkOutboxFailed(ctx, record, "x"); !errors.Is(err, errDriver) {
		t.Fatalf("expected begin error, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{execErrs: []error{errDriver}}}).MarkOutboxFailed(ctx, record, "x"); !errors.Is(err, errDriver) {
		t.Fatalf("expected retry error, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{commitErr: errDriver}}).MarkOutboxFailed(ctx, record, "x"); !errors.Is(err, errDriver) {
		t.Fatalf("expected retry commit error, got %v", err)
	}

	dead := ports.OutboxEventRecord{OutboxEvent: ports.OutboxEvent{ID: "obox-2"}, Attempts: 9}
	if err := testStore(&fakePool{tx: &fakeTx{}}).MarkOutboxFailed(ctx, dead, "permanent"); err != nil {
		t.Fatalf("MarkOutboxFailed dead letter: %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{execErrs: []error{errDriver}}}).MarkOutboxFailed(ctx, dead, "x"); !errors.Is(err, errDriver) {
		t.Fatalf("expected dead letter insert error, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{execErrs: []error{nil, errDriver}}}).MarkOutboxFailed(ctx, dead, "x"); !errors.Is(err, errDriver) {
		t.Fatalf("expected dead letter update error, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{commitErr: errDriver}}).MarkOutboxFailed(ctx, dead, "x"); !errors.Is(err, errDriver) {
		t.Fatalf("expected dead letter commit error, got %v", err)
	}
}

func TestTryAcquireOutboxLeaderStore(t *testing.T) {
	ctx := context.Background()
	conn := &fakeLeaderConn{row: fakeRow{values: []any{true}}}
	store := testStore(&fakePool{})
	store.acquire = func(context.Context) (leaderConn, error) { return conn, nil }

	release, leader, err := store.TryAcquireOutboxLeader(ctx)
	if err != nil || !leader || release == nil {
		t.Fatalf("TryAcquireOutboxLeader: %v %v %v", release, leader, err)
	}
	release()
	if !conn.released {
		t.Fatal("expected connection released")
	}

	notLeader := &fakeLeaderConn{row: fakeRow{values: []any{false}}}
	store.acquire = func(context.Context) (leaderConn, error) { return notLeader, nil }
	if release, leader, err := store.TryAcquireOutboxLeader(ctx); err != nil || leader || release != nil {
		t.Fatalf("expected no leadership: %v %v %v", release, leader, err)
	}
	if !notLeader.released {
		t.Fatal("expected connection released when not leader")
	}

	store.acquire = func(context.Context) (leaderConn, error) { return nil, errDriver }
	if _, _, err := store.TryAcquireOutboxLeader(ctx); !errors.Is(err, errDriver) {
		t.Fatalf("expected acquire error, got %v", err)
	}

	failing := &fakeLeaderConn{row: fakeRow{err: errDriver}}
	store.acquire = func(context.Context) (leaderConn, error) { return failing, nil }
	if _, _, err := store.TryAcquireOutboxLeader(ctx); !errors.Is(err, errDriver) {
		t.Fatalf("expected lock query error, got %v", err)
	}
	if !failing.released {
		t.Fatal("expected connection released on query error")
	}
}
