package accounts

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/horizon/orion/plugins/billing/ledger"
	"github.com/horizon/orion/plugins/billing/store"
)

// clock returns a deterministic, monotonically increasing time source.
func clock() func() time.Time {
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	return func() time.Time {
		at = at.Add(time.Second)
		return at
	}
}

func newService(t *testing.T) (*Service, *store.Memory) {
	t.Helper()
	memory := store.NewMemory()
	return New(memory, ledger.New(memory, clock()), clock()), memory
}

func TestCreateProducesAccountWithZeroBalanceAndOpeningLedger(t *testing.T) {
	ctx := context.Background()
	service, _ := newService(t)

	account, err := service.Create(ctx, "proj-1", "demo")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !strings.HasPrefix(account.ID, "billing-") {
		t.Fatalf("account id %q does not use the billing- prefix", account.ID)
	}
	if account.CreditBalance != 0 {
		t.Fatalf("creditBalance = %v, want 0", account.CreditBalance)
	}

	entries, err := service.book.List(ctx, "proj-1", "2026-12")
	if err != nil {
		t.Fatalf("List ledger: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("ledger entries = %d, want 1 opening credit", len(entries))
	}
	if entries[0].Kind != store.LedgerCredit || entries[0].Amount != 0 || entries[0].Ref != "account-open" {
		t.Fatalf("opening entry = %+v", entries[0])
	}
}

func TestCreateRequiresProjectAndName(t *testing.T) {
	ctx := context.Background()
	service, _ := newService(t)
	if _, err := service.Create(ctx, "", "demo"); err == nil {
		t.Error("Create without projectId should fail")
	}
	if _, err := service.Create(ctx, "proj-1", ""); err == nil {
		t.Error("Create without name should fail")
	}
}

func TestDeleteIsIdempotentAndListIsScoped(t *testing.T) {
	ctx := context.Background()
	service, _ := newService(t)

	first, err := service.Create(ctx, "proj-1", "one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Create(ctx, "proj-2", "two"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Create(ctx, "proj-1", "three"); err != nil {
		t.Fatal(err)
	}

	listed, err := service.List(ctx, "proj-1")
	if err != nil || len(listed) != 2 {
		t.Fatalf("List(proj-1) = %d accounts, %v, want 2", len(listed), err)
	}
	if all, err := service.List(ctx, ""); err != nil || len(all) != 3 {
		t.Fatalf("List(all) = %d accounts, %v, want 3", len(all), err)
	}

	if err := service.Delete(ctx, first.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := service.Delete(ctx, first.ID); err != nil {
		t.Fatalf("second Delete should succeed: %v", err)
	}
	if _, err := service.Get(ctx, first.ID); err != store.ErrNotFound {
		t.Fatalf("Get(deleted) = %v, want ErrNotFound", err)
	}
	if listed, err := service.List(ctx, "proj-1"); err != nil || len(listed) != 1 {
		t.Fatalf("List(proj-1) after delete = %d, %v, want 1", len(listed), err)
	}
}

func TestForProjectReportsMissingAccount(t *testing.T) {
	ctx := context.Background()
	service, _ := newService(t)
	if _, ok, err := service.ForProject(ctx, "proj-none"); err != nil || ok {
		t.Fatalf("ForProject = ok %v, err %v, want ok false", ok, err)
	}
	if _, err := service.Create(ctx, "proj-1", "demo"); err != nil {
		t.Fatal(err)
	}
	account, ok, err := service.ForProject(ctx, "proj-1")
	if err != nil || !ok || account.Name != "demo" {
		t.Fatalf("ForProject = %+v, ok %v, %v", account, ok, err)
	}
}
