package reports

import (
	"context"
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

// seed records a fixed set of usage samples:
//   - 2026-12 proj-1: 10 x compute.instance.hour (0.50) + 20 x storage.volume.gb.month (2.00)
//   - 2026-11 proj-1: 100 x compute.instance.hour (5.00), must not leak
//   - 2026-12 proj-2: 1000 x compute.instance.hour (50.00), must not leak
func seed(t *testing.T) (*Service, *store.Memory) {
	t.Helper()
	memory := store.NewMemory()
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	now := func() time.Time { at = at.Add(time.Second); return at }
	book := ledger.New(memory, now)
	logger := log.New(os.Stderr, "billing-test: ", 0)
	recorder := metering.New(memory, pricing.Default(), book, now, logger)
	accountSvc := accounts.New(memory, book, now)

	ctx := context.Background()
	for _, projectID := range []string{"proj-1", "proj-2"} {
		if _, err := accountSvc.Create(ctx, projectID, projectID); err != nil {
			t.Fatalf("create account: %v", err)
		}
	}

	samples := []metering.Input{
		{ProjectID: "proj-1", Metric: "compute.instance.hour", Quantity: 10, Unit: "hour", Period: "2026-12"},
		{ProjectID: "proj-1", Metric: "storage.volume.gb.month", Quantity: 20, Unit: "gb", Period: "2026-12"},
		{ProjectID: "proj-1", Metric: "compute.instance.hour", Quantity: 100, Unit: "hour", Period: "2026-11"},
		{ProjectID: "proj-2", Metric: "compute.instance.hour", Quantity: 1000, Unit: "hour", Period: "2026-12"},
	}
	for _, sample := range samples {
		if _, err := recorder.Record(ctx, sample); err != nil {
			t.Fatalf("record usage: %v", err)
		}
	}
	return New(memory, logger), memory
}

func TestGetProjectCostsTotalsOnlyTheRequestedPeriod(t *testing.T) {
	ctx := context.Background()
	service, _ := seed(t)

	costs, err := service.GetProjectCosts(ctx, "proj-1", "2026-12")
	if err != nil {
		t.Fatalf("GetProjectCosts: %v", err)
	}
	if costs.TotalCost != 2.5 {
		t.Fatalf("totalCost = %v, want 2.5", costs.TotalCost)
	}
	if costs.Currency != Currency || costs.Period != "2026-12" || costs.ProjectID != "proj-1" {
		t.Fatalf("costs = %+v", costs)
	}

	previous, err := service.GetProjectCosts(ctx, "proj-1", "2026-11")
	if err != nil || previous.TotalCost != 5 {
		t.Fatalf("previous period = %+v, %v, want 5", previous, err)
	}
	other, err := service.GetProjectCosts(ctx, "proj-2", "2026-12")
	if err != nil || other.TotalCost != 50 {
		t.Fatalf("other project = %+v, %v, want 50", other, err)
	}
}

func TestGetCostBreakdownGroupsByMetricDeterministically(t *testing.T) {
	ctx := context.Background()
	service, _ := seed(t)

	breakdown, err := service.GetCostBreakdown(ctx, "proj-1", "2026-12", GroupByMetric)
	if err != nil {
		t.Fatalf("GetCostBreakdown: %v", err)
	}
	if len(breakdown.Entries) != 2 {
		t.Fatalf("entries = %+v, want 2 rows", breakdown.Entries)
	}
	// Sorted by label: compute.instance.hour before storage.volume.gb.month.
	if breakdown.Entries[0].Label != "compute.instance.hour" || breakdown.Entries[0].Amount != 0.5 {
		t.Fatalf("entries[0] = %+v", breakdown.Entries[0])
	}
	if breakdown.Entries[1].Label != "storage.volume.gb.month" || breakdown.Entries[1].Amount != 2 {
		t.Fatalf("entries[1] = %+v", breakdown.Entries[1])
	}
	if breakdown.TotalCost != 2.5 {
		t.Fatalf("totalCost = %v, want 2.5", breakdown.TotalCost)
	}

	// The same query must always return the same result.
	again, err := service.GetCostBreakdown(ctx, "proj-1", "2026-12", GroupByMetric)
	if err != nil || len(again.Entries) != len(breakdown.Entries) {
		t.Fatalf("second breakdown = %+v, %v", again, err)
	}
	for i := range again.Entries {
		if again.Entries[i] != breakdown.Entries[i] {
			t.Fatalf("breakdown[%d] differs: %+v vs %+v", i, again.Entries[i], breakdown.Entries[i])
		}
	}
}

func TestReportValidatesInput(t *testing.T) {
	ctx := context.Background()
	service, _ := seed(t)

	if _, err := service.GetProjectCosts(ctx, "", "2026-12"); err == nil {
		t.Error("GetProjectCosts without projectId should fail")
	}
	if _, err := service.GetProjectCosts(ctx, "proj-1", "2026"); err == nil {
		t.Error("GetProjectCosts with a malformed period should fail")
	}
	if _, err := service.GetCostBreakdown(ctx, "proj-1", "bad-period", GroupByMetric); err == nil {
		t.Error("GetCostBreakdown with a malformed period should fail")
	}
	// An unsupported groupBy falls back to the metric dimension instead of
	// failing, because billing v1 usage only carries metrics.
	breakdown, err := service.GetCostBreakdown(ctx, "proj-1", "2026-12", "resource")
	if err != nil || len(breakdown.Entries) != 2 {
		t.Fatalf("fallback breakdown = %+v, %v", breakdown, err)
	}
}
