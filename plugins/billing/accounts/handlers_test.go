package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/horizon/orion/plugins/billing/ledger"
	"github.com/horizon/orion/plugins/billing/store"
	"github.com/horizon/orion/sdk/go/plugin"
)

var errStore = errors.New("store unavailable")

type faultyStore struct {
	store.Store
	createErr error
	deleteErr error
	listErr   error
	appendErr error
}

func (f faultyStore) CreateAccount(ctx context.Context, account store.Account) error {
	if f.createErr != nil {
		return f.createErr
	}
	return f.Store.CreateAccount(ctx, account)
}

func (f faultyStore) DeleteAccount(ctx context.Context, id string) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	return f.Store.DeleteAccount(ctx, id)
}

func (f faultyStore) ListAccounts(ctx context.Context, projectID string) ([]store.Account, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.Store.ListAccounts(ctx, projectID)
}

func (f faultyStore) AppendLedger(ctx context.Context, entry store.LedgerEntry) error {
	if f.appendErr != nil {
		return f.appendErr
	}
	return f.Store.AppendLedger(ctx, entry)
}

func fixedNow() func() time.Time {
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	return func() time.Time { return at }
}

func handlerService(st store.Store) *Service {
	return New(st, ledger.New(st, fixedNow()), fixedNow())
}

func decodeResult(t *testing.T, raw []byte) map[string]interface{} {
	t.Helper()
	var decoded map[string]interface{}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("result %q is not JSON: %v", raw, err)
	}
	return decoded
}

func TestHandleCreateStoresAccountAndReturnsContractFields(t *testing.T) {
	ctx := context.Background()
	memory := store.NewMemory()
	service := handlerService(memory)

	resp, err := service.HandleCreate(ctx, &plugin.ResourceRequest{
		RequestID: "req-1",
		Operation: "create",
		Payload:   []byte(`{"projectId":"proj-1","name":"demo"}`),
	})
	if err != nil || !resp.Success {
		t.Fatalf("HandleCreate = %+v, %v", resp, err)
	}
	if resp.Error != nil {
		t.Fatalf("HandleCreate error = %+v", resp.Error)
	}
	result := decodeResult(t, resp.Result)
	accountID, _ := result["accountId"].(string)
	if accountID == "" || result["projectId"] != "proj-1" || result["name"] != "demo" {
		t.Fatalf("result = %v", result)
	}
	if balance, ok := result["creditBalance"].(float64); !ok || balance != 0 {
		t.Fatalf("creditBalance = %v, want 0", result["creditBalance"])
	}

	stored, err := memory.GetAccount(ctx, accountID)
	if err != nil || stored.ProjectID != "proj-1" || stored.Name != "demo" {
		t.Fatalf("stored account = %+v, %v", stored, err)
	}
}

func TestHandleCreateRejectsBadPayloads(t *testing.T) {
	ctx := context.Background()
	service := handlerService(store.NewMemory())

	resp, err := service.HandleCreate(ctx, &plugin.ResourceRequest{Payload: []byte(`{"projectId":`)})
	if err != nil {
		t.Fatalf("HandleCreate: %v", err)
	}
	if resp.Success || resp.Error == nil || resp.Error.Code != "INVALID_PAYLOAD" {
		t.Fatalf("malformed payload = %+v, want INVALID_PAYLOAD", resp)
	}

	resp, err = service.HandleCreate(ctx, &plugin.ResourceRequest{Payload: []byte(`{"projectId":"proj-1"}`)})
	if err != nil {
		t.Fatalf("HandleCreate: %v", err)
	}
	if resp.Success || resp.Error == nil || resp.Error.Code != "INVALID_INPUT" {
		t.Fatalf("missing name = %+v, want INVALID_INPUT", resp)
	}
}

func TestHandleCreateReportsStoreFailure(t *testing.T) {
	ctx := context.Background()
	service := handlerService(faultyStore{Store: store.NewMemory(), createErr: errStore})

	resp, err := service.HandleCreate(ctx, &plugin.ResourceRequest{
		Payload: []byte(`{"projectId":"proj-1","name":"demo"}`),
	})
	if err != nil {
		t.Fatalf("HandleCreate: %v", err)
	}
	if resp.Success || resp.Error == nil || resp.Error.Code != "INVALID_INPUT" {
		t.Fatalf("HandleCreate = %+v, want INVALID_INPUT", resp)
	}
}

func TestHandleDeleteAcceptsEitherIdentifierField(t *testing.T) {
	ctx := context.Background()
	memory := store.NewMemory()
	service := handlerService(memory)

	created, err := service.Create(ctx, "proj-1", "demo")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	for _, payload := range []string{
		`{"resourceId":"` + created.ID + `"}`,
		`{"accountId":"` + created.ID + `"}`,
	} {
		if _, err := service.Create(ctx, "proj-2", "other"); err != nil {
			t.Fatalf("Create: %v", err)
		}
		resp, err := service.HandleDelete(ctx, &plugin.ResourceRequest{Payload: []byte(payload)})
		if err != nil || !resp.Success {
			t.Fatalf("HandleDelete(%s) = %+v, %v", payload, resp, err)
		}
		if deleted, _ := decodeResult(t, resp.Result)["deleted"].(bool); !deleted {
			t.Fatalf("HandleDelete result = %s, want deleted true", resp.Result)
		}
	}
}

func TestHandleDeleteRejectsBadPayloads(t *testing.T) {
	ctx := context.Background()
	service := handlerService(store.NewMemory())

	resp, err := service.HandleDelete(ctx, &plugin.ResourceRequest{Payload: []byte(`{"resourceId"`)})
	if err != nil {
		t.Fatalf("HandleDelete: %v", err)
	}
	if resp.Success || resp.Error == nil || resp.Error.Code != "INVALID_PAYLOAD" {
		t.Fatalf("malformed payload = %+v, want INVALID_PAYLOAD", resp)
	}

	resp, err = service.HandleDelete(ctx, &plugin.ResourceRequest{Payload: []byte(`{"resourceId":""}`)})
	if err != nil {
		t.Fatalf("HandleDelete: %v", err)
	}
	if resp.Success || resp.Error == nil || resp.Error.Code != "INVALID_INPUT" {
		t.Fatalf("missing id = %+v, want INVALID_INPUT", resp)
	}
}

func TestHandleDeleteReportsStoreFailure(t *testing.T) {
	ctx := context.Background()
	service := handlerService(faultyStore{Store: store.NewMemory(), deleteErr: errStore})

	resp, err := service.HandleDelete(ctx, &plugin.ResourceRequest{Payload: []byte(`{"resourceId":"billing-1"}`)})
	if err != nil {
		t.Fatalf("HandleDelete: %v", err)
	}
	if resp.Success || resp.Error == nil || resp.Error.Code != "INVALID_INPUT" {
		t.Fatalf("HandleDelete = %+v, want INVALID_INPUT", resp)
	}
}

func TestCreateReportsLedgerFailure(t *testing.T) {
	ctx := context.Background()
	service := handlerService(faultyStore{Store: store.NewMemory(), appendErr: errStore})

	if _, err := service.Create(ctx, "proj-1", "demo"); !errors.Is(err, errStore) {
		t.Fatalf("Create error = %v, want ledger failure", err)
	}
}

func TestForProjectReportsStoreFailure(t *testing.T) {
	ctx := context.Background()
	service := handlerService(faultyStore{Store: store.NewMemory(), listErr: errStore})

	if _, ok, err := service.ForProject(ctx, "proj-1"); !errors.Is(err, errStore) || ok {
		t.Fatalf("ForProject = ok %v, err %v, want store failure", ok, err)
	}
}
