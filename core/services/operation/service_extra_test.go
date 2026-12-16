package service

import (
	"context"
	"fmt"
	"testing"

	"github.com/horizon/orion/core/domain"
)

type faultOperationRepo struct {
	inner     *memoryOperationRepo
	createErr error
	updateErr error
	getErr    error
	listErr   error
}

func newFaultOperationRepo() *faultOperationRepo {
	return &faultOperationRepo{inner: newMemoryOperationRepo()}
}

func (r *faultOperationRepo) Create(ctx context.Context, op *domain.Operation) error {
	if r.createErr != nil {
		return r.createErr
	}
	return r.inner.Create(ctx, op)
}

func (r *faultOperationRepo) Get(ctx context.Context, id string) (*domain.Operation, error) {
	if r.getErr != nil {
		return nil, r.getErr
	}
	return r.inner.Get(ctx, id)
}

func (r *faultOperationRepo) Update(ctx context.Context, op *domain.Operation) error {
	if r.updateErr != nil {
		return r.updateErr
	}
	return r.inner.Update(ctx, op)
}

func (r *faultOperationRepo) ListByResource(ctx context.Context, resource string) ([]*domain.Operation, error) {
	if r.listErr != nil {
		return nil, r.listErr
	}
	return r.inner.ListByResource(ctx, resource)
}

func (r *faultOperationRepo) GetByIdempotencyKey(ctx context.Context, key string) (*domain.Operation, error) {
	return r.inner.GetByIdempotencyKey(ctx, key)
}

func newOperationFixtures(t *testing.T) (*faultOperationRepo, *memoryResourceRepo, *OperationService) {
	t.Helper()
	opRepo := newFaultOperationRepo()
	resRepo := newMemoryResourceRepo()
	if err := resRepo.Create(context.Background(), &domain.Resource{ID: "orion-1", ProviderID: "prov-1", Version: "v1"}); err != nil {
		t.Fatalf("seed resource: %v", err)
	}
	return opRepo, resRepo, NewOperationService(opRepo, resRepo)
}

func TestCreateOperationRequiresExistingResource(t *testing.T) {
	_, _, svc := newOperationFixtures(t)

	_, err := svc.CreateOperation(context.Background(), &CreateOperationRequest{
		ResourceID:    "missing",
		ProviderID:    "prov-1",
		OperationName: "create",
		MaxAttempts:   1,
	})
	if err == nil {
		t.Fatal("create must fail when the resource does not exist")
	}
}

func TestCreateOperationPropagatesRepositoryError(t *testing.T) {
	opRepo, _, svc := newOperationFixtures(t)
	opRepo.createErr = fmt.Errorf("insert failed")

	_, err := svc.CreateOperation(context.Background(), &CreateOperationRequest{
		ResourceID:    "orion-1",
		ProviderID:    "prov-1",
		OperationName: "create",
		MaxAttempts:   1,
	})
	if err == nil {
		t.Fatal("create must surface the repository error")
	}
}

