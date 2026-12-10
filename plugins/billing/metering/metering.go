// Package metering records usage samples and prices them against the static
// price table. It implements the recordUsage method of the service
// orion.io/billing.metering and consumes orion.io/usage.recorded events
// through the same code path.
package metering

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/horizon/orion/plugins/billing"
	"github.com/horizon/orion/plugins/billing/ledger"
	"github.com/horizon/orion/plugins/billing/pricing"
	"github.com/horizon/orion/plugins/billing/store"
)

// Input is one usage sample to record.
type Input struct {
	ProjectID string
	Metric    string
	Quantity  float64
	Unit      string
	Period    string // YYYY-MM, empty means the current period
	Ref       string // originating request or event id
}

// Recorder stores usage samples and books the matching ledger debit.
type Recorder struct {
	st     store.Store
	prices pricing.Table
	book   *ledger.Book
	now    func() time.Time
	log    *log.Logger
}

// New returns a recorder backed by st, priced with prices.
func New(st store.Store, prices pricing.Table, book *ledger.Book, now func() time.Time, logger *log.Logger) *Recorder {
	if logger == nil {
		logger = log.Default()
	}
	return &Recorder{st: st, prices: prices, book: book, now: now, log: logger}
}

// Record validates, stores and prices one usage sample. The priced cost is
// debited from the account of the project when the project has one. A metric
// without a configured price is recorded with cost zero instead of failing.
func (r *Recorder) Record(ctx context.Context, in Input) (store.Usage, error) {
	if in.ProjectID == "" {
		return store.Usage{}, fmt.Errorf("projectId is required")
	}
	if in.Metric == "" {
		return store.Usage{}, fmt.Errorf("metric is required")
	}
	if in.Quantity <= 0 {
		return store.Usage{}, fmt.Errorf("quantity must be greater than zero")
	}
	if in.Unit == "" {
		in.Unit = "unit"
	}
	if in.Period == "" {
		in.Period = billing.PeriodOf(r.now())
	}
	if !billing.ValidPeriod(in.Period) {
		return store.Usage{}, fmt.Errorf("invalid period %q: want YYYY-MM", in.Period)
	}

	cost, priced := r.prices.Cost(in.Metric, in.Quantity)
	if !priced {
		r.log.Printf("billing: metric %q has no configured price, recording cost 0", in.Metric)
	}

	usage := store.Usage{
		ID:        billing.NewID("usage-"),
		ProjectID: in.ProjectID,
		Metric:    in.Metric,
		Quantity:  in.Quantity,
		Unit:      in.Unit,
		Period:    in.Period,
		Cost:      cost,
		Ref:       in.Ref,
		CreatedAt: r.now().UTC(),
	}
	if err := r.st.InsertUsage(ctx, usage); err != nil {
		return store.Usage{}, fmt.Errorf("insert usage: %w", err)
	}

	accounts, err := r.st.ListAccounts(ctx, in.ProjectID)
	if err != nil {
		return store.Usage{}, fmt.Errorf("list accounts: %w", err)
	}
	if len(accounts) == 0 {
		r.log.Printf("billing: project %s has no billing account, ledger debit skipped", in.ProjectID)
		return usage, nil
	}
	if _, err := r.book.Record(ctx, accounts[0].ID, store.LedgerDebit, cost, usage.ID); err != nil {
		return store.Usage{}, fmt.Errorf("record ledger debit: %w", err)
	}
	return usage, nil
}
