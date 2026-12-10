// Package accounts manages billing accounts: the resource
// orion.io/billing.account with its create and delete operations.
package accounts

import (
	"context"
	"fmt"
	"time"

	"github.com/horizon/orion/plugins/billing"
	"github.com/horizon/orion/plugins/billing/ledger"
	"github.com/horizon/orion/plugins/billing/store"
)

// Service creates and deletes billing accounts.
type Service struct {
	st   store.Store
	book *ledger.Book
	now  func() time.Time
}

// New returns an account service backed by st.
func New(st store.Store, book *ledger.Book, now func() time.Time) *Service {
	return &Service{st: st, book: book, now: now}
}

// Create opens an account for the project with an initial credit balance of
// zero and records the opening credit marker in the ledger.
func (s *Service) Create(ctx context.Context, projectID, name string) (store.Account, error) {
	if projectID == "" {
		return store.Account{}, fmt.Errorf("projectId is required")
	}
	if name == "" {
		return store.Account{}, fmt.Errorf("name is required")
	}
	account := store.Account{
		ID:            billing.NewID("billing-"),
		ProjectID:     projectID,
		Name:          name,
		CreditBalance: 0,
		CreatedAt:     s.now().UTC(),
	}
	if err := s.st.CreateAccount(ctx, account); err != nil {
		return store.Account{}, fmt.Errorf("create account: %w", err)
	}
	if _, err := s.book.Record(ctx, account.ID, store.LedgerCredit, 0, "account-open"); err != nil {
		return store.Account{}, fmt.Errorf("record opening ledger entry: %w", err)
	}
	return account, nil
}

// Delete removes an account. Deleting a missing account succeeds, so the
// operation is idempotent.
func (s *Service) Delete(ctx context.Context, accountID string) error {
	if accountID == "" {
		return fmt.Errorf("resourceId is required")
	}
	if err := s.st.DeleteAccount(ctx, accountID); err != nil {
		return fmt.Errorf("delete account: %w", err)
	}
	return nil
}

// Get returns one account or store.ErrNotFound.
func (s *Service) Get(ctx context.Context, accountID string) (store.Account, error) {
	return s.st.GetAccount(ctx, accountID)
}

// List returns the accounts of a project, or every account when projectID is
// empty.
func (s *Service) List(ctx context.Context, projectID string) ([]store.Account, error) {
	return s.st.ListAccounts(ctx, projectID)
}

// ForProject returns the first account of a project. Billing v1 keeps a
// single account per project; ok is false when the project has none.
func (s *Service) ForProject(ctx context.Context, projectID string) (store.Account, bool, error) {
	accounts, err := s.st.ListAccounts(ctx, projectID)
	if err != nil {
		return store.Account{}, false, err
	}
	if len(accounts) == 0 {
		return store.Account{}, false, nil
	}
	return accounts[0], true, nil
}
