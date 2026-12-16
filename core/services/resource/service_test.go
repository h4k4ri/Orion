package service

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/horizon/orion/core/domain"
	"github.com/horizon/orion/core/events"
	"github.com/horizon/orion/core/runtime"
	operationservice "github.com/horizon/orion/core/services/operation"
)

type memoryResourceRepo struct {
	mu   sync.Mutex
	byID map[string]*domain.Resource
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
	if _, ok := r.byID[res.ID]; !ok {
		return fmt.Errorf("resource not found: %s", res.ID)
	}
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

func (r *memoryResourceRepo) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.byID)
}

type memoryProviderRepo struct{}

func (r *memoryProviderRepo) Create(ctx context.Context, p *domain.Provider) error { return nil }
func (r *memoryProviderRepo) Get(ctx context.Context, id string) (*domain.Provider, error) {
	if id == "" {
		return nil, fmt.Errorf("provider not found")
	}
	return &domain.Provider{ProviderID: id, PluginID: "plugin-1"}, nil
}
func (r *memoryProviderRepo) Update(ctx context.Context, p *domain.Provider) error { return nil }
func (r *memoryProviderRepo) Delete(ctx context.Context, id string) error          { return nil }
func (r *memoryProviderRepo) List(ctx context.Context) ([]*domain.Provider, error) {
	return nil, nil
}
func (r *memoryProviderRepo) ListByPlugin(ctx context.Context, pluginID string) ([]*domain.Provider, error) {
	return nil, nil
}

