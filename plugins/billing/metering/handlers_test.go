package metering

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"testing"
	"time"

	"github.com/horizon/orion/plugins/billing/ledger"
	"github.com/horizon/orion/plugins/billing/pricing"
	"github.com/horizon/orion/plugins/billing/store"
	"github.com/horizon/orion/sdk/go/plugin"
)

var errStore = errors.New("store unavailable")

type faultyStore struct {
	store.Store
	insertUsageErr  error
	listAccountsErr error
	appendLedgerErr error
}

func (f faultyStore) InsertUsage(ctx context.Context, usage store.Usage) error {
	if f.insertUsageErr != nil {
		return f.insertUsageErr
	}
	return f.Store.InsertUsage(ctx, usage)
}

func (f faultyStore) ListAccounts(ctx context.Context, projectID string) ([]store.Account, error) {
	if f.listAccountsErr != nil {
		return nil, f.listAccountsErr
	}
	return f.Store.ListAccounts(ctx, projectID)
}

func (f faultyStore) AppendLedger(ctx context.Context, entry store.LedgerEntry) error {
	if f.appendLedgerErr != nil {
		return f.appendLedgerErr
	}
	return f.Store.AppendLedger(ctx, entry)
}

func faultyRecorder(st store.Store) *Recorder {
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	now := func() time.Time { return at }
	logger := log.New(os.Stderr, "billing-test: ", 0)
	return New(st, pricing.Default(), ledger.New(st, now), now, logger)
}

func TestHandleRecordUsageStoresAndPricesSample(t *testing.T) {
	ctx := context.Background()
	recorder, memory := newRecorder(t)
	createAccount(t, memory, "proj-1")

	resp, err := recorder.HandleRecordUsage(ctx, &plugin.ServiceRequest{
		RequestID: "req-usage-1",
		Payload:   []byte(`{"projectId":"proj-1","metric":"compute.instance.hour","quantity":10,"unit":"hour","period":"2026-12"}`),
	})
	if err != nil || !resp.Success {
		t.Fatalf("HandleRecordUsage = %+v, %v", resp, err)
	}
	var result struct {
		Accepted bool    `json:"accepted"`
		UsageID  string  `json:"usageId"`
		Cost     float64 `json:"cost"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("result: %v", err)
	}
	if !result.Accepted || result.UsageID == "" || result.Cost != 0.5 {
		t.Fatalf("result = %+v, want accepted with cost 0.5", result)
	}

	usage, err := memory.ListUsage(ctx, "proj-1", "2026-12")
	if err != nil || len(usage) != 1 {
		t.Fatalf("stored usage = %d, %v, want 1", len(usage), err)
	}
	if usage[0].Ref != "req-usage-1" {
		t.Fatalf("usage ref = %q, want the request id", usage[0].Ref)
	}
}

func TestHandleRecordUsageMapsErrorsToCodes(t *testing.T) {
	ctx := context.Background()
	recorder, _ := newRecorder(t)

	malformed, err := recorder.HandleRecordUsage(ctx, &plugin.ServiceRequest{Payload: []byte(`{"projectId":`)})
	if err != nil {
		t.Fatalf("HandleRecordUsage: %v", err)
	}
	if malformed.Success || malformed.Error == nil || malformed.Error.Code != "INVALID_PAYLOAD" {
		t.Fatalf("malformed = %+v, want INVALID_PAYLOAD", malformed)
	}

	invalid, err := recorder.HandleRecordUsage(ctx, &plugin.ServiceRequest{
		Payload: []byte(`{"metric":"compute.instance.hour","quantity":1}`),
	})
	if err != nil {
		t.Fatalf("HandleRecordUsage: %v", err)
	}
	if invalid.Success || invalid.Error == nil || invalid.Error.Code != "INVALID_INPUT" {
		t.Fatalf("invalid = %+v, want INVALID_INPUT", invalid)
	}
}

func TestRecordWithoutAccountSkipsLedgerDebit(t *testing.T) {
	ctx := context.Background()
	recorder, memory := newRecorder(t)

	usage, err := recorder.Record(ctx, Input{
		ProjectID: "proj-1", Metric: "compute.instance.hour", Quantity: 10, Period: "2026-12",
	})
	if err != nil {
		t.Fatalf("Record: %v", err)
	}
	if usage.Cost != 0.5 {
		t.Fatalf("cost = %v, want 0.5", usage.Cost)
	}
	entries, err := memory.ListLedger(ctx, "proj-1", "2026-12")
	if err != nil || len(entries) != 0 {
		t.Fatalf("ledger entries = %+v, %v, want none without an account", entries, err)
	}
}

func TestRecordFailsWhenSampleCannotBeStored(t *testing.T) {
	ctx := context.Background()
	recorder := faultyRecorder(faultyStore{Store: store.NewMemory(), insertUsageErr: errStore})

	if _, err := recorder.Record(ctx, Input{ProjectID: "proj-1", Metric: "m", Quantity: 1}); !errors.Is(err, errStore) {
		t.Fatalf("Record error = %v, want insert failure", err)
	}
}

func TestRecordFailsWhenAccountsCannotBeListed(t *testing.T) {
	ctx := context.Background()
	recorder := faultyRecorder(faultyStore{Store: store.NewMemory(), listAccountsErr: errStore})

	if _, err := recorder.Record(ctx, Input{ProjectID: "proj-1", Metric: "m", Quantity: 1}); !errors.Is(err, errStore) {
		t.Fatalf("Record error = %v, want list accounts failure", err)
	}
}

func TestRecordFailsWhenLedgerDebitFails(t *testing.T) {
	ctx := context.Background()
	memory := store.NewMemory()
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	if err := memory.CreateAccount(ctx, store.Account{ID: "billing-1", ProjectID: "proj-1", CreatedAt: at}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	recorder := faultyRecorder(faultyStore{Store: memory, appendLedgerErr: errStore})

	if _, err := recorder.Record(ctx, Input{ProjectID: "proj-1", Metric: "m", Quantity: 1}); !errors.Is(err, errStore) {
		t.Fatalf("Record error = %v, want ledger failure", err)
	}
}
