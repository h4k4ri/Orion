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

type fakePool struct {
	pingErr  error
	execErr  error
	queryErr error
	rows     pgx.Rows
	row      pgx.Row
	closed   bool
}

func (f *fakePool) Close() { f.closed = true }

func (f *fakePool) Ping(context.Context) error { return f.pingErr }

func (f *fakePool) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	if f.execErr != nil {
		return pgconn.CommandTag{}, f.execErr
	}
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}

func (f *fakePool) Query(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	return f.rows, nil
}

func (f *fakePool) QueryRow(_ context.Context, _ string, _ ...any) pgx.Row { return f.row }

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
		case *float64:
			value, ok := values[i].(float64)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not float64", i, values[i])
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

var sampleTime = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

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

func TestCreateAccountExecutesInsert(t *testing.T) {
	pool := &fakePool{}
	account := Account{ID: "billing-1", ProjectID: "proj-1", Name: "demo", CreatedAt: sampleTime}
	if err := testPostgres(pool).CreateAccount(context.Background(), account); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	pool.execErr = errDriver
	if err := testPostgres(pool).CreateAccount(context.Background(), account); !errors.Is(err, errDriver) {
		t.Fatalf("CreateAccount error = %v, want wrapped driver error", err)
	}
}

func TestGetAccountMapsRowsAndErrors(t *testing.T) {
	ctx := context.Background()
	pool := &fakePool{row: fakeRow{values: []any{"billing-1", "proj-1", "demo", 1.5, sampleTime}}}
	account, err := testPostgres(pool).GetAccount(ctx, "billing-1")
	if err != nil {
		t.Fatalf("GetAccount: %v", err)
	}
	if account.ID != "billing-1" || account.ProjectID != "proj-1" || account.Name != "demo" || account.CreditBalance != 1.5 {
		t.Fatalf("account = %+v", account)
	}

	pool.row = fakeRow{err: pgx.ErrNoRows}
	if _, err := testPostgres(pool).GetAccount(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetAccount(missing) = %v, want ErrNotFound", err)
	}

	pool.row = fakeRow{err: errDriver}
	if _, err := testPostgres(pool).GetAccount(ctx, "billing-1"); !errors.Is(err, errDriver) {
		t.Fatalf("GetAccount error = %v, want wrapped driver error", err)
	}
}

func TestDeleteAccountIsIdempotentAndWrapsErrors(t *testing.T) {
	ctx := context.Background()
	pool := &fakePool{}
	if err := testPostgres(pool).DeleteAccount(ctx, "billing-missing"); err != nil {
		t.Fatalf("DeleteAccount(missing): %v", err)
	}

	pool.execErr = errDriver
	if err := testPostgres(pool).DeleteAccount(ctx, "billing-1"); !errors.Is(err, errDriver) {
		t.Fatalf("DeleteAccount error = %v, want wrapped driver error", err)
	}
}

func TestListAccountsScansEveryRow(t *testing.T) {
	ctx := context.Background()
	rows := &fakeRows{values: [][]any{
		{"billing-1", "proj-1", "one", 0.0, sampleTime},
		{"billing-2", "proj-1", "two", 2.5, sampleTime},
	}}
	accounts, err := testPostgres(&fakePool{rows: rows}).ListAccounts(ctx, "proj-1")
	if err != nil || len(accounts) != 2 {
		t.Fatalf("ListAccounts = %+v, %v", accounts, err)
	}
	if accounts[1].ID != "billing-2" || accounts[1].CreditBalance != 2.5 {
		t.Fatalf("accounts[1] = %+v", accounts[1])
	}
	if !rows.closed {
		t.Fatal("rows must be closed after listing")
	}

	if _, err := testPostgres(&fakePool{queryErr: errDriver}).ListAccounts(ctx, "proj-1"); !errors.Is(err, errDriver) {
		t.Fatalf("ListAccounts query error = %v", err)
	}
	scanFailure := &fakeRows{values: [][]any{{"billing-1"}}}
	if _, err := testPostgres(&fakePool{rows: scanFailure}).ListAccounts(ctx, "proj-1"); err == nil {
		t.Fatal("ListAccounts must fail when a row cannot be scanned")
	}
	iterationFailure := &fakeRows{err: errDriver}
	if _, err := testPostgres(&fakePool{rows: iterationFailure}).ListAccounts(ctx, "proj-1"); !errors.Is(err, errDriver) {
		t.Fatalf("ListAccounts iteration error = %v, want wrapped driver error", err)
	}
}

func TestInsertUsageWritesTheSample(t *testing.T) {
	ctx := context.Background()
	pool := &fakePool{}
	usage := Usage{ID: "usage-1", ProjectID: "proj-1", Metric: "m", Quantity: 2, Unit: "unit", Period: "2026-12", Cost: 1.5, Ref: "ref", CreatedAt: sampleTime}
	if err := testPostgres(pool).InsertUsage(ctx, usage); err != nil {
		t.Fatalf("InsertUsage: %v", err)
	}

	pool.execErr = errDriver
	if err := testPostgres(pool).InsertUsage(ctx, usage); !errors.Is(err, errDriver) {
		t.Fatalf("InsertUsage error = %v, want wrapped driver error", err)
	}
}

