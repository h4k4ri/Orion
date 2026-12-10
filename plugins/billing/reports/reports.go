// Package reports answers the cost queries of orion.io/billing.report:
// getProjectCosts and getCostBreakdown.
package reports

import (
	"context"
	"fmt"
	"log"
	"sort"

	"github.com/horizon/orion/plugins/billing"
	"github.com/horizon/orion/plugins/billing/pricing"
	"github.com/horizon/orion/plugins/billing/store"
)

// Currency is the billing currency reported by the plugin.
const Currency = "USD"

// GroupByMetric groups a breakdown by metered metric. The official contract
// also accepts resource, provider and service; billing v1 usage samples only
// carry the metric dimension, so those values fall back to it.
const GroupByMetric = "metric"

// Costs is the result of getProjectCosts.
type Costs struct {
	ProjectID string  `json:"projectId"`
	Period    string  `json:"period"`
	Currency  string  `json:"currency"`
	TotalCost float64 `json:"totalCost"`
}

// Entry is one row of a cost breakdown.
type Entry struct {
	Label  string  `json:"label"`
	Amount float64 `json:"amount"`
}

// Breakdown is the result of getCostBreakdown.
type Breakdown struct {
	ProjectID string  `json:"projectId"`
	Period    string  `json:"period"`
	Currency  string  `json:"currency"`
	Entries   []Entry `json:"entries"`
	TotalCost float64 `json:"totalCost"`
}

// Service reads costs from the recorded usage samples.
type Service struct {
	st  store.Store
	log *log.Logger
}

// New returns a report service backed by st.
func New(st store.Store, logger *log.Logger) *Service {
	if logger == nil {
		logger = log.Default()
	}
	return &Service{st: st, log: logger}
}

// GetProjectCosts totals the usage of a project in a billing period.
func (s *Service) GetProjectCosts(ctx context.Context, projectID, period string) (Costs, error) {
	if projectID == "" {
		return Costs{}, fmt.Errorf("projectId is required")
	}
	if !billing.ValidPeriod(period) {
		return Costs{}, fmt.Errorf("invalid period %q: want YYYY-MM", period)
	}
	usage, err := s.st.ListUsage(ctx, projectID, period)
	if err != nil {
		return Costs{}, fmt.Errorf("list usage: %w", err)
	}
	return Costs{
		ProjectID: projectID,
		Period:    period,
		Currency:  Currency,
		TotalCost: totalOf(usage),
	}, nil
}

// GetCostBreakdown splits the period total by metric. Labels are sorted so the
// result is deterministic for a given set of usage samples.
func (s *Service) GetCostBreakdown(ctx context.Context, projectID, period, groupBy string) (Breakdown, error) {
	if projectID == "" {
		return Breakdown{}, fmt.Errorf("projectId is required")
	}
	if !billing.ValidPeriod(period) {
		return Breakdown{}, fmt.Errorf("invalid period %q: want YYYY-MM", period)
	}
	if groupBy == "" {
		groupBy = GroupByMetric
	}
	if groupBy != GroupByMetric {
		s.log.Printf("billing: groupBy %q is not available in billing v1 data, grouping by %s", groupBy, GroupByMetric)
	}
	usage, err := s.st.ListUsage(ctx, projectID, period)
	if err != nil {
		return Breakdown{}, fmt.Errorf("list usage: %w", err)
	}

	amounts := make(map[string]float64)
	for _, sample := range usage {
		amounts[sample.Metric] += sample.Cost
	}
	entries := make([]Entry, 0, len(amounts))
	for label, amount := range amounts {
		entries = append(entries, Entry{Label: label, Amount: amount})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Label < entries[j].Label })
	for i := range entries {
		entries[i].Amount = pricing.Round(entries[i].Amount)
	}

	total := 0.0
	for _, entry := range entries {
		total += entry.Amount
	}
	return Breakdown{
		ProjectID: projectID,
		Period:    period,
		Currency:  Currency,
		Entries:   entries,
		TotalCost: pricing.Round(total),
	}, nil
}

func totalOf(usage []store.Usage) float64 {
	total := 0.0
	for _, sample := range usage {
		total += sample.Cost
	}
	return pricing.Round(total)
}
