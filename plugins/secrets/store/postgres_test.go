package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var errDriver = errors.New("driver failure")

type fakeTx struct {
	pgx.Tx
	row         pgx.Row
	execErr     error
	commitErr   error
	rollbackErr error
	executed    int
	committed   bool
	rolledBack  bool
}

func (t *fakeTx) QueryRow(_ context.Context, _ string, _ ...any) pgx.Row { return t.row }

func (t *fakeTx) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	t.executed++
	if t.execErr != nil {
		return pgconn.CommandTag{}, t.execErr
	}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func (t *fakeTx) Commit(context.Context) error {
	t.committed = true
	return t.commitErr
}

func (t *fakeTx) Rollback(context.Context) error {
	t.rolledBack = true
	return t.rollbackErr
}

type fakePool struct {
	pingErr  error
	execErr  error
	queryErr error
	beginErr error
	rows     pgx.Rows
	row      pgx.Row
	tx       pgx.Tx
	execTag  pgconn.CommandTag
	closed   bool
}

func (f *fakePool) Close() { f.closed = true }

func (f *fakePool) Ping(context.Context) error { return f.pingErr }

func (f *fakePool) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	if f.execErr != nil {
		return pgconn.CommandTag{}, f.execErr
	}
	return f.execTag, nil
}

func (f *fakePool) Query(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	return f.rows, nil
}

func (f *fakePool) QueryRow(_ context.Context, _ string, _ ...any) pgx.Row { return f.row }

func (f *fakePool) Begin(context.Context) (pgx.Tx, error) {
	if f.beginErr != nil {
		return nil, f.beginErr
	}
	return f.tx, nil
}

type fakeRow struct {
	values []any
	err    error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	return scanInto(dest, r.values)
}

type fakeRows struct {
	pgx.Rows
	values  [][]any
	index   int
	err     error
	scanErr error
	closed  bool
}

func (r *fakeRows) Close() { r.closed = true }

func (r *fakeRows) Err() error { return r.err }

func (r *fakeRows) Next() bool { return r.index < len(r.values) }

func (r *fakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	values := r.values[r.index]
	r.index++
	return scanInto(dest, values)
}

func scanInto(dest []any, values []any) error {
	if len(dest) != len(values) {
		return fmt.Errorf("scan: %d destinations for %d values", len(dest), len(values))
	}
	for i, target := range dest {
		switch pointer := target.(type) {
		case *string:
			value, ok := values[i].(string)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not string", i, values[i])
			}
			*pointer = value
		case *time.Time:
			value, ok := values[i].(time.Time)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not time.Time", i, values[i])
			}
			*pointer = value
		default:
			return fmt.Errorf("scan: unsupported destination %T", target)
		}
	}
	return nil
}

func testPostgres(pool pgxPool) *Postgres { return &Postgres{pool: pool} }

var sampleTime = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

func TestOpenPostgresReleasesThePoolOnFailure(t *testing.T) {
	pingFailure := &fakePool{pingErr: errDriver}
	if _, err := openPostgres(context.Background(), pingFailure); !errors.Is(err, errDriver) {
		t.Fatalf("openPostgres ping error = %v, want wrapped driver error", err)
	}
	if !pingFailure.closed {
		t.Fatal("pool must be closed when ping fails")
	}

	schemaFailure := &fakePool{execErr: errDriver}
	if _, err := openPostgres(context.Background(), schemaFailure); !errors.Is(err, errDriver) {
		t.Fatalf("openPostgres schema error = %v, want wrapped driver error", err)
	}
	if !schemaFailure.closed {
		t.Fatal("pool must be closed when the schema fails")
	}

	pool := &fakePool{}
	opened, err := openPostgres(context.Background(), pool)
	if err != nil {
		t.Fatalf("openPostgres: %v", err)
	}
	if pool.closed || opened.pool != pool {
		t.Fatalf("openPostgres = %+v, want an open store over the pool", opened)
	}
}

