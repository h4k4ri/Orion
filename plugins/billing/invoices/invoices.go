// Package invoices issues and reads invoices for a project billing period. It
// implements issueInvoice and getInvoice of orion.io/billing.invoice.
package invoices

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/horizon/orion/plugins/billing"
	"github.com/horizon/orion/plugins/billing/ledger"
	"github.com/horizon/orion/plugins/billing/pricing"
	"github.com/horizon/orion/plugins/billing/store"
)

// StatusIssued is the only status a v1 invoice can carry.
const StatusIssued = "ISSUED"

// ErrAlreadyIssued is returned when a project already has an invoice for the
// requested billing period, so usage is never billed twice.
var ErrAlreadyIssued = errors.New("invoice already issued for this period")

// Service issues and reads invoices.
type Service struct {
	st   store.Store
	book *ledger.Book
	now  func() time.Time
	log  *log.Logger
}

// New returns an invoice service backed by st.
func New(st store.Store, book *ledger.Book, now func() time.Time, logger *log.Logger) *Service {
	if logger == nil {
		logger = log.Default()
	}
	return &Service{st: st, book: book, now: now, log: logger}
}

// Issue totals the usage recorded for a project in a billing period, stores
// an invoice for it and debits the total from the account of the project when
// one exists.
func (s *Service) Issue(ctx context.Context, projectID, period string) (store.Invoice, error) {
	if projectID == "" {
		return store.Invoice{}, fmt.Errorf("projectId is required")
	}
	if !billing.ValidPeriod(period) {
		return store.Invoice{}, fmt.Errorf("invalid period %q: want YYYY-MM", period)
	}
	if _, err := s.st.GetInvoiceForPeriod(ctx, projectID, period); err == nil {
		return store.Invoice{}, ErrAlreadyIssued
	} else if !errors.Is(err, store.ErrNotFound) {
		return store.Invoice{}, fmt.Errorf("lookup existing invoice: %w", err)
	}

	usage, err := s.st.ListUsage(ctx, projectID, period)
	if err != nil {
		return store.Invoice{}, fmt.Errorf("list usage: %w", err)
	}
	total := 0.0
	for _, sample := range usage {
		total += sample.Cost
	}
	invoice := store.Invoice{
		ID:        billing.NewID("inv-" + period + "-"),
		ProjectID: projectID,
		Period:    period,
		Total:     pricing.Round(total),
		Status:    StatusIssued,
		CreatedAt: s.now().UTC(),
	}
	if err := s.st.InsertInvoice(ctx, invoice); err != nil {
		return store.Invoice{}, fmt.Errorf("insert invoice: %w", err)
	}

	accounts, err := s.st.ListAccounts(ctx, projectID)
	if err != nil {
		return store.Invoice{}, fmt.Errorf("list accounts: %w", err)
	}
	if len(accounts) == 0 {
		s.log.Printf("billing: project %s has no billing account, invoice %s not debited", projectID, invoice.ID)
		return invoice, nil
	}
	if _, err := s.book.Record(ctx, accounts[0].ID, store.LedgerDebit, invoice.Total, invoice.ID); err != nil {
		return store.Invoice{}, fmt.Errorf("record ledger debit: %w", err)
	}
	return invoice, nil
}

// Get returns one invoice or store.ErrNotFound.
func (s *Service) Get(ctx context.Context, invoiceID string) (store.Invoice, error) {
	if invoiceID == "" {
		return store.Invoice{}, fmt.Errorf("invoiceId is required")
	}
	return s.st.GetInvoice(ctx, invoiceID)
}
