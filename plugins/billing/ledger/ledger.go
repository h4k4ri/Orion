package ledger

import (
	"context"
	"fmt"
	"time"

	"github.com/horizon/orion/plugins/billing"
	"github.com/horizon/orion/plugins/billing/store"
)

// Book records movements in the append-only billing ledger.
type Book struct {
	st  store.Store
	now func() time.Time
}

// New returns a ledger book backed by st.
func New(st store.Store, now func() time.Time) *Book {
	return &Book{st: st, now: now}
}

// Record appends one movement. The ledger is append-only: entries are never
// rewritten, corrections are new entries.
func (b *Book) Record(ctx context.Context, accountID string, kind string, amount float64, ref string) (store.LedgerEntry, error) {
	if accountID == "" {
		return store.LedgerEntry{}, fmt.Errorf("ledger: accountId is required")
	}
	if kind != store.LedgerDebit && kind != store.LedgerCredit {
		return store.LedgerEntry{}, fmt.Errorf("ledger: invalid kind %q", kind)
	}
	if amount < 0 {
		return store.LedgerEntry{}, fmt.Errorf("ledger: amount must not be negative")
	}
	entry := store.LedgerEntry{
		ID:        billing.NewID("led-"),
		AccountID: accountID,
		Kind:      kind,
		Amount:    amount,
		Ref:       ref,
		Timestamp: b.now().UTC(),
	}
	if err := b.st.AppendLedger(ctx, entry); err != nil {
		return store.LedgerEntry{}, fmt.Errorf("ledger: append entry: %w", err)
	}
	return entry, nil
}

// List returns the movements of a project in a billing period.
func (b *Book) List(ctx context.Context, projectID, period string) ([]store.LedgerEntry, error) {
	entries, err := b.st.ListLedger(ctx, projectID, period)
	if err != nil {
		return nil, fmt.Errorf("ledger: list entries: %w", err)
	}
	return entries, nil
}
