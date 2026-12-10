package metering

import (
	"context"
	"log"
	"os"
	"testing"
	"time"

	"github.com/horizon/orion/plugins/billing/accounts"
	"github.com/horizon/orion/plugins/billing/ledger"
	"github.com/horizon/orion/plugins/billing/pricing"
	"github.com/horizon/orion/plugins/billing/store"
)

func newRecorder(t *testing.T) (*Recorder, *store.Memory) {
	t.Helper()
	memory := store.NewMemory()
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	now := func() time.Time { at = at.Add(time.Second); return at }
	book := ledger.New(memory, now)
	logger := log.New(os.Stderr, "billing-test: ", 0)
	return New(memory, pricing.Default(), book, now, logger), memory
}

func createAccount(t *testing.T, memory *store.Memory, projectID string) {
	t.Helper()
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	service := accounts.New(memory, ledger.New(memory, func() time.Time { return at }), func() time.Time { return at })
	if _, err := service.Create(context.Background(), projectID, "demo"); err != nil {
		t.Fatalf("create account: %v", err)
	}
}

func TestRecordUsagePricesAndDebitsLedger(t *testing.T) {
	ctx := context.Background()
	recorder, memory := newRecorder(t)
	createAccount(t, memory, "proj-1")

	usage, err := recorder.Record(ctx, Input{
		ProjectID: "proj-1",
		Metric:    "compute.instance.hour",
		Quantity:  10,
		Unit:      "hour",
		Period:    "2026-12",
	})
	if err != nil {
		t.Fatalf("Record: %v", err)
	}
	if usage.Cost != 0.5 {
		t.Fatalf("cost = %v, want 0.5 (10 x 0.05)", usage.Cost)
	}
	if usage.ID == "" || usage.Period != "2026-12" {
		t.Fatalf("usage = %+v", usage)
	}

	stored, err := memory.ListUsage(ctx, "proj-1", "2026-12")
	if err != nil || len(stored) != 1 {
		t.Fatalf("stored usage = %d, %v, want 1", len(stored), err)
	}

	entries, err := memory.ListLedger(ctx, "proj-1", "2026-12")
	if err != nil {
		t.Fatalf("ListLedger: %v", err)
	}
	debits := make([]store.LedgerEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.Kind == store.LedgerDebit {
			debits = append(debits, entry)
		}
	}
	if len(debits) != 1 {
		t.Fatalf("ledger debits = %d, want 1", len(debits))
	}
	if debits[0].Amount != 0.5 {
		t.Fatalf("ledger debit = %v, want 0.5", debits[0].Amount)
	}
	if debits[0].Ref != usage.ID {
		t.Fatalf("ledger debit ref = %q, want %q", debits[0].Ref, usage.ID)
	}
}

func TestRecordUsageWithUnknownMetricStillSucceeds(t *testing.T) {
	ctx := context.Background()
	recorder, memory := newRecorder(t)
	createAccount(t, memory, "proj-1")

	usage, err := recorder.Record(ctx, Input{
		ProjectID: "proj-1",
		Metric:    "custom.unpriced",
		Quantity:  4,
		Period:    "2026-12",
	})
	if err != nil {
		t.Fatalf("Record with unknown metric: %v", err)
	}
	if usage.Cost != 0 {
		t.Fatalf("cost = %v, want 0", usage.Cost)
	}
	stored, err := memory.ListUsage(ctx, "proj-1", "2026-12")
	if err != nil || len(stored) != 1 {
		t.Fatalf("stored usage = %d, %v, want 1", len(stored), err)
	}
}

func TestRecordUsageValidatesInput(t *testing.T) {
	ctx := context.Background()
	recorder, _ := newRecorder(t)

	cases := []Input{
		{ProjectID: "", Metric: "m", Quantity: 1},
		{ProjectID: "p", Metric: "", Quantity: 1},
		{ProjectID: "p", Metric: "m", Quantity: 0},
		{ProjectID: "p", Metric: "m", Quantity: -2},
		{ProjectID: "p", Metric: "m", Quantity: 1, Period: "2026"},
	}
	for _, input := range cases {
		if _, err := recorder.Record(ctx, input); err == nil {
			t.Errorf("Record(%+v) should fail", input)
		}
	}
}

func TestRecordUsageDefaultsPeriodAndUnit(t *testing.T) {
	ctx := context.Background()
	recorder, memory := newRecorder(t)
	createAccount(t, memory, "proj-1")

	usage, err := recorder.Record(ctx, Input{ProjectID: "proj-1", Metric: "network.egress.gb", Quantity: 2})
	if err != nil {
		t.Fatalf("Record: %v", err)
	}
	if usage.Period != "2026-12" {
		t.Fatalf("period = %q, want 2026-12", usage.Period)
	}
	if usage.Unit != "unit" {
		t.Fatalf("unit = %q, want unit", usage.Unit)
	}
	if usage.Cost != 0.02 {
		t.Fatalf("cost = %v, want 0.02", usage.Cost)
	}
}
