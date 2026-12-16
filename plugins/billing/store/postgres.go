package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SchemaDDL creates the billing tables. It runs on startup with
// CREATE TABLE IF NOT EXISTS so an existing database is never migrated or
// rewritten; the billing plugin owns these tables only.
const SchemaDDL = `
CREATE TABLE IF NOT EXISTS billing_accounts (
	id              TEXT PRIMARY KEY,
	project_id      TEXT NOT NULL,
	name            TEXT NOT NULL,
	credit_balance  DOUBLE PRECISION NOT NULL DEFAULT 0,
	created_at      TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS billing_usage (
	id         TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	metric     TEXT NOT NULL,
	quantity   DOUBLE PRECISION NOT NULL,
	unit       TEXT NOT NULL,
	period     TEXT NOT NULL,
	cost       DOUBLE PRECISION NOT NULL,
	ref        TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS billing_usage_project_period_idx
	ON billing_usage (project_id, period);

CREATE TABLE IF NOT EXISTS billing_invoices (
	id         TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	period     TEXT NOT NULL,
	total      DOUBLE PRECISION NOT NULL,
	status     TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS billing_invoices_project_period_idx
	ON billing_invoices (project_id, period);

CREATE TABLE IF NOT EXISTS billing_ledger (
	id         TEXT PRIMARY KEY,
	account_id TEXT NOT NULL,
	kind       TEXT NOT NULL,
	amount     DOUBLE PRECISION NOT NULL,
	ref        TEXT NOT NULL DEFAULT '',
	ts         TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS billing_ledger_account_ts_idx
	ON billing_ledger (account_id, ts);
`

type pgxPool interface {
	Close()
	Ping(ctx context.Context) error
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Postgres stores billing data in PostgreSQL through pgx. The schema is
// applied on open, before the store is handed to the plugin.
type Postgres struct {
	pool pgxPool
}

var _ Store = (*Postgres)(nil)

// NewPostgres connects to dsn, applies SchemaDDL and returns a ready store.
func NewPostgres(ctx context.Context, dsn string) (*Postgres, error) {
	if dsn == "" {
		return nil, fmt.Errorf("store: postgres dsn is required")
	}
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("store: parse database url: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("store: connect to database: %w", err)
	}
	return openPostgres(ctx, pool)
}

func openPostgres(ctx context.Context, pool pgxPool) (*Postgres, error) {
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("store: ping database: %w", err)
	}
	if _, err := pool.Exec(ctx, SchemaDDL); err != nil {
		pool.Close()
		return nil, fmt.Errorf("store: apply billing schema: %w", err)
	}
	return &Postgres{pool: pool}, nil
}

// Close releases the connection pool.
func (p *Postgres) Close() error {
	p.pool.Close()
	return nil
}

func (p *Postgres) CreateAccount(ctx context.Context, account Account) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO billing_accounts (id, project_id, name, credit_balance, created_at)
		VALUES ($1, $2, $3, $4, $5)`,
		account.ID, account.ProjectID, account.Name, account.CreditBalance, account.CreatedAt)
	if err != nil {
		return fmt.Errorf("store: create account: %w", err)
	}
	return nil
}

func (p *Postgres) GetAccount(ctx context.Context, id string) (Account, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT id, project_id, name, credit_balance, created_at
		FROM billing_accounts WHERE id = $1`, id)
	var account Account
	if err := row.Scan(&account.ID, &account.ProjectID, &account.Name, &account.CreditBalance, &account.CreatedAt); err != nil {
		if isNotFound(err) {
			return Account{}, ErrNotFound
		}
		return Account{}, fmt.Errorf("store: get account: %w", err)
	}
	return account, nil
}

func (p *Postgres) DeleteAccount(ctx context.Context, id string) error {
	// Deleting a missing account succeeds: the operation is idempotent.
	if _, err := p.pool.Exec(ctx, `DELETE FROM billing_accounts WHERE id = $1`, id); err != nil {
		return fmt.Errorf("store: delete account: %w", err)
	}
	return nil
}

