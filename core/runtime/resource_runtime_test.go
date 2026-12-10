package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/horizon/orion/core/domain"
	"github.com/horizon/orion/core/events"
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

type scriptedOperator struct {
	err   error
	result *InvokeResult
}

func (s scriptedOperator) InvokeResource(ctx context.Context, providerID, operation string, input json.RawMessage) (*InvokeResult, error) {
	if s.err != nil {
		return nil, s.err
	}
	if s.result != nil {
		return s.result, nil
	}
	return &InvokeResult{Success: true, Output: []byte(`{"externalId":"ext-1"}`)}, nil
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

// TestStartResourceRecordsOperationLifecycle proves that every resource
// lifecycle operation is recorded and completed through OperationService
// (roadmap: persist PROVISIONING, create Operation, invoke plugin).
func TestStartResourceRecordsOperationLifecycle(t *testing.T) {
	ctx := context.Background()
	resRepo := newMemoryResourceRepo()
	_ = resRepo.Create(ctx, &domain.Resource{
		ID: "orion-1", ProviderID: "prov-1", Kind: "orion.io/storage.volume",
		Version: "v1", State: domain.ResourceStatePending,
	})
	opRepo := newMemoryOperationRepo()
	opSvc := operationservice.NewOperationService(opRepo, resRepo)
	rt := NewResourceRuntime(resRepo, scriptedOperator{}, opSvc)

	if err := rt.StartResource(ctx, "orion-1", "create", []byte(`{"size":10}`), ""); err != nil {
		t.Fatalf("start: %v", err)
	}

	// The runtime derives the operation key when the caller has none.
	waitFor(t, func() bool {
		op, err := opSvc.GetByIdempotencyKey(ctx, "orion-1:create")
		return err == nil && op.State == domain.OperationStateSucceeded
	}, "operation was never recorded as SUCCEEDED")

	res, err := resRepo.Get(ctx, "orion-1")
	if err != nil {
		t.Fatalf("get resource: %v", err)
	}
	if res.State != domain.ResourceStateAvailable {
		t.Fatalf("expected AVAILABLE after successful create, got %s", res.State)
	}
}

// TestStartResourceRecordsFailure proves that a failing plugin invocation
// terminates the recorded operation and moves the resource to ERROR.
func TestStartResourceRecordsFailure(t *testing.T) {
	ctx := context.Background()
	resRepo := newMemoryResourceRepo()
	_ = resRepo.Create(ctx, &domain.Resource{
		ID: "orion-2", ProviderID: "prov-1", Kind: "orion.io/storage.volume",
		Version: "v1", State: domain.ResourceStatePending,
	})
	opRepo := newMemoryOperationRepo()
	opSvc := operationservice.NewOperationService(opRepo, resRepo)
	failing := scriptedOperator{err: fmt.Errorf("plugin unreachable")}
	rt := NewResourceRuntime(resRepo, failing, opSvc)

	if err := rt.StartResource(ctx, "orion-2", "create", nil, ""); err != nil {
		t.Fatalf("start: %v", err)
	}

	waitFor(t, func() bool {
		op, err := opSvc.GetByIdempotencyKey(ctx, "orion-2:create")
		return err == nil && op.State == domain.OperationStateFailed
	}, "operation was never recorded as FAILED")

	res, err := resRepo.Get(ctx, "orion-2")
	if err != nil {
		t.Fatalf("get resource: %v", err)
	}
	if res.State != domain.ResourceStateError {
		t.Fatalf("expected ERROR after failed create, got %s", res.State)
	}
}

// entryOfType returns the first pending outbox entry of the given type.
func entryOfType(t *testing.T, outbox *events.MemoryOutbox, eventType string) *events.Event {
	t.Helper()
	entries, err := outbox.ClaimPending(context.Background(), 32)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	for _, entry := range entries {
		if entry.Event.Type == eventType {
			return entry.Event
		}
	}
	return nil
}

// TestRunResourceOperationEmitsLifecycleEvents proves the runtime emits
// operation.completed (success and failure) plus resource.created on a
// successful create, all through the outbox with the derived NATS subject.
func TestRunResourceOperationEmitsLifecycleEvents(t *testing.T) {
	ctx := context.Background()
	resRepo := newMemoryResourceRepo()
	_ = resRepo.Create(ctx, &domain.Resource{
		ID: "orion-3", ProviderID: "prov-1", Kind: "orion.io/storage.volume",
		Version: "v1", State: domain.ResourceStatePending,
		TenantID: "tenant-1", ProjectID: "project-1",
	})
	opRepo := newMemoryOperationRepo()
	opSvc := operationservice.NewOperationService(opRepo, resRepo)
	outbox := events.NewMemoryOutbox()
	rt := NewResourceRuntime(resRepo, scriptedOperator{}, opSvc, events.NewEmitter(outbox))

	if err := rt.StartResource(ctx, "orion-3", "create", []byte(`{"size":10}`), ""); err != nil {
		t.Fatalf("start: %v", err)
	}

	waitFor(t, func() bool {
		return entryOfType(t, outbox, events.KindOperationCompleted) != nil
	}, "operation.completed was never enqueued")

	completed := entryOfType(t, outbox, events.KindOperationCompleted)
	if completed == nil {
		t.Fatal("operation.completed missing")
	}
	if completed.Source != events.SourceCore || completed.Version != events.Version {
		t.Fatalf("envelope context wrong: %+v", completed)
	}
	if completed.CorrelationID != "orion-3:create" {
		t.Fatalf("correlationId = %q, want the derived operation key", completed.CorrelationID)
	}
	var completedData map[string]any
	if err := json.Unmarshal(completed.Data, &completedData); err != nil {
		t.Fatalf("operation.completed data: %v", err)
	}
	if completedData["state"] != "succeeded" || completedData["operationId"] == "" || completedData["operationId"] == nil {
		t.Fatalf("operation.completed data = %v, want operationId + state succeeded", completedData)
	}

	created := entryOfType(t, outbox, events.KindResourceCreated)
	if created == nil {
		t.Fatal("resource.created was never enqueued on successful create")
	}
	var createdData map[string]any
	if err := json.Unmarshal(created.Data, &createdData); err != nil {
		t.Fatalf("resource.created data: %v", err)
	}
	if createdData["state"] != string(domain.ResourceStateAvailable) {
		t.Fatalf("resource.created state = %v, want AVAILABLE", createdData["state"])
	}
	if got := events.SubjectFor(events.KindOperationCompleted); got != "orion.event.operation.completed.v1" {
		t.Fatalf("unexpected subject derivation: %s", got)
	}
}

// TestRunResourceOperationEmitsFailureEvent proves a failing invocation still
// terminates with operation.completed carrying state failed.
func TestRunResourceOperationEmitsFailureEvent(t *testing.T) {
	ctx := context.Background()
	resRepo := newMemoryResourceRepo()
	_ = resRepo.Create(ctx, &domain.Resource{
		ID: "orion-4", ProviderID: "prov-1", Kind: "orion.io/storage.volume",
		Version: "v1", State: domain.ResourceStatePending,
	})
	opRepo := newMemoryOperationRepo()
	opSvc := operationservice.NewOperationService(opRepo, resRepo)
	outbox := events.NewMemoryOutbox()
	rt := NewResourceRuntime(resRepo, scriptedOperator{err: fmt.Errorf("plugin unreachable")}, opSvc, events.NewEmitter(outbox))

	if err := rt.StartResource(ctx, "orion-4", "create", nil, ""); err != nil {
		t.Fatalf("start: %v", err)
	}

	waitFor(t, func() bool {
		return entryOfType(t, outbox, events.KindOperationCompleted) != nil
	}, "operation.completed was never enqueued for the failed run")

	completed := entryOfType(t, outbox, events.KindOperationCompleted)
	var data map[string]any
	if err := json.Unmarshal(completed.Data, &data); err != nil {
		t.Fatalf("operation.completed data: %v", err)
	}
	if data["state"] != "failed" {
		t.Fatalf("state = %v, want failed", data["state"])
	}
	if data["error"] == nil || data["error"] == "" {
		t.Fatalf("failed operation.completed must carry the error, got %v", data)
	}
}
