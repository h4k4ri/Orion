package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestMemoryAccountLifecycle(t *testing.T) {
	ctx := context.Background()
	memory := NewMemory()

	account := Account{ID: "billing-1", ProjectID: "proj-1", Name: "demo", CreatedAt: time.Unix(100, 0).UTC()}
	if err := memory.CreateAccount(ctx, account); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if err := memory.CreateAccount(ctx, account); err != ErrDuplicate {
		t.Fatalf("duplicate CreateAccount = %v, want ErrDuplicate", err)
	}
	got, err := memory.GetAccount(ctx, account.ID)
	if err != nil || got.ProjectID != "proj-1" {
		t.Fatalf("GetAccount = %+v, %v", got, err)
	}
	if _, err := memory.GetAccount(ctx, "missing"); err != ErrNotFound {
		t.Fatalf("GetAccount(missing) = %v, want ErrNotFound", err)
	}
	listed, err := memory.ListAccounts(ctx, "proj-1")
	if err != nil || len(listed) != 1 {
		t.Fatalf("ListAccounts = %v, %v", listed, err)
	}
	if err := memory.DeleteAccount(ctx, account.ID); err != nil {
		t.Fatalf("DeleteAccount: %v", err)
	}
	// Deleting again succeeds: the operation is idempotent.
	if err := memory.DeleteAccount(ctx, account.ID); err != nil {
		t.Fatalf("second DeleteAccount: %v", err)
	}
	if listed, err := memory.ListAccounts(ctx, "proj-1"); err != nil || len(listed) != 0 {
		t.Fatalf("ListAccounts after delete = %v, %v", listed, err)
	}
}

func TestMemoryUsageInvoiceAndLedgerQueries(t *testing.T) {
	ctx := context.Background()
	memory := NewMemory()
	period := "2026-12"
	at := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	if err := memory.CreateAccount(ctx, Account{ID: "billing-1", ProjectID: "proj-1", CreatedAt: at}); err != nil {
		t.Fatal(err)
	}
	if err := memory.InsertUsage(ctx, Usage{ID: "usage-1", ProjectID: "proj-1", Metric: "m", Period: period, Cost: 1.5, CreatedAt: at}); err != nil {
		t.Fatal(err)
	}
	if err := memory.InsertUsage(ctx, Usage{ID: "usage-2", ProjectID: "proj-1", Metric: "m", Period: "2026-11", Cost: 9, CreatedAt: at}); err != nil {
		t.Fatal(err)
	}
	usage, err := memory.ListUsage(ctx, "proj-1", period)
	if err != nil || len(usage) != 1 || usage[0].ID != "usage-1" {
		t.Fatalf("ListUsage = %+v, %v", usage, err)
	}

	if err := memory.InsertInvoice(ctx, Invoice{ID: "inv-1", ProjectID: "proj-1", Period: period, Total: 1.5, Status: "ISSUED", CreatedAt: at}); err != nil {
		t.Fatal(err)
	}
	if invoice, err := memory.GetInvoice(ctx, "inv-1"); err != nil || invoice.Total != 1.5 {
		t.Fatalf("GetInvoice = %+v, %v", invoice, err)
	}
	if _, err := memory.GetInvoice(ctx, "inv-missing"); err != ErrNotFound {
		t.Fatalf("GetInvoice(missing) = %v, want ErrNotFound", err)
	}
	if invoice, err := memory.GetInvoiceForPeriod(ctx, "proj-1", period); err != nil || invoice.ID != "inv-1" {
		t.Fatalf("GetInvoiceForPeriod = %+v, %v", invoice, err)
	}
	if _, err := memory.GetInvoiceForPeriod(ctx, "proj-1", "2027-01"); err != ErrNotFound {
		t.Fatalf("GetInvoiceForPeriod(empty) = %v, want ErrNotFound", err)
	}

	if err := memory.AppendLedger(ctx, LedgerEntry{ID: "led-1", AccountID: "billing-1", Kind: LedgerDebit, Amount: 1.5, Ref: "usage-1", Timestamp: at}); err != nil {
		t.Fatal(err)
	}
	entries, err := memory.ListLedger(ctx, "proj-1", period)
	if err != nil || len(entries) != 1 || entries[0].Amount != 1.5 {
		t.Fatalf("ListLedger = %+v, %v", entries, err)
	}
	if entries, err := memory.ListLedger(ctx, "proj-2", period); err != nil || len(entries) != 0 {
		t.Fatalf("ListLedger(other project) = %+v, %v", entries, err)
	}
}

// TestSchemaDeclaresBillingTables keeps the PostgreSQL DDL in sync with the
// tables the store writes to. It needs no database.
func TestSchemaDeclaresBillingTables(t *testing.T) {
	for _, table := range []string{"billing_accounts", "billing_usage", "billing_invoices", "billing_ledger"} {
		if !strings.Contains(SchemaDDL, "CREATE TABLE IF NOT EXISTS "+table+" ") {
			t.Errorf("SchemaDDL does not create %s", table)
		}
	}
	if _, err := NewPostgres(context.Background(), ""); err == nil {
		t.Error("NewPostgres with empty dsn should fail")
	}
}