func (p *Postgres) ListAccounts(ctx context.Context, projectID string) ([]Account, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id, project_id, name, credit_balance, created_at
		FROM billing_accounts
		WHERE project_id = $1 OR $1 = ''
		ORDER BY created_at, id`, projectID)
	if err != nil {
		return nil, fmt.Errorf("store: list accounts: %w", err)
	}
	defer rows.Close()

	result := []Account{}
	for rows.Next() {
		var account Account
		if err := rows.Scan(&account.ID, &account.ProjectID, &account.Name, &account.CreditBalance, &account.CreatedAt); err != nil {
			return nil, fmt.Errorf("store: scan account: %w", err)
		}
		result = append(result, account)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list accounts: %w", err)
	}
	return result, nil
}

func (p *Postgres) InsertUsage(ctx context.Context, usage Usage) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO billing_usage (id, project_id, metric, quantity, unit, period, cost, ref, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		usage.ID, usage.ProjectID, usage.Metric, usage.Quantity, usage.Unit,
		usage.Period, usage.Cost, usage.Ref, usage.CreatedAt)
	if err != nil {
		return fmt.Errorf("store: insert usage: %w", err)
	}
	return nil
}

func (p *Postgres) ListUsage(ctx context.Context, projectID, period string) ([]Usage, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id, project_id, metric, quantity, unit, period, cost, ref, created_at
		FROM billing_usage
		WHERE project_id = $1 AND period = $2
		ORDER BY created_at, id`, projectID, period)
	if err != nil {
		return nil, fmt.Errorf("store: list usage: %w", err)
	}
	defer rows.Close()

	result := []Usage{}
	for rows.Next() {
		var usage Usage
		if err := rows.Scan(&usage.ID, &usage.ProjectID, &usage.Metric, &usage.Quantity, &usage.Unit,
			&usage.Period, &usage.Cost, &usage.Ref, &usage.CreatedAt); err != nil {
			return nil, fmt.Errorf("store: scan usage: %w", err)
		}
		result = append(result, usage)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list usage: %w", err)
	}
	return result, nil
}

func (p *Postgres) InsertInvoice(ctx context.Context, invoice Invoice) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO billing_invoices (id, project_id, period, total, status, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		invoice.ID, invoice.ProjectID, invoice.Period, invoice.Total, invoice.Status, invoice.CreatedAt)
	if err != nil {
		return fmt.Errorf("store: insert invoice: %w", err)
	}
	return nil
}

func (p *Postgres) GetInvoice(ctx context.Context, id string) (Invoice, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT id, project_id, period, total, status, created_at
		FROM billing_invoices WHERE id = $1`, id)
	invoice, err := scanInvoice(row)
	if err != nil {
		return Invoice{}, err
	}
	return invoice, nil
}

func (p *Postgres) GetInvoiceForPeriod(ctx context.Context, projectID, period string) (Invoice, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT id, project_id, period, total, status, created_at
		FROM billing_invoices
		WHERE project_id = $1 AND period = $2
		ORDER BY created_at
		LIMIT 1`, projectID, period)
	invoice, err := scanInvoice(row)
	if err != nil {
		return Invoice{}, err
	}
	return invoice, nil
}

func (p *Postgres) AppendLedger(ctx context.Context, entry LedgerEntry) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO billing_ledger (id, account_id, kind, amount, ref, ts)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		entry.ID, entry.AccountID, entry.Kind, entry.Amount, entry.Ref, entry.Timestamp)
	if err != nil {
		return fmt.Errorf("store: append ledger entry: %w", err)
	}
	return nil
}

func (p *Postgres) ListLedger(ctx context.Context, projectID, period string) ([]LedgerEntry, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT l.id, l.account_id, l.kind, l.amount, l.ref, l.ts
		FROM billing_ledger l
		JOIN billing_accounts a ON a.id = l.account_id
		WHERE a.project_id = $1 AND to_char(l.ts AT TIME ZONE 'UTC', 'YYYY-MM') = $2
		ORDER BY l.ts, l.id`, projectID, period)
	if err != nil {
		return nil, fmt.Errorf("store: list ledger: %w", err)
	}
	defer rows.Close()

	result := []LedgerEntry{}
	for rows.Next() {
		var entry LedgerEntry
		if err := rows.Scan(&entry.ID, &entry.AccountID, &entry.Kind, &entry.Amount, &entry.Ref, &entry.Timestamp); err != nil {
			return nil, fmt.Errorf("store: scan ledger entry: %w", err)
		}
		result = append(result, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list ledger: %w", err)
	}
	return result, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanInvoice(row rowScanner) (Invoice, error) {
	var invoice Invoice
	if err := row.Scan(&invoice.ID, &invoice.ProjectID, &invoice.Period, &invoice.Total, &invoice.Status, &invoice.CreatedAt); err != nil {
		if isNotFound(err) {
			return Invoice{}, ErrNotFound
		}
		return Invoice{}, fmt.Errorf("store: get invoice: %w", err)
	}
	return invoice, nil
}

func isNotFound(err error) bool {
	return errors.Is(err, pgx.ErrNoRows)
}
