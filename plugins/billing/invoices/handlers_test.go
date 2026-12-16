package invoices

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"testing"
	"time"

	"github.com/horizon/orion/plugins/billing/ledger"
	"github.com/horizon/orion/plugins/billing/store"
	"github.com/horizon/orion/sdk/go/plugin"
)

var errStore = errors.New("store unavailable")

type faultyStore struct {
	store.Store
	invoiceForPeriodErr error
	listUsageErr        error
	insertInvoiceErr    error
	listAccountsErr     error
	appendLedgerErr     error
	getInvoiceErr       error
}

func (f faultyStore) GetInvoiceForPeriod(ctx context.Context, projectID, period string) (store.Invoice, error) {
	if f.invoiceForPeriodErr != nil {
		return store.Invoice{}, f.invoiceForPeriodErr
	}
	return f.Store.GetInvoiceForPeriod(ctx, projectID, period)
}

func (f faultyStore) ListUsage(ctx context.Context, projectID, period string) ([]store.Usage, error) {
	if f.listUsageErr != nil {
		return nil, f.listUsageErr
	}
	return f.Store.ListUsage(ctx, projectID, period)
}

func (f faultyStore) InsertInvoice(ctx context.Context, invoice store.Invoice) error {
	if f.insertInvoiceErr != nil {
		return f.insertInvoiceErr
	}
	return f.Store.InsertInvoice(ctx, invoice)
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

func (f faultyStore) GetInvoice(ctx context.Context, id string) (store.Invoice, error) {
	if f.getInvoiceErr != nil {
		return store.Invoice{}, f.getInvoiceErr
	}
	return f.Store.GetInvoice(ctx, id)
}

func faultyService(st store.Store) *Service {
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	now := func() time.Time { return at }
	return New(st, ledger.New(st, now), now, log.New(os.Stderr, "billing-test: ", 0))
}

func serviceRequest(payload string) *plugin.ServiceRequest {
	return &plugin.ServiceRequest{RequestID: "req-1", Payload: []byte(payload)}
}

func resultOf(t *testing.T, raw []byte) map[string]interface{} {
	t.Helper()
	var decoded map[string]interface{}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("result %q is not JSON: %v", raw, err)
	}
	return decoded
}

func TestHandleIssueReturnsIssuedInvoice(t *testing.T) {
	ctx := context.Background()
	service, _, recorder := newService(t)
	record(t, recorder, "compute.instance.hour", 10, "2026-12")

	resp, err := service.HandleIssue(ctx, serviceRequest(`{"projectId":"proj-1","period":"2026-12"}`))
	if err != nil || !resp.Success {
		t.Fatalf("HandleIssue = %+v, %v", resp, err)
	}
	result := resultOf(t, resp.Result)
	if result["status"] != StatusIssued || result["total"] != 0.5 || result["period"] != "2026-12" {
		t.Fatalf("result = %v", result)
	}
	if invoiceID, _ := result["invoiceId"].(string); invoiceID == "" {
		t.Fatalf("invoiceId = %v, want generated id", result["invoiceId"])
	}
}

func TestHandleIssueMapsErrorsToCodes(t *testing.T) {
	ctx := context.Background()
	service, _, recorder := newService(t)
	record(t, recorder, "compute.instance.hour", 10, "2026-12")
	if _, err := service.Issue(ctx, "proj-1", "2026-12"); err != nil {
		t.Fatalf("Issue: %v", err)
	}

	duplicate, err := service.HandleIssue(ctx, serviceRequest(`{"projectId":"proj-1","period":"2026-12"}`))
	if err != nil {
		t.Fatalf("HandleIssue: %v", err)
	}
	if duplicate.Success || duplicate.Error == nil || duplicate.Error.Code != "ALREADY_ISSUED" {
		t.Fatalf("duplicate = %+v, want ALREADY_ISSUED", duplicate)
	}

	malformed, err := service.HandleIssue(ctx, serviceRequest(`{"projectId":`))
	if err != nil {
		t.Fatalf("HandleIssue: %v", err)
	}
	if malformed.Success || malformed.Error == nil || malformed.Error.Code != "INVALID_PAYLOAD" {
		t.Fatalf("malformed = %+v, want INVALID_PAYLOAD", malformed)
	}

	invalid, err := service.HandleIssue(ctx, serviceRequest(`{"projectId":"","period":"2026-12"}`))
	if err != nil {
		t.Fatalf("HandleIssue: %v", err)
	}
	if invalid.Success || invalid.Error == nil || invalid.Error.Code != "INVALID_INPUT" {
		t.Fatalf("invalid = %+v, want INVALID_INPUT", invalid)
	}
}

