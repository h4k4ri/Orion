package invoices

import (
	"context"
	"errors"
	"log"
	"os"
	"testing"
	"time"

	"github.com/horizon/orion/plugins/billing/accounts"
	"github.com/horizon/orion/plugins/billing/ledger"
	"github.com/horizon/orion/plugins/billing/metering"
	"github.com/horizon/orion/plugins/billing/pricing"
	"github.com/horizon/orion/plugins/billing/store"
)

func newService(t *testing.T) (*Service, *store.Memory, *metering.Recorder) {
	t.Helper()
	memory := store.NewMemory()
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	now := func() time.Time { at = at.Add(time.Second); return at }
	book := ledger.New(memory, now)
	logger := log.New(os.Stderr, "billing-test: ", 0)
	accountSvc := accounts.New(memory, book, now)
	if _, err := accountSvc.Create(context.Background(), "proj-1", "demo"); err != nil {
		t.Fatalf("create account: %v", err)
	}
	recorder := metering.New(memory, pricing.Default(), book, now, logger)
	return New(memory, book, now, logger), memory, recorder
}

func record(t *testing.T, recorder *metering.Recorder, metric string, quantity float64, period string) store.Usage {
	t.Helper()
	usage, err := recorder.Record(context.Background(), metering.Input{
		ProjectID: "proj-1",
		Metric:    metric,
		Quantity:  quantity,
		Period:    period,
	})
	if err != nil {
		t.Fatalf("record usage: %v", err)
	}
	return usage
}

func TestIssueInvoiceMatchesRecordedUsage(t *testing.T) {
	ctx := context.Background()
	service, memory, recorder := newService(t)

	record(t, recorder, "compute.instance.hour", 10, "2026-12")   // 0.50
	record(t, recorder, "storage.volume.gb.month", 20, "2026-12") // 2.00
	record(t, recorder, "compute.instance.hour", 100, "2026-11")  // other period

	invoice, err := service.Issue(ctx, "proj-1", "2026-12")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if invoice.Total != 2.5 {
		t.Fatalf("invoice total = %v, want 2.5", invoice.Total)
	}
	if invoice.Status != StatusIssued {
		t.Fatalf("status = %q, want %q", invoice.Status, StatusIssued)
	}
	if invoice.Period != "2026-12" {
		t.Fatalf("period = %q, want 2026-12", invoice.Period)
	}
	if len(invoice.ID) <= len("inv-2026-12-") || invoice.ID[:len("inv-2026-12-")] != "inv-2026-12-" {
		t.Fatalf("invoice id %q does not use the inv-<period>- prefix", invoice.ID)
	}

	got, err := service.Get(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Total != invoice.Total || got.Status != invoice.Status {
		t.Fatalf("Get = %+v, want %+v", got, invoice)
	}

	// The issued invoice debits the account of the project.
	entries, err := memory.ListLedger(ctx, "proj-1", "2026-12")
	if err != nil {
		t.Fatalf("ListLedger: %v", err)
	}
	var debit *store.LedgerEntry
	for i := range entries {
		if entries[i].Kind == store.LedgerDebit && entries[i].Ref == invoice.ID {
			debit = &entries[i]
		}
	}
	if debit == nil {
		t.Fatalf("invoice ledger debit not found in %+v", entries)
	}
	if debit.Amount != 2.5 {
		t.Fatalf("ledger debit = %v, want 2.5", debit.Amount)
	}
}

func TestIssueInvoiceIsIdempotentPerPeriod(t *testing.T) {
	ctx := context.Background()
	service, _, recorder := newService(t)
	record(t, recorder, "compute.instance.hour", 10, "2026-12")

	if _, err := service.Issue(ctx, "proj-1", "2026-12"); err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if _, err := service.Issue(ctx, "proj-1", "2026-12"); !errors.Is(err, ErrAlreadyIssued) {
		t.Fatalf("second Issue = %v, want ErrAlreadyIssued", err)
	}
}

func TestIssueInvoiceValidatesInput(t *testing.T) {
	ctx := context.Background()
	service, _, _ := newService(t)

	if _, err := service.Issue(ctx, "", "2026-12"); err == nil {
		t.Error("Issue without projectId should fail")
	}
	if _, err := service.Issue(ctx, "proj-1", "2026/12"); err == nil {
		t.Error("Issue with a malformed period should fail")
	}
}

func TestGetMissingInvoiceReturnsNotFound(t *testing.T) {
	ctx := context.Background()
	service, _, _ := newService(t)
	if _, err := service.Get(ctx, "inv-missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get(missing) = %v, want ErrNotFound", err)
	}
	if _, err := service.Get(ctx, ""); err == nil {
		t.Error("Get without invoiceId should fail")
	}
}
