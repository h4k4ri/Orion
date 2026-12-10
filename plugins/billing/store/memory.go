package store

import (
	"context"
	"sort"
	"sync"
)

// Memory is an in-memory Store used by tests and by plugins running without
// a database. It keeps insertion order so results are deterministic.
type Memory struct {
	mu       sync.RWMutex
	accounts map[string]Account
	usage    []Usage
	invoices map[string]Invoice
	ledger   []LedgerEntry
	closed   bool
}

// NewMemory returns an empty in-memory store.
func NewMemory() *Memory {
	return &Memory{
		accounts: make(map[string]Account),
		invoices: make(map[string]Invoice),
	}
}

var _ Store = (*Memory)(nil)

// Close marks the store closed. Memory holds no external resource, so this
// never fails.
func (m *Memory) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return nil
}

func (m *Memory) CreateAccount(_ context.Context, account Account) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.accounts[account.ID]; exists {
		return ErrDuplicate
	}
	m.accounts[account.ID] = account
	return nil
}

func (m *Memory) GetAccount(_ context.Context, id string) (Account, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	account, exists := m.accounts[id]
	if !exists {
		return Account{}, ErrNotFound
	}
	return account, nil
}

func (m *Memory) DeleteAccount(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.accounts, id)
	return nil
}

func (m *Memory) ListAccounts(_ context.Context, projectID string) ([]Account, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]Account, 0, len(m.accounts))
	for _, account := range m.accounts {
		if projectID == "" || account.ProjectID == projectID {
			result = append(result, account)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if !result[i].CreatedAt.Equal(result[j].CreatedAt) {
			return result[i].CreatedAt.Before(result[j].CreatedAt)
		}
		return result[i].ID < result[j].ID
	})
	return result, nil
}

func (m *Memory) InsertUsage(_ context.Context, usage Usage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usage = append(m.usage, usage)
	return nil
}

func (m *Memory) ListUsage(_ context.Context, projectID, period string) ([]Usage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]Usage, 0, len(m.usage))
	for _, usage := range m.usage {
		if usage.ProjectID == projectID && usage.Period == period {
			result = append(result, usage)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if !result[i].CreatedAt.Equal(result[j].CreatedAt) {
			return result[i].CreatedAt.Before(result[j].CreatedAt)
		}
		return result[i].ID < result[j].ID
	})
	return result, nil
}

func (m *Memory) InsertInvoice(_ context.Context, invoice Invoice) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.invoices[invoice.ID]; exists {
		return ErrDuplicate
	}
	m.invoices[invoice.ID] = invoice
	return nil
}

func (m *Memory) GetInvoice(_ context.Context, id string) (Invoice, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	invoice, exists := m.invoices[id]
	if !exists {
		return Invoice{}, ErrNotFound
	}
	return invoice, nil
}

func (m *Memory) GetInvoiceForPeriod(_ context.Context, projectID, period string) (Invoice, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, invoice := range m.invoices {
		if invoice.ProjectID == projectID && invoice.Period == period {
			return invoice, nil
		}
	}
	return Invoice{}, ErrNotFound
}

func (m *Memory) AppendLedger(_ context.Context, entry LedgerEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ledger = append(m.ledger, entry)
	return nil
}

func (m *Memory) ListLedger(_ context.Context, projectID, period string) ([]LedgerEntry, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	accountOf := make(map[string]string, len(m.accounts))
	for _, account := range m.accounts {
		accountOf[account.ID] = account.ProjectID
	}
	result := make([]LedgerEntry, 0, len(m.ledger))
	for _, entry := range m.ledger {
		if accountOf[entry.AccountID] != projectID {
			continue
		}
		if PeriodOf(entry.Timestamp) != period {
			continue
		}
		result = append(result, entry)
	}
	sort.Slice(result, func(i, j int) bool {
		if !result[i].Timestamp.Equal(result[j].Timestamp) {
			return result[i].Timestamp.Before(result[j].Timestamp)
		}
		return result[i].ID < result[j].ID
	})
	return result, nil
}