func TestHandleGetReturnsInvoiceAndMapsErrors(t *testing.T) {
	ctx := context.Background()
	service, _, recorder := newService(t)
	record(t, recorder, "compute.instance.hour", 10, "2026-12")
	invoice, err := service.Issue(ctx, "proj-1", "2026-12")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}

	found, err := service.HandleGet(ctx, serviceRequest(`{"invoiceId":"`+invoice.ID+`"}`))
	if err != nil || !found.Success {
		t.Fatalf("HandleGet = %+v, %v", found, err)
	}
	if result := resultOf(t, found.Result); result["invoiceId"] != invoice.ID || result["total"] != 0.5 {
		t.Fatalf("result = %v, want %s with total 0.5", result, invoice.ID)
	}

	missing, err := service.HandleGet(ctx, serviceRequest(`{"invoiceId":"inv-missing"}`))
	if err != nil {
		t.Fatalf("HandleGet: %v", err)
	}
	if missing.Success || missing.Error == nil || missing.Error.Code != "NOT_FOUND" {
		t.Fatalf("missing = %+v, want NOT_FOUND", missing)
	}

	malformed, err := service.HandleGet(ctx, serviceRequest(`{`))
	if err != nil {
		t.Fatalf("HandleGet: %v", err)
	}
	if malformed.Success || malformed.Error == nil || malformed.Error.Code != "INVALID_PAYLOAD" {
		t.Fatalf("malformed = %+v, want INVALID_PAYLOAD", malformed)
	}

	empty, err := service.HandleGet(ctx, serviceRequest(`{"invoiceId":""}`))
	if err != nil {
		t.Fatalf("HandleGet: %v", err)
	}
	if empty.Success || empty.Error == nil || empty.Error.Code != "INVALID_INPUT" {
		t.Fatalf("empty = %+v, want INVALID_INPUT", empty)
	}
}

func TestHandleGetReportsStoreFailure(t *testing.T) {
	ctx := context.Background()
	service := faultyService(faultyStore{Store: store.NewMemory(), getInvoiceErr: errStore})

	resp, err := service.HandleGet(ctx, serviceRequest(`{"invoiceId":"inv-1"}`))
	if err != nil {
		t.Fatalf("HandleGet: %v", err)
	}
	if resp.Success || resp.Error == nil || resp.Error.Code != "INVALID_INPUT" {
		t.Fatalf("HandleGet = %+v, want INVALID_INPUT", resp)
	}
}

func TestIssueFailsWhenExistingInvoiceLookupFails(t *testing.T) {
	ctx := context.Background()
	service := faultyService(faultyStore{Store: store.NewMemory(), invoiceForPeriodErr: errStore})

	if _, err := service.Issue(ctx, "proj-1", "2026-12"); !errors.Is(err, errStore) {
		t.Fatalf("Issue error = %v, want lookup failure", err)
	}
}

func TestIssueFailsWhenUsageCannotBeRead(t *testing.T) {
	ctx := context.Background()
	service := faultyService(faultyStore{Store: store.NewMemory(), listUsageErr: errStore})

	if _, err := service.Issue(ctx, "proj-1", "2026-12"); !errors.Is(err, errStore) {
		t.Fatalf("Issue error = %v, want list usage failure", err)
	}
}

func TestIssueFailsWhenInvoiceCannotBeStored(t *testing.T) {
	ctx := context.Background()
	service := faultyService(faultyStore{Store: store.NewMemory(), insertInvoiceErr: errStore})

	if _, err := service.Issue(ctx, "proj-1", "2026-12"); !errors.Is(err, errStore) {
		t.Fatalf("Issue error = %v, want insert failure", err)
	}
}

func TestIssueFailsWhenAccountsCannotBeListed(t *testing.T) {
	ctx := context.Background()
	service := faultyService(faultyStore{Store: store.NewMemory(), listAccountsErr: errStore})

	if _, err := service.Issue(ctx, "proj-1", "2026-12"); !errors.Is(err, errStore) {
		t.Fatalf("Issue error = %v, want list accounts failure", err)
	}
}

func TestIssueFailsWhenLedgerDebitFails(t *testing.T) {
	ctx := context.Background()
	memory := store.NewMemory()
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	if err := memory.CreateAccount(ctx, store.Account{ID: "billing-1", ProjectID: "proj-1", CreatedAt: at}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	service := faultyService(faultyStore{Store: memory, appendLedgerErr: errStore})

	if _, err := service.Issue(ctx, "proj-1", "2026-12"); !errors.Is(err, errStore) {
		t.Fatalf("Issue error = %v, want ledger debit failure", err)
	}
}

func TestIssueWithoutAccountSkipsLedgerDebit(t *testing.T) {
	ctx := context.Background()
	memory := store.NewMemory()
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	if err := memory.InsertUsage(ctx, store.Usage{
		ID: "usage-1", ProjectID: "proj-1", Metric: "compute.instance.hour",
		Quantity: 10, Period: "2026-12", Cost: 0.5, CreatedAt: at,
	}); err != nil {
		t.Fatalf("InsertUsage: %v", err)
	}
	service := faultyService(memory)

	invoice, err := service.Issue(ctx, "proj-1", "2026-12")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if invoice.Total != 0.5 {
		t.Fatalf("invoice total = %v, want 0.5", invoice.Total)
	}
	entries, err := memory.ListLedger(ctx, "proj-1", "2026-12")
	if err != nil || len(entries) != 0 {
		t.Fatalf("ledger entries = %+v, %v, want none without an account", entries, err)
	}
}