type memoryOperationRepo struct {
	mu    sync.Mutex
	byID  map[string]*domain.Operation
	byKey map[string]string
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
	return nil, nil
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

// succeedingOperator is a ResourceOperator that reports success.
type succeedingOperator struct{}

func (succeedingOperator) InvokeResource(ctx context.Context, providerID, operation string, input json.RawMessage) (*runtime.InvokeResult, error) {
	return &runtime.InvokeResult{Success: true, Output: []byte(`{"externalId":"ext-1"}`)}, nil
}

func waitFor(t *testing.T, condition func() bool, message string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal(message)
}

// TestCreateResourceIdempotencyKeyReturnsSameResource proves that retrying a
// create with the same Idempotency-Key resolves to the resource recorded by
// the first request instead of provisioning a second one.
func TestCreateResourceIdempotencyKeyReturnsSameResource(t *testing.T) {
	ctx := context.Background()
	resRepo := newMemoryResourceRepo()
	provRepo := &memoryProviderRepo{}
	opRepo := newMemoryOperationRepo()
	opSvc := operationservice.NewOperationService(opRepo, resRepo)
	rt := runtime.NewResourceRuntime(resRepo, succeedingOperator{}, opSvc)
	svc := NewResourceService(resRepo, provRepo, rt, opSvc)

	req := &CreateResourceRequest{
		TenantID:       "tenant-1",
		ProjectID:      "project-1",
		Kind:           "orion.io/storage.volume",
		Version:        "v1",
		ProviderID:     "prov-1",
		DesiredSpec:    []byte(`{"size":10}`),
		IdempotencyKey: "create-postgres-volume-01",
	}

	first, err := svc.CreateResource(ctx, req)
	if err != nil {
		t.Fatalf("first create: %v", err)
	}

	// The create operation is recorded synchronously with the request key.
	op, err := opSvc.GetByIdempotencyKey(ctx, "create-postgres-volume-01")
	if err != nil {
		t.Fatalf("create operation was not recorded: %v", err)
	}
	if op.Resource != first.ID {
		t.Fatalf("operation points at %s, expected %s", op.Resource, first.ID)
	}
	if first.OperationID != op.OperationID {
		t.Fatalf("create response operationId = %q, want %q", first.OperationID, op.OperationID)
	}

	// Wait for the asynchronous invocation to finish before retrying, so the
	// test observes the steady state.
	waitFor(t, func() bool {
		op, err := opSvc.GetByIdempotencyKey(ctx, "create-postgres-volume-01")
		return err == nil && op.State == domain.OperationStateSucceeded
	}, "create operation never reached SUCCEEDED")

	second, err := svc.CreateResource(ctx, req)
	if err != nil {
		t.Fatalf("retry create: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("idempotent create returned a different resource: %s vs %s", first.ID, second.ID)
	}
	if second.OperationID != op.OperationID {
		t.Fatalf("idempotent create operationId = %q, want %q", second.OperationID, op.OperationID)
	}
	if got := resRepo.count(); got != 1 {
		t.Fatalf("expected a single resource, got %d", got)
	}
}

// TestCreateResourceEmitsCreatedEvent proves the synchronous create path
// enqueues a durable resource.created carrying the initial state and the
// request Idempotency-Key as correlationId (the provisioning itself is
// asynchronous in ResourceRuntime).
func TestCreateResourceEmitsCreatedEvent(t *testing.T) {
	ctx := context.Background()
	resRepo := newMemoryResourceRepo()
	provRepo := &memoryProviderRepo{}
	opRepo := newMemoryOperationRepo()
	opSvc := operationservice.NewOperationService(opRepo, resRepo)
	outbox := events.NewMemoryOutbox()
	emitter := events.NewEmitter(outbox)
	rt := runtime.NewResourceRuntime(resRepo, succeedingOperator{}, opSvc, emitter)
	svc := NewResourceService(resRepo, provRepo, rt, opSvc, emitter)

	if _, err := svc.CreateResource(ctx, &CreateResourceRequest{
		TenantID:       "tenant-1",
		ProjectID:      "project-1",
		Kind:           "orion.io/storage.volume",
		Version:        "v1",
		ProviderID:     "prov-1",
		DesiredSpec:    []byte(`{"size":10}`),
		IdempotencyKey: "create-emit-01",
	}); err != nil {
		t.Fatalf("create: %v", err)
	}

	entries, err := outbox.ClaimPending(ctx, 20)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	found := false
	for _, entry := range entries {
		if entry.Event.Type != events.KindResourceCreated || entry.Event.CorrelationID != "create-emit-01" {
			continue
		}
		var data map[string]any
		if err := json.Unmarshal(entry.Event.Data, &data); err != nil {
			t.Fatalf("resource.created data: %v", err)
		}
		// The synchronous event records the initial state; the asynchronous
		// provisioning emits a second, distinct event when it finishes.
		if data["state"] == "PENDING" && data["kind"] == "orion.io/storage.volume" && data["providerId"] == "prov-1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("resource.created with initial state PENDING and correlationId create-emit-01 not enqueued; got %d entries", len(entries))
	}
}

// TestDeleteResourceEmitsDeletedEvent proves the synchronous delete path
// enqueues resource.deleted right after the DELETING state is persisted.
func TestDeleteResourceEmitsDeletedEvent(t *testing.T) {
	ctx := context.Background()
	resRepo := newMemoryResourceRepo()
	provRepo := &memoryProviderRepo{}
	opRepo := newMemoryOperationRepo()
	opSvc := operationservice.NewOperationService(opRepo, resRepo)
	outbox := events.NewMemoryOutbox()
	emitter := events.NewEmitter(outbox)
	rt := runtime.NewResourceRuntime(resRepo, succeedingOperator{}, opSvc, emitter)
	svc := NewResourceService(resRepo, provRepo, rt, opSvc, emitter)

	if err := resRepo.Create(ctx, &domain.Resource{
		ID: "orion-del-1", TenantID: "tenant-1", ProjectID: "project-1",
		Kind: "orion.io/storage.volume", Version: "v1", ProviderID: "prov-1",
		State: domain.ResourceStateAvailable, Generation: 1,
	}); err != nil {
		t.Fatalf("seed resource: %v", err)
	}

	if err := svc.DeleteResource(ctx, "orion-del-1"); err != nil {
		t.Fatalf("delete: %v", err)
	}

	entries, err := outbox.ClaimPending(ctx, 20)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	found := false
	for _, entry := range entries {
		if entry.Event.Type != events.KindResourceDeleted || entry.Event.ResourceID != "orion-del-1" {
			continue
		}
		var data map[string]any
		if err := json.Unmarshal(entry.Event.Data, &data); err != nil {
			t.Fatalf("resource.deleted data: %v", err)
		}
		// The synchronous event reflects the persisted DELETING state.
		if data["state"] == string(domain.ResourceStateDeleting) {
			found = true
		}
	}
	if !found {
		t.Fatalf("resource.deleted with state DELETING not enqueued; got %d entries", len(entries))
	}
}
