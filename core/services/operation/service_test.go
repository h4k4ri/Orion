package service

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/horizon/orion/core/domain"
)

type memoryOperationRepo struct {
	mu     sync.Mutex
	byID   map[string]*domain.Operation
	byKey  map[string]string
}

func newMemoryOperationRepo() *memoryOperationRepo {
	return &memoryOperationRepo{
		byID:  make(map[string]*domain.Operation),
		byKey: make(map[string]string),
	}
}

func (r *memoryOperationRepo) Create(ctx context.Context, op *domain.Operation) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if op.IdempotencyKey != "" {
		if existingID, ok := r.byKey[op.IdempotencyKey]; ok {
			return fmt.Errorf("duplicate idempotency key %q (existing operation %s)", op.IdempotencyKey, existingID)
		}
	}
	clone := *op
	r.byID[op.OperationID] = &clone
	if op.IdempotencyKey != "" {
		r.byKey[op.IdempotencyKey] = op.OperationID
	}
	return nil
}

func (r *memoryOperationRepo) Get(ctx context.Context, id string) (*domain.Operation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	op, ok := r.byID[id]
	if !ok {
		return nil, fmt.Errorf("operation not found: %s", id)
	}
	clone := *op
	return &clone, nil
}

func (r *memoryOperationRepo) Update(ctx context.Context, op *domain.Operation) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byID[op.OperationID]; !ok {
		return fmt.Errorf("operation not found: %s", op.OperationID)
	}
	clone := *op
	r.byID[op.OperationID] = &clone
	return nil
}

func (r *memoryOperationRepo) ListByResource(ctx context.Context, resource string) ([]*domain.Operation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var result []*domain.Operation
	for _, op := range r.byID {
		if op.Resource == resource {
			clone := *op
			result = append(result, &clone)
		}
	}
	return result, nil
}

func (r *memoryOperationRepo) GetByIdempotencyKey(ctx context.Context, key string) (*domain.Operation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id, ok := r.byKey[key]
	if !ok {
		return nil, fmt.Errorf("no operation for idempotency key %q", key)
	}
	clone := *r.byID[id]
	return &clone, nil
}

func (r *memoryOperationRepo) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.byID)
}

type memoryResourceRepo struct {
	mu    sync.Mutex
	byID  map[string]*domain.Resource
}

func newMemoryResourceRepo() *memoryResourceRepo {
	return &memoryResourceRepo{byID: make(map[string]*domain.Resource)}
}

func (r *memoryResourceRepo) Create(ctx context.Context, res *domain.Resource) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	clone := *res
	r.byID[res.ID] = &clone
	return nil
}

func (r *memoryResourceRepo) Get(ctx context.Context, id string) (*domain.Resource, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	res, ok := r.byID[id]
	if !ok {
		return nil, fmt.Errorf("resource not found: %s", id)
	}
	clone := *res
	return &clone, nil
}

func (r *memoryResourceRepo) Update(ctx context.Context, res *domain.Resource) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	clone := *res
	r.byID[res.ID] = &clone
	return nil
}

func (r *memoryResourceRepo) Delete(ctx context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.byID, id)
	return nil
}

func (r *memoryResourceRepo) List(ctx context.Context, tenantID, projectID string) ([]*domain.Resource, error) {
	return nil, nil
}

func (r *memoryResourceRepo) ListByKind(ctx context.Context, kind, version string) ([]*domain.Resource, error) {
	return nil, nil
}

func (r *memoryResourceRepo) ListAll(ctx context.Context) ([]*domain.Resource, error) {
	return nil, nil
}

// TestCreateOperationIsIdempotent proves that two requests with the same
// Idempotency-Key resolve to the same operation and only one record exists.
func TestCreateOperationIsIdempotent(t *testing.T) {
	opRepo := newMemoryOperationRepo()
	resourceRepo := newMemoryResourceRepo()
	_ = resourceRepo.Create(context.Background(), &domain.Resource{ID: "orion-1", ProviderID: "prov-1"})
	svc := NewOperationService(opRepo, resourceRepo)

	req := &CreateOperationRequest{
		IdempotencyKey: "create-postgres-volume-01",
		ResourceID:     "orion-1",
		ProviderID:     "prov-1",
		OperationName:  "create",
		MaxAttempts:    3,
	}

	first, err := svc.CreateOperation(context.Background(), req)
	if err != nil {
		t.Fatalf("first create: %v", err)
	}
	second, err := svc.CreateOperation(context.Background(), req)
	if err != nil {
		t.Fatalf("second create: %v", err)
	}
	if first.OperationID != second.OperationID {
		t.Fatalf("idempotent create returned different operations: %s vs %s", first.OperationID, second.OperationID)
	}
	if got := opRepo.count(); got != 1 {
		t.Fatalf("expected a single operation record, got %d", got)
	}
}

// TestFailOperationIsTerminalWithMaxAttemptsOne proves the terminal failure
// path used by ResourceRuntime: the first failure finishes the operation.
func TestFailOperationIsTerminalWithMaxAttemptsOne(t *testing.T) {
	opRepo := newMemoryOperationRepo()
	resourceRepo := newMemoryResourceRepo()
	_ = resourceRepo.Create(context.Background(), &domain.Resource{ID: "orion-1", ProviderID: "prov-1"})
	svc := NewOperationService(opRepo, resourceRepo)

	op, err := svc.CreateOperation(context.Background(), &CreateOperationRequest{
		ResourceID:    "orion-1",
		ProviderID:    "prov-1",
		OperationName: "create",
		MaxAttempts:   1,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	running, err := svc.StartOperation(context.Background(), op.OperationID)
	if err != nil || running.State != domain.OperationStateRunning {
		t.Fatalf("start failed: state=%v err=%v", running, err)
	}

	failed, err := svc.FailOperation(context.Background(), op.OperationID, "INTERNAL_ERROR", "boom")
	if err != nil {
		t.Fatalf("fail: %v", err)
	}
	if failed.State != domain.OperationStateFailed {
		t.Fatalf("expected terminal FAILED with MaxAttempts=1, got %s", failed.State)
	}
}

// TestGetByIdempotencyKeyRequiresKey proves the guard on the shared lookup.
func TestGetByIdempotencyKeyRequiresKey(t *testing.T) {
	svc := NewOperationService(newMemoryOperationRepo(), newMemoryResourceRepo())
	if _, err := svc.GetByIdempotencyKey(context.Background(), ""); err == nil {
		t.Fatal("empty idempotency key must be rejected")
	}
}