func TestCreateOperationCopiesResourceVersion(t *testing.T) {
	_, _, svc := newOperationFixtures(t)

	op, err := svc.CreateOperation(context.Background(), &CreateOperationRequest{
		RequestID:     "req-1",
		TenantID:      "tenant-1",
		ProjectID:     "project-1",
		ResourceID:    "orion-1",
		ProviderID:    "prov-1",
		OperationName: "create",
		MaxAttempts:   2,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if op.ResourceVersion != "v1" || op.State != domain.OperationStatePending || op.Attempt != 1 || op.MaxAttempts != 2 {
		t.Fatalf("unexpected operation: %+v", op)
	}
	if op.RequestID != "req-1" || op.TenantID != "tenant-1" || op.ProjectID != "project-1" {
		t.Fatalf("operation lost request fields: %+v", op)
	}
}

func TestGetOperationAndListByResource(t *testing.T) {
	ctx := context.Background()
	opRepo, _, svc := newOperationFixtures(t)
	op, err := svc.CreateOperation(ctx, &CreateOperationRequest{
		ResourceID:    "orion-1",
		ProviderID:    "prov-1",
		OperationName: "create",
		MaxAttempts:   1,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	got, err := svc.GetOperation(ctx, op.OperationID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.OperationID != op.OperationID {
		t.Fatalf("get returned %q, want %q", got.OperationID, op.OperationID)
	}

	listed, err := svc.ListByResource(ctx, "orion-1")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(listed) != 1 || listed[0].OperationID != op.OperationID {
		t.Fatalf("unexpected listing: %+v", listed)
	}

	opRepo.listErr = fmt.Errorf("query failed")
	if _, err := svc.ListByResource(ctx, "orion-1"); err == nil {
		t.Fatal("list must surface the repository error")
	}
	if _, err := svc.GetOperation(ctx, "missing"); err == nil {
		t.Fatal("get of an unknown operation must fail")
	}
}

func TestStartOperationStateGate(t *testing.T) {
	ctx := context.Background()
	_, _, svc := newOperationFixtures(t)
	op, err := svc.CreateOperation(ctx, &CreateOperationRequest{
		ResourceID:    "orion-1",
		ProviderID:    "prov-1",
		OperationName: "create",
		MaxAttempts:   1,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := svc.StartOperation(ctx, op.OperationID); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := svc.StartOperation(ctx, op.OperationID); err == nil {
		t.Fatal("starting a RUNNING operation must fail")
	}
	if _, err := svc.StartOperation(ctx, "missing"); err == nil {
		t.Fatal("starting an unknown operation must fail")
	}
}

func TestStartOperationPropagatesRepositoryError(t *testing.T) {
	ctx := context.Background()
	opRepo, _, svc := newOperationFixtures(t)
	op, err := svc.CreateOperation(ctx, &CreateOperationRequest{
		ResourceID:    "orion-1",
		ProviderID:    "prov-1",
		OperationName: "create",
		MaxAttempts:   1,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	opRepo.updateErr = fmt.Errorf("update failed")

	if _, err := svc.StartOperation(ctx, op.OperationID); err == nil {
		t.Fatal("start must surface the repository error")
	}
}

func TestSucceedOperation(t *testing.T) {
	ctx := context.Background()
	opRepo, _, svc := newOperationFixtures(t)
	op, err := svc.CreateOperation(ctx, &CreateOperationRequest{
		ResourceID:    "orion-1",
		ProviderID:    "prov-1",
		OperationName: "create",
		MaxAttempts:   1,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	succeeded, err := svc.SucceedOperation(ctx, op.OperationID, []byte(`{"ok":true}`))
	if err != nil {
		t.Fatalf("succeed: %v", err)
	}
	if succeeded.State != domain.OperationStateSucceeded || succeeded.CompletedAt == nil {
		t.Fatalf("unexpected operation: %+v", succeeded)
	}

	opRepo.updateErr = fmt.Errorf("update failed")
	if _, err := svc.SucceedOperation(ctx, op.OperationID, nil); err == nil {
		t.Fatal("succeed must surface the repository error")
	}
	if _, err := svc.SucceedOperation(ctx, "missing", nil); err == nil {
		t.Fatal("succeeding an unknown operation must fail")
	}
}

func TestFailOperationRetriesUntilMaxAttempts(t *testing.T) {
	ctx := context.Background()
	_, _, svc := newOperationFixtures(t)
	op, err := svc.CreateOperation(ctx, &CreateOperationRequest{
		ResourceID:    "orion-1",
		ProviderID:    "prov-1",
		OperationName: "create",
		MaxAttempts:   2,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := svc.StartOperation(ctx, op.OperationID); err != nil {
		t.Fatalf("start: %v", err)
	}

	retry, err := svc.FailOperation(ctx, op.OperationID, "PLUGIN_ERROR", "transient")
	if err != nil {
		t.Fatalf("fail: %v", err)
	}
	if retry.State != domain.OperationStatePending || retry.Attempt != 2 {
		t.Fatalf("first failure must schedule a retry: %+v", retry)
	}
	if retry.StartedAt != nil {
		t.Fatal("retry must clear StartedAt")
	}
	if retry.ErrorCode != "PLUGIN_ERROR" || retry.ErrorMessage != "transient" || retry.CompletedAt == nil {
		t.Fatalf("failure details missing: %+v", retry)
	}

	terminal, err := svc.FailOperation(ctx, op.OperationID, "PLUGIN_ERROR", "again")
	if err != nil {
		t.Fatalf("fail: %v", err)
	}
	if terminal.State != domain.OperationStateFailed {
		t.Fatalf("attempt beyond max must be terminal, got %s", terminal.State)
	}
}

func TestFailOperationPropagatesRepositoryError(t *testing.T) {
	ctx := context.Background()
	opRepo, _, svc := newOperationFixtures(t)
	op, err := svc.CreateOperation(ctx, &CreateOperationRequest{
		ResourceID:    "orion-1",
		ProviderID:    "prov-1",
		OperationName: "create",
		MaxAttempts:   1,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	opRepo.updateErr = fmt.Errorf("update failed")

	if _, err := svc.FailOperation(ctx, op.OperationID, "CODE", "msg"); err == nil {
		t.Fatal("fail must surface the repository error")
	}
	if _, err := svc.FailOperation(ctx, "missing", "CODE", "msg"); err == nil {
		t.Fatal("failing an unknown operation must fail")
	}
}

func TestCancelOperationStateGate(t *testing.T) {
	ctx := context.Background()
	opRepo, _, svc := newOperationFixtures(t)
	op, err := svc.CreateOperation(ctx, &CreateOperationRequest{
		ResourceID:    "orion-1",
		ProviderID:    "prov-1",
		OperationName: "create",
		MaxAttempts:   1,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	cancelling, err := svc.CancelOperation(ctx, op.OperationID)
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if cancelling.State != domain.OperationStateCancelling {
		t.Fatalf("unexpected state: %s", cancelling.State)
	}

	if _, err := svc.SucceedOperation(ctx, op.OperationID, nil); err != nil {
		t.Fatalf("succeed: %v", err)
	}
	if _, err := svc.CancelOperation(ctx, op.OperationID); err == nil {
		t.Fatal("completed operations must not be cancellable")
	}

	opRepo.updateErr = fmt.Errorf("update failed")
	pending, err := svc.CreateOperation(ctx, &CreateOperationRequest{
		ResourceID:    "orion-1",
		ProviderID:    "prov-1",
		OperationName: "update",
		MaxAttempts:   1,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := svc.CancelOperation(ctx, pending.OperationID); err == nil {
		t.Fatal("cancel must surface the repository error")
	}
	if _, err := svc.CancelOperation(ctx, "missing"); err == nil {
		t.Fatal("cancelling an unknown operation must fail")
	}
}
