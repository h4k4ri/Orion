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
	"github.com/horizon/orion/core/ports"
	operationservice "github.com/horizon/orion/core/services/operation"
)

func newOperationServiceForRuntime(opRepo ports.OperationRepository, resRepo ports.ResourceRepository) *operationservice.OperationService {
	return operationservice.NewOperationService(opRepo, resRepo)
}

type holdingOperator struct {
	release chan struct{}
}

func newHoldingOperator() *holdingOperator {
	return &holdingOperator{release: make(chan struct{})}
}

func (h *holdingOperator) InvokeResource(ctx context.Context, providerID, operation string, input json.RawMessage) (*InvokeResult, error) {
	select {
	case <-h.release:
		return &InvokeResult{Success: true, Output: json.RawMessage(`{"ok":true}`)}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type updateFailingRepo struct {
	*memoryResourceRepo
	mu        sync.Mutex
	updates   int
	failAfter int
}

func (r *updateFailingRepo) Update(ctx context.Context, res *domain.Resource) error {
	r.mu.Lock()
	r.updates++
	failed := r.updates > r.failAfter
	r.mu.Unlock()
	if failed {
		return fmt.Errorf("write failed")
	}
	return r.memoryResourceRepo.Update(ctx, res)
}

type faultyOperationRepo struct {
	*memoryOperationRepo
	createErr error
	updateErr error
}

func (r *faultyOperationRepo) Create(ctx context.Context, op *domain.Operation) error {
	if r.createErr != nil {
		return r.createErr
	}
	return r.memoryOperationRepo.Create(ctx, op)
}

func (r *faultyOperationRepo) Update(ctx context.Context, op *domain.Operation) error {
	if r.updateErr != nil {
		return r.updateErr
	}
	return r.memoryOperationRepo.Update(ctx, op)
}

type awareOperator struct {
	mu       sync.Mutex
	used     bool
	kind     string
	version  string
	resource string
}

func (a *awareOperator) InvokeResource(ctx context.Context, providerID, operation string, input json.RawMessage) (*InvokeResult, error) {
	return &InvokeResult{Success: true, Output: json.RawMessage(`{"path":"provider"}`)}, nil
}

func (a *awareOperator) InvokeResourceForResource(ctx context.Context, resource *domain.Resource, operation string, input json.RawMessage) (*InvokeResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.used = true
	a.kind = resource.Kind
	a.version = resource.Version
	a.resource = resource.ID
	return &InvokeResult{Success: true, Output: json.RawMessage(`{"path":"resource"}`)}, nil
}

func (a *awareOperator) snapshot() (bool, string, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.used, a.kind, a.version
}

func TestStartResourceRejectsConcurrentOperation(t *testing.T) {
	ctx := context.Background()
	repo := newMemoryResourceRepo()
	_ = repo.Create(ctx, &domain.Resource{ID: "orion-1", ProviderID: "prov-1", State: domain.ResourceStatePending})
	operator := newHoldingOperator()
	t.Cleanup(func() { close(operator.release) })
	rt := NewResourceRuntime(repo, operator, nil)

	if err := rt.StartResource(ctx, "orion-1", "create", nil, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := rt.StartResource(ctx, "orion-1", "create", nil, ""); err == nil {
		t.Fatal("a second operation on the same resource must be rejected")
	}

	if running, ok := rt.GetRunning(ctx, "orion-1"); !ok || running.Operation != "create" {
		t.Fatalf("running operation not tracked: %+v ok=%v", running, ok)
	}
	if listed := rt.ListRunning(ctx); len(listed) != 1 {
		t.Fatalf("list running returned %d, want 1", len(listed))
	}

	if err := rt.StopResource(ctx, "orion-1"); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if _, ok := rt.GetRunning(ctx, "orion-1"); ok {
		t.Fatal("stopped operation must not be tracked")
	}
	if err := rt.StopResource(ctx, "orion-1"); err == nil {
		t.Fatal("stopping an unknown operation must fail")
	}
}

func TestStartResourceUnknownResourceEmitsFailure(t *testing.T) {
	ctx := context.Background()
	repo := newMemoryResourceRepo()
	outbox := events.NewMemoryOutbox()
	rt := NewResourceRuntime(repo, scriptedOperator{}, nil, events.NewEmitter(outbox))

	if err := rt.StartResource(ctx, "missing", "create", nil, "key-1"); err != nil {
		t.Fatalf("start: %v", err)
	}

	waitFor(t, func() bool {
		return entryOfType(t, outbox, events.KindOperationCompleted) != nil
	}, "operation.completed was never enqueued")

	completed := entryOfType(t, outbox, events.KindOperationCompleted)
	var data map[string]any
	if err := json.Unmarshal(completed.Data, &data); err != nil {
		t.Fatalf("event data: %v", err)
	}
	if data["state"] != "failed" || data["error"] == nil {
		t.Fatalf("unexpected failure event: %v", data)
	}
	if completed.CorrelationID != "key-1" {
		t.Fatalf("correlation id = %q, want key-1", completed.CorrelationID)
	}
}

func TestRunResourceOperationWithoutOperationService(t *testing.T) {
	ctx := context.Background()
	repo := newMemoryResourceRepo()
	_ = repo.Create(ctx, &domain.Resource{ID: "orion-1", ProviderID: "prov-1", Kind: "orion.io/storage.volume", State: domain.ResourceStatePending})
	outbox := events.NewMemoryOutbox()
	rt := NewResourceRuntime(repo, scriptedOperator{}, nil, events.NewEmitter(outbox))

	if err := rt.StartResource(ctx, "orion-1", "create", nil, ""); err != nil {
		t.Fatalf("create: %v", err)
	}
	waitFor(t, func() bool {
		res, err := repo.Get(ctx, "orion-1")
		return err == nil && res.State == domain.ResourceStateAvailable
	}, "create never completed")

	if err := rt.StartResource(ctx, "orion-1", "delete", nil, ""); err != nil {
		t.Fatalf("delete: %v", err)
	}
	waitFor(t, func() bool {
		res, err := repo.Get(ctx, "orion-1")
		return err == nil && res.State == domain.ResourceStateDeleted
	}, "delete never completed")
	res, err := repo.Get(ctx, "orion-1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if res.DeletedAt == nil {
		t.Fatal("deleted resource must record DeletedAt")
	}
	waitFor(t, func() bool {
		return entryOfType(t, outbox, events.KindResourceDeleted) != nil
	}, "resource.deleted was never enqueued")
}

func TestRunResourceOperationUsesResourceAwareOperator(t *testing.T) {
	ctx := context.Background()
	repo := newMemoryResourceRepo()
	_ = repo.Create(ctx, &domain.Resource{
		ID: "orion-1", ProviderID: "prov-1",
		Kind: "orion.io/storage.volume", Version: "v2", State: domain.ResourceStatePending,
	})
	operator := &awareOperator{}
	rt := NewResourceRuntime(repo, operator, nil)

	if err := rt.StartResource(ctx, "orion-1", "create", nil, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor(t, func() bool {
		res, err := repo.Get(ctx, "orion-1")
		return err == nil && res.State == domain.ResourceStateAvailable
	}, "create never completed")

	used, kind, version := operator.snapshot()
	if !used || kind != "orion.io/storage.volume" || version != "v2" {
		t.Fatalf("resource-aware path not used: used=%v kind=%s version=%s", used, kind, version)
	}
}

func TestRunResourceOperationFailsWhenProvisioningStateCannotBePersisted(t *testing.T) {
	ctx := context.Background()
	repo := &updateFailingRepo{memoryResourceRepo: newMemoryResourceRepo(), failAfter: 0}
	_ = repo.memoryResourceRepo.Create(ctx, &domain.Resource{ID: "orion-1", ProviderID: "prov-1", State: domain.ResourceStatePending})
	opRepo := newMemoryOperationRepo()
	rt := NewResourceRuntime(repo, scriptedOperator{}, newOperationServiceForRuntime(opRepo, repo))

	if err := rt.StartResource(ctx, "orion-1", "create", nil, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor(t, func() bool {
		op, err := opRepo.GetByIdempotencyKey(ctx, "orion-1:create")
		return err == nil && op.State == domain.OperationStateFailed
	}, "operation was not marked failed when the provisioning state could not be persisted")
}

func TestRunResourceOperationContinuesWithoutOperationRecord(t *testing.T) {
	ctx := context.Background()
	repo := newMemoryResourceRepo()
	_ = repo.Create(ctx, &domain.Resource{ID: "orion-1", ProviderID: "prov-1", State: domain.ResourceStatePending})
	opRepo := &faultyOperationRepo{memoryOperationRepo: newMemoryOperationRepo(), createErr: fmt.Errorf("insert failed")}
	rt := NewResourceRuntime(repo, scriptedOperator{}, newOperationServiceForRuntime(opRepo, repo))

	if err := rt.StartResource(ctx, "orion-1", "create", nil, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor(t, func() bool {
		res, err := repo.Get(ctx, "orion-1")
		return err == nil && res.State == domain.ResourceStateAvailable
	}, "create never completed despite the operation record failing")
	if _, err := opRepo.GetByIdempotencyKey(ctx, "orion-1:create"); err == nil {
		t.Fatal("no operation record must exist when creation fails")
	}
}

func TestRunResourceOperationSurvivesOperationLifecycleFailures(t *testing.T) {
	ctx := context.Background()
	repo := newMemoryResourceRepo()
	_ = repo.Create(ctx, &domain.Resource{ID: "orion-1", ProviderID: "prov-1", State: domain.ResourceStatePending})
	opRepo := &faultyOperationRepo{memoryOperationRepo: newMemoryOperationRepo(), updateErr: fmt.Errorf("update failed")}
	rt := NewResourceRuntime(repo, scriptedOperator{}, newOperationServiceForRuntime(opRepo, repo))

	if err := rt.StartResource(ctx, "orion-1", "create", nil, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor(t, func() bool {
		res, err := repo.Get(ctx, "orion-1")
		return err == nil && res.State == domain.ResourceStateAvailable
	}, "create never completed despite operation lifecycle failures")

	op, err := opRepo.GetByIdempotencyKey(ctx, "orion-1:create")
	if err != nil {
		t.Fatalf("operation record: %v", err)
	}
	if op.State != domain.OperationStatePending {
		t.Fatalf("operation state = %s, want PENDING (start update failed)", op.State)
	}
}

func TestRunResourceOperationRecordsPluginFailure(t *testing.T) {
	ctx := context.Background()
	repo := newMemoryResourceRepo()
	_ = repo.Create(ctx, &domain.Resource{ID: "orion-1", ProviderID: "prov-1", State: domain.ResourceStatePending})
	opRepo := newMemoryOperationRepo()
	outbox := events.NewMemoryOutbox()
	operator := scriptedOperator{result: &InvokeResult{Success: false, ErrorCode: "PLUGIN_ERROR", ErrorMsg: "disk full"}}
	rt := NewResourceRuntime(repo, operator, newOperationServiceForRuntime(opRepo, repo), events.NewEmitter(outbox))

	if err := rt.StartResource(ctx, "orion-1", "create", nil, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor(t, func() bool {
		op, err := opRepo.GetByIdempotencyKey(ctx, "orion-1:create")
		return err == nil && op.State == domain.OperationStateFailed
	}, "operation was not marked failed")

	res, err := repo.Get(ctx, "orion-1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if res.State != domain.ResourceStateError {
		t.Fatalf("resource state = %s, want ERROR", res.State)
	}

	waitFor(t, func() bool {
		return entryOfType(t, outbox, events.KindOperationCompleted) != nil
	}, "operation.completed was never enqueued")
	completed := entryOfType(t, outbox, events.KindOperationCompleted)
	var data map[string]any
	if err := json.Unmarshal(completed.Data, &data); err != nil {
		t.Fatalf("event data: %v", err)
	}
	if data["error"] != "disk full" || data["state"] != "failed" {
		t.Fatalf("unexpected failure event: %v", data)
	}
}

func TestGetRunningAndListRunningAreEmptyAfterCompletion(t *testing.T) {
	ctx := context.Background()
	repo := newMemoryResourceRepo()
	_ = repo.Create(ctx, &domain.Resource{ID: "orion-1", ProviderID: "prov-1", State: domain.ResourceStatePending})
	rt := NewResourceRuntime(repo, scriptedOperator{}, nil)

	if err := rt.StartResource(ctx, "orion-1", "create", nil, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor(t, func() bool {
		_, ok := rt.GetRunning(ctx, "orion-1")
		return !ok
	}, "completed operation remained in the running map")
	if listed := rt.ListRunning(ctx); len(listed) != 0 {
		t.Fatalf("list running returned %d, want 0", len(listed))
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		res, err := repo.Get(ctx, "orion-1")
		if err == nil && res.State == domain.ResourceStateAvailable {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("create never completed")
}
