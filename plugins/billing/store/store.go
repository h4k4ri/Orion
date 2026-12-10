// Package store defines the persistence contract of the billing plugin and
// ships two implementations: an in-memory store used by tests and by plugins
// without a database, and a PostgreSQL store selected by
// ORION_BILLING_DATABASE_URL.
package store

import (
	"context"
	"errors"
	"time"
)

// ErrNotFound is returned when the requested entity does not exist.
var ErrNotFound = errors.New("store: not found")

// ErrDuplicate is returned when an entity with the same identity already
// exists and the operation is not idempotent.
var ErrDuplicate = errors.New("store: already exists")

// Account is a billing account of a project.
type Account struct {
	ID            string
	ProjectID     string
	Name          string
	CreditBalance float64
	CreatedAt     time.Time
}

// Usage is one recorded usage sample.
type Usage struct {
	ID        string
	ProjectID string
	Metric    string
	Quantity  float64
	Unit      string
	Period    string // YYYY-MM
	Cost      float64
	Ref       string // originating request or event id
	CreatedAt time.Time
}

// Invoice is an issued invoice for a project and billing period.
type Invoice struct {
	ID        string
	ProjectID string
	Period    string // YYYY-MM
	Total     float64
	Status    string
	CreatedAt time.Time
}

// Ledger entry kinds. The ledger is append-only: entries are never updated
// or deleted, corrections are new entries.
const (
	LedgerDebit  = "debit"
	LedgerCredit = "credit"
)

// LedgerEntry is a single movement in the append-only ledger.
type LedgerEntry struct {
	ID        string
	AccountID string
	Kind      string // LedgerDebit or LedgerCredit
	Amount    float64
	Ref       string // usage or invoice that caused the movement
	Timestamp time.Time
}

// PeriodLayout is the billing period format used by every billing contract.
const PeriodLayout = "2006-01"

// PeriodOf renders a timestamp as its YYYY-MM billing period.
func PeriodOf(t time.Time) string {
	return t.UTC().Format(PeriodLayout)
}

// Store is the persistence contract of the billing plugin. Every method is
// safe for concurrent use.
type Store interface {
	// Close releases the underlying resources.
	Close() error

	CreateAccount(ctx context.Context, account Account) error
	GetAccount(ctx context.Context, id string) (Account, error)
	// DeleteAccount is idempotent: deleting a missing account succeeds.
	DeleteAccount(ctx context.Context, id string) error
	// ListAccounts returns the accounts of a project, or every account when
	// projectID is empty, ordered by creation time.
	ListAccounts(ctx context.Context, projectID string) ([]Account, error)

	InsertUsage(ctx context.Context, usage Usage) error
	// ListUsage returns the usage samples of a project in a billing period.
	ListUsage(ctx context.Context, projectID, period string) ([]Usage, error)

	InsertInvoice(ctx context.Context, invoice Invoice) error
	GetInvoice(ctx context.Context, id string) (Invoice, error)
	// GetInvoiceForPeriod returns the invoice already issued for a project
	// and period, or ErrNotFound when none exists.
	GetInvoiceForPeriod(ctx context.Context, projectID, period string) (Invoice, error)

	AppendLedger(ctx context.Context, entry LedgerEntry) error
	// ListLedger returns the movements of a project in a billing period,
	// ordered by timestamp.
	ListLedger(ctx context.Context, projectID, period string) ([]LedgerEntry, error)
}