func TestListUsageScansAndWrapsErrors(t *testing.T) {
	ctx := context.Background()
	rows := &fakeRows{values: [][]any{
		{"usage-1", "proj-1", "m", 2.0, "unit", "2026-12", 1.5, "ref", sampleTime},
	}}
	usage, err := testPostgres(&fakePool{rows: rows}).ListUsage(ctx, "proj-1", "2026-12")
	if err != nil || len(usage) != 1 || usage[0].Cost != 1.5 {
		t.Fatalf("ListUsage = %+v, %v", usage, err)
	}

	if _, err := testPostgres(&fakePool{queryErr: errDriver}).ListUsage(ctx, "proj-1", "2026-12"); !errors.Is(err, errDriver) {
		t.Fatalf("ListUsage query error = %v", err)
	}
	if _, err := testPostgres(&fakePool{rows: &fakeRows{values: [][]any{{"usage-1"}}}}).ListUsage(ctx, "proj-1", "2026-12"); err == nil {
		t.Fatal("ListUsage must fail when a row cannot be scanned")
	}
	if _, err := testPostgres(&fakePool{rows: &fakeRows{err: errDriver}}).ListUsage(ctx, "proj-1", "2026-12"); !errors.Is(err, errDriver) {
		t.Fatalf("ListUsage iteration error = %v, want wrapped driver error", err)
	}
}

func TestInsertInvoiceWritesTheInvoice(t *testing.T) {
	ctx := context.Background()
	pool := &fakePool{}
	invoice := Invoice{ID: "inv-1", ProjectID: "proj-1", Period: "2026-12", Total: 2.5, Status: "ISSUED", CreatedAt: sampleTime}
	if err := testPostgres(pool).InsertInvoice(ctx, invoice); err != nil {
		t.Fatalf("InsertInvoice: %v", err)
	}

	pool.execErr = errDriver
	if err := testPostgres(pool).InsertInvoice(ctx, invoice); !errors.Is(err, errDriver) {
		t.Fatalf("InsertInvoice error = %v, want wrapped driver error", err)
	}
}

func TestGetInvoiceAndPeriodLookup(t *testing.T) {
	ctx := context.Background()
	values := []any{"inv-1", "proj-1", "2026-12", 2.5, "ISSUED", sampleTime}

	pool := &fakePool{row: fakeRow{values: values}}
	invoice, err := testPostgres(pool).GetInvoice(ctx, "inv-1")
	if err != nil || invoice.ID != "inv-1" || invoice.Total != 2.5 {
		t.Fatalf("GetInvoice = %+v, %v", invoice, err)
	}
	if invoice, err := testPostgres(pool).GetInvoiceForPeriod(ctx, "proj-1", "2026-12"); err != nil || invoice.Status != "ISSUED" {
		t.Fatalf("GetInvoiceForPeriod = %+v, %v", invoice, err)
	}

	pool.row = fakeRow{err: pgx.ErrNoRows}
	if _, err := testPostgres(pool).GetInvoice(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetInvoice(missing) = %v, want ErrNotFound", err)
	}
	if _, err := testPostgres(pool).GetInvoiceForPeriod(ctx, "proj-1", "2027-01"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetInvoiceForPeriod(missing) = %v, want ErrNotFound", err)
	}

	pool.row = fakeRow{err: errDriver}
	if _, err := testPostgres(pool).GetInvoice(ctx, "inv-1"); !errors.Is(err, errDriver) {
		t.Fatalf("GetInvoice error = %v, want wrapped driver error", err)
	}
}

func TestAppendLedgerWritesTheEntry(t *testing.T) {
	ctx := context.Background()
	pool := &fakePool{}
	entry := LedgerEntry{ID: "led-1", AccountID: "billing-1", Kind: LedgerDebit, Amount: 2.5, Ref: "inv-1", Timestamp: sampleTime}
	if err := testPostgres(pool).AppendLedger(ctx, entry); err != nil {
		t.Fatalf("AppendLedger: %v", err)
	}

	pool.execErr = errDriver
	if err := testPostgres(pool).AppendLedger(ctx, entry); !errors.Is(err, errDriver) {
		t.Fatalf("AppendLedger error = %v, want wrapped driver error", err)
	}
}

func TestListLedgerScansAndWrapsErrors(t *testing.T) {
	ctx := context.Background()
	rows := &fakeRows{values: [][]any{
		{"led-1", "billing-1", LedgerDebit, 2.5, "inv-1", sampleTime},
		{"led-2", "billing-1", LedgerCredit, 0.0, "account-open", sampleTime},
	}}
	entries, err := testPostgres(&fakePool{rows: rows}).ListLedger(ctx, "proj-1", "2026-12")
	if err != nil || len(entries) != 2 || entries[0].Amount != 2.5 || entries[1].Kind != LedgerCredit {
		t.Fatalf("ListLedger = %+v, %v", entries, err)
	}

	if _, err := testPostgres(&fakePool{queryErr: errDriver}).ListLedger(ctx, "proj-1", "2026-12"); !errors.Is(err, errDriver) {
		t.Fatalf("ListLedger query error = %v", err)
	}
	if _, err := testPostgres(&fakePool{rows: &fakeRows{values: [][]any{{"led-1"}}}}).ListLedger(ctx, "proj-1", "2026-12"); err == nil {
		t.Fatal("ListLedger must fail when a row cannot be scanned")
	}
	if _, err := testPostgres(&fakePool{rows: &fakeRows{err: errDriver}}).ListLedger(ctx, "proj-1", "2026-12"); !errors.Is(err, errDriver) {
		t.Fatalf("ListLedger iteration error = %v, want wrapped driver error", err)
	}
}
