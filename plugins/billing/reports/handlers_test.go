package reports

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/horizon/orion/plugins/billing/store"
	"github.com/horizon/orion/sdk/go/plugin"
)

var errStore = errors.New("store unavailable")

type faultyStore struct {
	store.Store
	listUsageErr error
}

func (f faultyStore) ListUsage(ctx context.Context, projectID, period string) ([]store.Usage, error) {
	if f.listUsageErr != nil {
		return nil, f.listUsageErr
	}
	return f.Store.ListUsage(ctx, projectID, period)
}

func TestHandleGetProjectCostsReturnsTotals(t *testing.T) {
	ctx := context.Background()
	service, _ := seed(t)

	resp, err := service.HandleGetProjectCosts(ctx, &plugin.ServiceRequest{
		Payload: []byte(`{"projectId":"proj-1","period":"2026-12"}`),
	})
	if err != nil || !resp.Success {
		t.Fatalf("HandleGetProjectCosts = %+v, %v", resp, err)
	}
	var costs Costs
	if err := json.Unmarshal(resp.Result, &costs); err != nil {
		t.Fatalf("result: %v", err)
	}
	if costs.TotalCost != 2.5 || costs.Currency != Currency || costs.Period != "2026-12" {
		t.Fatalf("costs = %+v, want 2.5 USD for 2026-12", costs)
	}
}

func TestHandleGetProjectCostsMapsErrors(t *testing.T) {
	ctx := context.Background()
	service, _ := seed(t)

	malformed, err := service.HandleGetProjectCosts(ctx, &plugin.ServiceRequest{Payload: []byte(`{`)})
	if err != nil {
		t.Fatalf("HandleGetProjectCosts: %v", err)
	}
	if malformed.Success || malformed.Error == nil || malformed.Error.Code != "INVALID_PAYLOAD" {
		t.Fatalf("malformed = %+v, want INVALID_PAYLOAD", malformed)
	}

	invalid, err := service.HandleGetProjectCosts(ctx, &plugin.ServiceRequest{
		Payload: []byte(`{"projectId":"proj-1","period":"2026"}`),
	})
	if err != nil {
		t.Fatalf("HandleGetProjectCosts: %v", err)
	}
	if invalid.Success || invalid.Error == nil || invalid.Error.Code != "INVALID_INPUT" {
		t.Fatalf("invalid = %+v, want INVALID_INPUT", invalid)
	}
}

func TestHandleGetCostBreakdownReturnsGroupedEntries(t *testing.T) {
	ctx := context.Background()
	service, _ := seed(t)

	resp, err := service.HandleGetCostBreakdown(ctx, &plugin.ServiceRequest{
		Payload: []byte(`{"projectId":"proj-1","period":"2026-12","groupBy":"metric"}`),
	})
	if err != nil || !resp.Success {
		t.Fatalf("HandleGetCostBreakdown = %+v, %v", resp, err)
	}
	var breakdown Breakdown
	if err := json.Unmarshal(resp.Result, &breakdown); err != nil {
		t.Fatalf("result: %v", err)
	}
	if len(breakdown.Entries) != 2 || breakdown.TotalCost != 2.5 {
		t.Fatalf("breakdown = %+v, want 2 entries totalling 2.5", breakdown)
	}
	if breakdown.Entries[0].Label != "compute.instance.hour" {
		t.Fatalf("first entry = %+v, want deterministic label order", breakdown.Entries[0])
	}
}

func TestHandleGetCostBreakdownMapsErrors(t *testing.T) {
	ctx := context.Background()
	service, _ := seed(t)

	malformed, err := service.HandleGetCostBreakdown(ctx, &plugin.ServiceRequest{Payload: []byte(`{"projectId":`)})
	if err != nil {
		t.Fatalf("HandleGetCostBreakdown: %v", err)
	}
	if malformed.Success || malformed.Error == nil || malformed.Error.Code != "INVALID_PAYLOAD" {
		t.Fatalf("malformed = %+v, want INVALID_PAYLOAD", malformed)
	}

	invalid, err := service.HandleGetCostBreakdown(ctx, &plugin.ServiceRequest{
		Payload: []byte(`{"projectId":"","period":"2026-12"}`),
	})
	if err != nil {
		t.Fatalf("HandleGetCostBreakdown: %v", err)
	}
	if invalid.Success || invalid.Error == nil || invalid.Error.Code != "INVALID_INPUT" {
		t.Fatalf("invalid = %+v, want INVALID_INPUT", invalid)
	}
}

func TestReportsDefaultToMetricGroupingAndPropagateStoreErrors(t *testing.T) {
	ctx := context.Background()
	service, _ := seed(t)

	breakdown, err := service.GetCostBreakdown(ctx, "proj-1", "2026-12", "")
	if err != nil {
		t.Fatalf("GetCostBreakdown: %v", err)
	}
	if len(breakdown.Entries) != 2 {
		t.Fatalf("entries = %+v, want the metric grouping when groupBy is empty", breakdown.Entries)
	}

	failing := New(faultyStore{Store: store.NewMemory(), listUsageErr: errStore}, nil)
	if _, err := failing.GetProjectCosts(ctx, "proj-1", "2026-12"); !errors.Is(err, errStore) {
		t.Fatalf("GetProjectCosts error = %v, want store failure", err)
	}
	if _, err := failing.GetCostBreakdown(ctx, "proj-1", "2026-12", GroupByMetric); !errors.Is(err, errStore) {
		t.Fatalf("GetCostBreakdown error = %v, want store failure", err)
	}
}