func TestNewPostgresRejectsUnusableDSNs(t *testing.T) {
	if _, err := NewPostgres(context.Background(), ""); err == nil {
		t.Fatal("empty dsn must fail")
	}
	if _, err := NewPostgres(context.Background(), "postgres://%zz@localhost/db"); err == nil {
		t.Fatal("malformed dsn must fail to parse")
	}
	if _, err := NewPostgres(context.Background(), "postgres://user:pass@127.0.0.1:1/db?sslmode=disable&connect_timeout=1"); err == nil {
		t.Fatal("unreachable database must fail the ping")
	}
}

func TestCloseReleasesPool(t *testing.T) {
	pool := &fakePool{}
	if err := testPostgres(pool).Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !pool.closed {
		t.Fatal("Close must release the pool")
	}
}

func TestCreateInsertsFreshSecret(t *testing.T) {
	ctx := context.Background()
	tx := &fakeTx{row: fakeRow{err: pgx.ErrNoRows}}
	pool := &fakePool{tx: tx}

	result, err := testPostgres(pool).Create(ctx, CreateSecret{
		ID: "secret-00000001", ProjectID: "proj-1", Name: "db-password",
		Value: "first-value", Type: "password", Now: sampleTime,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if result.Rotated || result.PreviousVersion != "" {
		t.Fatalf("result = %+v, want a fresh insert", result)
	}
	secret := result.Secret
	if secret.Version != "v1" || secret.Value != "first-value" || secret.Type != "password" {
		t.Fatalf("secret = %+v", secret)
	}
	if !secret.CreatedAt.Equal(sampleTime) || !secret.UpdatedAt.Equal(sampleTime) || !secret.RotatedAt.Equal(sampleTime) {
		t.Fatalf("timestamps = %+v, want the supplied clock", secret)
	}
	if tx.executed != 1 || !tx.committed {
		t.Fatalf("tx executed %d, committed %v, want one insert and a commit", tx.executed, tx.committed)
	}

	missingClock := &fakeTx{row: fakeRow{err: pgx.ErrNoRows}}
	result, err = testPostgres(&fakePool{tx: missingClock}).Create(ctx, CreateSecret{
		ID: "secret-00000002", ProjectID: "proj-1", Name: "token", Value: "v",
	})
	if err != nil {
		t.Fatalf("Create without clock: %v", err)
	}
	if result.Secret.CreatedAt.IsZero() {
		t.Fatal("Create must default the clock when Now is zero")
	}
}

func TestCreateRejectsMissingKeyBeforeUsingThePool(t *testing.T) {
	if _, err := testPostgres(&fakePool{}).Create(context.Background(), CreateSecret{Name: "n", Value: "v"}); err == nil {
		t.Fatal("Create without projectId must fail")
	}
	if _, err := testPostgres(&fakePool{}).Create(context.Background(), CreateSecret{ProjectID: "p", Value: "v"}); err == nil {
		t.Fatal("Create without name must fail")
	}
}

func TestCreateFailsWhenTheTransactionCannotBegin(t *testing.T) {
	_, err := testPostgres(&fakePool{beginErr: errDriver}).Create(context.Background(), CreateSecret{
		ID: "secret-1", ProjectID: "proj-1", Name: "n", Value: "v", Now: sampleTime,
	})
	if !errors.Is(err, errDriver) {
		t.Fatalf("Create error = %v, want begin failure", err)
	}
}

func TestCreateFailsWhenInsertOrCommitFails(t *testing.T) {
	ctx := context.Background()
	insertFailure := &fakeTx{row: fakeRow{err: pgx.ErrNoRows}, execErr: errDriver}
	if _, err := testPostgres(&fakePool{tx: insertFailure}).Create(ctx, CreateSecret{
		ID: "secret-1", ProjectID: "proj-1", Name: "n", Value: "v", Now: sampleTime,
	}); !errors.Is(err, errDriver) {
		t.Fatalf("Create insert error = %v, want wrapped driver error", err)
	}

	commitFailure := &fakeTx{row: fakeRow{err: pgx.ErrNoRows}, commitErr: errDriver}
	if _, err := testPostgres(&fakePool{tx: commitFailure}).Create(ctx, CreateSecret{
		ID: "secret-1", ProjectID: "proj-1", Name: "n", Value: "v", Now: sampleTime,
	}); !errors.Is(err, errDriver) {
		t.Fatalf("Create commit error = %v, want wrapped driver error", err)
	}
}

func TestCreateFailsWhenTheLookupFails(t *testing.T) {
	_, err := testPostgres(&fakePool{tx: &fakeTx{row: fakeRow{err: errDriver}}}).Create(context.Background(), CreateSecret{
		ID: "secret-1", ProjectID: "proj-1", Name: "n", Value: "v", Now: sampleTime,
	})
	if !errors.Is(err, errDriver) {
		t.Fatalf("Create error = %v, want lookup failure", err)
	}
}

func TestCreateRotatesExistingSecret(t *testing.T) {
	ctx := context.Background()
	created := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	tx := &fakeTx{row: fakeRow{values: []any{"v1", created, "opaque"}}}
	result, err := testPostgres(&fakePool{tx: tx}).Create(ctx, CreateSecret{
		ID: "secret-rotate", ProjectID: "proj-1", Name: "db-password",
		Value: "second-value", Now: sampleTime,
	})
	if err != nil {
		t.Fatalf("Create(rotation): %v", err)
	}
	if !result.Rotated || result.PreviousVersion != "v1" || result.Secret.Version != "v2" {
		t.Fatalf("result = %+v, want v1 -> v2 rotation", result)
	}
	if result.Secret.Type != "opaque" {
		t.Fatalf("type = %q, want the existing type when the input omits it", result.Secret.Type)
	}
	if !result.Secret.CreatedAt.Equal(created) {
		t.Fatalf("createdAt = %s, want the original creation time", result.Secret.CreatedAt)
	}
	if tx.executed != 1 || !tx.committed {
		t.Fatalf("tx executed %d, committed %v, want one update and a commit", tx.executed, tx.committed)
	}

	typed := &fakeTx{row: fakeRow{values: []any{"v4", created, "opaque"}}}
	typedResult, err := testPostgres(&fakePool{tx: typed}).Create(ctx, CreateSecret{
		ID: "secret-rotate", ProjectID: "proj-1", Name: "db-password",
		Value: "third-value", Type: "password", Now: sampleTime,
	})
	if err != nil {
		t.Fatalf("Create(rotation with type): %v", err)
	}
	if typedResult.Secret.Type != "password" || typedResult.Secret.Version != "v5" {
		t.Fatalf("typed rotation = %+v", typedResult.Secret)
	}
}

func TestCreateFailsWhenRotationOrCommitFails(t *testing.T) {
	ctx := context.Background()
	tx := &fakeTx{row: fakeRow{values: []any{"v1", sampleTime, "opaque"}}, execErr: errDriver}
	if _, err := testPostgres(&fakePool{tx: tx}).Create(ctx, CreateSecret{
		ID: "secret-1", ProjectID: "proj-1", Name: "n", Value: "v", Now: sampleTime,
	}); !errors.Is(err, errDriver) {
		t.Fatalf("Create rotate error = %v, want wrapped driver error", err)
	}

	commitFailure := &fakeTx{row: fakeRow{values: []any{"v1", sampleTime, "opaque"}}, commitErr: errDriver}
	if _, err := testPostgres(&fakePool{tx: commitFailure}).Create(ctx, CreateSecret{
		ID: "secret-1", ProjectID: "proj-1", Name: "n", Value: "v", Now: sampleTime,
	}); !errors.Is(err, errDriver) {
		t.Fatalf("Create rotate commit error = %v, want wrapped driver error", err)
	}
}

func TestGetReadsSecretAndMapsErrors(t *testing.T) {
	ctx := context.Background()
	pool := &fakePool{row: fakeRow{values: []any{
		"secret-1", "proj-1", "db-password", "value", "v1", "opaque",
		sampleTime, sampleTime, sampleTime,
	}}}
	secret, err := testPostgres(pool).Get(ctx, "proj-1", "db-password")
	if err != nil || secret.Value != "value" || secret.Version != "v1" {
		t.Fatalf("Get = %+v, %v", secret, err)
	}

	pool.row = fakeRow{err: pgx.ErrNoRows}
	if _, err := testPostgres(pool).Get(ctx, "proj-1", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get(missing) = %v, want ErrNotFound", err)
	}

	pool.row = fakeRow{err: errDriver}
	if _, err := testPostgres(pool).Get(ctx, "proj-1", "db-password"); !errors.Is(err, errDriver) {
		t.Fatalf("Get error = %v, want wrapped driver error", err)
	}
}

func TestDeleteWrapsDriverErrors(t *testing.T) {
	ctx := context.Background()
	if err := testPostgres(&fakePool{}).Delete(ctx, "proj-1", "db-password"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := testPostgres(&fakePool{execErr: errDriver}).Delete(ctx, "proj-1", "db-password"); !errors.Is(err, errDriver) {
		t.Fatalf("Delete error = %v, want wrapped driver error", err)
	}
}

func TestListScansAndWrapsErrors(t *testing.T) {
	ctx := context.Background()
	rows := &fakeRows{values: [][]any{
		{"secret-1", "proj-1", "one", "value", "v1", "opaque", sampleTime, sampleTime, sampleTime},
		{"secret-2", "proj-1", "two", "value", "v2", "opaque", sampleTime, sampleTime, sampleTime},
	}}
	secrets, err := testPostgres(&fakePool{rows: rows}).List(ctx, "proj-1")
	if err != nil || len(secrets) != 2 || secrets[1].Version != "v2" {
		t.Fatalf("List = %+v, %v", secrets, err)
	}
	if !rows.closed {
		t.Fatal("rows must be closed after listing")
	}

	if _, err := testPostgres(&fakePool{queryErr: errDriver}).List(ctx, ""); !errors.Is(err, errDriver) {
		t.Fatalf("List query error = %v", err)
	}
	if _, err := testPostgres(&fakePool{rows: &fakeRows{values: [][]any{{"secret-1"}}}}).List(ctx, "proj-1"); err == nil {
		t.Fatal("List must fail when a row cannot be scanned")
	}
	if _, err := testPostgres(&fakePool{rows: &fakeRows{err: errDriver}}).List(ctx, "proj-1"); !errors.Is(err, errDriver) {
		t.Fatalf("List iteration error = %v, want wrapped driver error", err)
	}
}

func TestRecordRotationStampsTheRow(t *testing.T) {
	ctx := context.Background()
	rotation := Rotation{ProjectID: "proj-1", Name: "db-password", Version: "v2", At: sampleTime}

	pool := &fakePool{execTag: pgconn.NewCommandTag("UPDATE 1")}
	if err := testPostgres(pool).RecordRotation(ctx, rotation); err != nil {
		t.Fatalf("RecordRotation: %v", err)
	}

	if err := testPostgres(&fakePool{execTag: pgconn.NewCommandTag("UPDATE 1")}).RecordRotation(ctx, Rotation{
		ProjectID: "proj-1", Name: "db-password", Version: "v2",
	}); err != nil {
		t.Fatalf("RecordRotation without timestamp: %v", err)
	}

	if err := testPostgres(&fakePool{execErr: errDriver}).RecordRotation(ctx, rotation); !errors.Is(err, errDriver) {
		t.Fatalf("RecordRotation error = %v, want wrapped driver error", err)
	}

	if err := testPostgres(&fakePool{execTag: pgconn.NewCommandTag("UPDATE 0")}).RecordRotation(ctx, rotation); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RecordRotation(missing row) = %v, want ErrNotFound", err)
	}
}
