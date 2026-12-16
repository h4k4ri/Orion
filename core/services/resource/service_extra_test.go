package service

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/horizon/orion/core/domain"
	"github.com/horizon/orion/core/events"
	"github.com/horizon/orion/core/runtime"
	operationservice "github.com/horizon/orion/core/services/operation"
)

type faultResourceRepo struct {
	*memoryResourceRepo
	createErr error
	updateErr error
	getErr    error
	listErr   error
	list      []*domain.Resource
}

func newFaultResourceRepo() *faultResourceRepo {
	return &faultResourceRepo{memoryResourceRepo: newMemoryResourceRepo()}
}

func (r *faultResourceRepo) Create(ctx context.Context, res *domain.Resource) error {
	if r.createErr != nil {
		return r.createErr
	}
	return r.memoryResourceRepo.Create(ctx, res)
}

func (r *faultResourceRepo) Update(ctx context.Context, res *domain.Resource) error {
	if r.updateErr != nil {
		return r.updateErr
	}
	return r.memoryResourceRepo.Update(ctx, res)
}

func (r *faultResourceRepo) Get(ctx context.Context, id string) (*domain.Resource, error) {
	if r.getErr != nil {
		return nil, r.getErr
	}
	return r.memoryResourceRepo.Get(ctx, id)
}

func (r *faultResourceRepo) List(ctx context.Context, tenantID, projectID string) ([]*domain.Resource, error) {
	if r.listErr != nil {
		return nil, r.listErr
	}
	return r.list, nil
}

type faultProviderRepo struct {
	getErr error
}

func (r *faultProviderRepo) Create(ctx context.Context, p *domain.Provider) error { return nil }
func (r *faultProviderRepo) Get(ctx context.Context, id string) (*domain.Provider, error) {
	if r.getErr != nil {
		return nil, r.getErr
	}
	return &domain.Provider{ProviderID: id, PluginID: "plugin-1"}, nil
}
func (r *faultProviderRepo) Update(ctx context.Context, p *domain.Provider) error { return nil }
func (r *faultProviderRepo) Delete(ctx context.Context, id string) error          { return nil }
func (r *faultProviderRepo) List(ctx context.Context) ([]*domain.Provider, error) {
	return nil, nil
}
func (r *faultProviderRepo) ListByPlugin(ctx context.Context, pluginID string) ([]*domain.Provider, error) {
	return nil, nil
}

type faultOperationRepo struct {
	*memoryOperationRepo
	createErr error
	updateErr error
}

func newFaultOperationRepo() *faultOperationRepo {
	return &faultOperationRepo{memoryOperationRepo: newMemoryOperationRepo()}
}

func (r *faultOperationRepo) Create(ctx context.Context, op *domain.Operation) error {
	if r.createErr != nil {
		return r.createErr
	}
	return r.memoryOperationRepo.Create(ctx, op)
}

func (r *faultOperationRepo) Update(ctx context.Context, op *domain.Operation) error {
	if r.updateErr != nil {
		return r.updateErr
	}
	return r.memoryOperationRepo.Update(ctx, op)
}

type blockingOperator struct {
	release chan struct{}
}

func newBlockingOperator() *blockingOperator {
	return &blockingOperator{release: make(chan struct{})}
}

func (b *blockingOperator) InvokeResource(ctx context.Context, providerID, operation string, input json.RawMessage) (*runtime.InvokeResult, error) {
	select {
	case <-b.release:
		return &runtime.InvokeResult{Success: true, Output: json.RawMessage(`{"ok":true}`)}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (b *blockingOperator) close() { close(b.release) }

type failingOutbox struct{}

func (failingOutbox) Enqueue(ctx context.Context, event *events.Event) error {
	return fmt.Errorf("outbox unavailable")
}
func (failingOutbox) ClaimPending(ctx context.Context, limit int) ([]*events.OutboxEntry, error) {
	return nil, nil
}
func (failingOutbox) MarkPublished(ctx context.Context, id string) error         { return nil }
func (failingOutbox) MarkFailed(ctx context.Context, id string, err error) error { return nil }

func newResourceServiceFixture() (*faultResourceRepo, *faultProviderRepo, *faultOperationRepo, *runtime.ResourceRuntime, *ResourceService) {
	resRepo := newFaultResourceRepo()
	provRepo := &faultProviderRepo{}
	opRepo := newFaultOperationRepo()
	opSvc := operationservice.NewOperationService(opRepo, resRepo)
	rt := runtime.NewResourceRuntime(resRepo, succeedingOperator{}, opSvc)
	return resRepo, provRepo, opRepo, rt, NewResourceService(resRepo, provRepo, rt, opSvc)
}

func validCreateRequest(key string) *CreateResourceRequest {
	return &CreateResourceRequest{
		TenantID:       "tenant-1",
		ProjectID:      "project-1",
		Kind:           "orion.io/storage.volume",
		Version:        "v1",
		ProviderID:     "prov-1",
		DesiredSpec:    json.RawMessage(`{"size":10}`),
		IdempotencyKey: key,
	}
}

func TestCreateResourceRequiresProvider(t *testing.T) {
	_, provRepo, _, _, svc := newResourceServiceFixture()
	provRepo.getErr = fmt.Errorf("provider not found")

	if _, err := svc.CreateResource(context.Background(), validCreateRequest("")); err == nil {
		t.Fatal("create without a provider must fail")
	}
}

func TestCreateResourcePropagatesRepositoryErrors(t *testing.T) {
	ctx := context.Background()

	resRepo, _, _, _, svc := newResourceServiceFixture()
	resRepo.createErr = fmt.Errorf("insert failed")
	if _, err := svc.CreateResource(ctx, validCreateRequest("")); err == nil {
		t.Fatal("create must surface the resource repository error")
	}

	_, _, opRepo, _, svc := newResourceServiceFixture()
	opRepo.createErr = fmt.Errorf("operation insert failed")
	if _, err := svc.CreateResource(ctx, validCreateRequest("")); err == nil {
		t.Fatal("create must surface the operation repository error")
	}
}

func TestCreateResourceWithoutOperations(t *testing.T) {
	ctx := context.Background()
	resRepo := newFaultResourceRepo()
	provRepo := &faultProviderRepo{}
	rt := runtime.NewResourceRuntime(resRepo, succeedingOperator{}, nil)
	svc := NewResourceService(resRepo, provRepo, rt, nil)

	resp, err := svc.CreateResource(ctx, validCreateRequest(""))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if resp.OperationID != "" {
		t.Fatalf("operation id = %q, want empty without an operation service", resp.OperationID)
	}
	waitFor(t, func() bool {
		res, err := resRepo.Get(ctx, resp.ID)
		return err == nil && res.State == domain.ResourceStateAvailable
	}, "resource was not provisioned without an operation service")
}

func TestCreateResourceEnqueueFailureIsLogged(t *testing.T) {
	ctx := context.Background()
	resRepo := newFaultResourceRepo()
	provRepo := &faultProviderRepo{}
	opSvc := operationservice.NewOperationService(newFaultOperationRepo(), resRepo)
	emitter := events.NewEmitter(failingOutbox{})
	rt := runtime.NewResourceRuntime(resRepo, succeedingOperator{}, opSvc)
	svc := NewResourceService(resRepo, provRepo, rt, opSvc, emitter)

	if _, err := svc.CreateResource(ctx, validCreateRequest("")); err != nil {
		t.Fatalf("create must succeed when the outbox is unavailable: %v", err)
	}
}

func TestGetResource(t *testing.T) {
	ctx := context.Background()
	resRepo, _, _, _, svc := newResourceServiceFixture()
	_ = resRepo.Create(ctx, &domain.Resource{ID: "orion-1", TenantID: "tenant-1", State: domain.ResourceStateAvailable})

	got, err := svc.GetResource(ctx, "orion-1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.ID != "orion-1" || got.State != string(domain.ResourceStateAvailable) {
		t.Fatalf("unexpected response: %+v", got)
	}
	if _, err := svc.GetResource(ctx, "missing"); err == nil {
		t.Fatal("get of an unknown resource must fail")
	}
}

func TestDeleteResourceGuards(t *testing.T) {
	ctx := context.Background()
	resRepo, _, _, _, svc := newResourceServiceFixture()

	if err := svc.DeleteResource(ctx, "missing"); err == nil {
		t.Fatal("delete of an unknown resource must fail")
	}

	for _, state := range []domain.ResourceState{domain.ResourceStateDeleting, domain.ResourceStateDeleted} {
		id := "orion-" + string(state)
		_ = resRepo.Create(ctx, &domain.Resource{ID: id, State: state})
		if err := svc.DeleteResource(ctx, id); err == nil {
			t.Fatalf("delete of a %s resource must fail", state)
		}
	}

	_ = resRepo.Create(ctx, &domain.Resource{ID: "orion-update-fail", State: domain.ResourceStateAvailable})
	resRepo.updateErr = fmt.Errorf("write failed")
	if err := svc.DeleteResource(ctx, "orion-update-fail"); err == nil {
		t.Fatal("delete must surface the repository error")
	}
}

func TestDeleteResourceFailsWhenOperationAlreadyRunning(t *testing.T) {
	ctx := context.Background()
	resRepo := newFaultResourceRepo()
	provRepo := &faultProviderRepo{}
	operator := newBlockingOperator()
	t.Cleanup(operator.close)
	rt := runtime.NewResourceRuntime(resRepo, operator, nil)
	svc := NewResourceService(resRepo, provRepo, rt, nil)

	_ = resRepo.Create(ctx, &domain.Resource{ID: "orion-busy", State: domain.ResourceStateAvailable})
	if err := rt.StartResource(ctx, "orion-busy", "hold", nil, ""); err != nil {
		t.Fatalf("hold: %v", err)
	}

	if err := svc.DeleteResource(ctx, "orion-busy"); err == nil {
		t.Fatal("delete must fail while another operation is running")
	}
}

func TestListResources(t *testing.T) {
	ctx := context.Background()
	resRepo, _, _, _, svc := newResourceServiceFixture()
	resRepo.list = []*domain.Resource{
		{ID: "orion-1", State: domain.ResourceStateAvailable},
		{ID: "orion-2", State: domain.ResourceStateError},
	}

	got, err := svc.ListResources(ctx, "tenant-1", "project-1")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(got) != 2 || got[0].ID != "orion-1" || got[1].State != string(domain.ResourceStateError) {
		t.Fatalf("unexpected list: %+v", got)
	}

	resRepo.listErr = fmt.Errorf("query failed")
	if _, err := svc.ListResources(ctx, "tenant-1", "project-1"); err == nil {
		t.Fatal("list must surface the repository error")
	}
}

func TestUpdateResourceGuards(t *testing.T) {
	ctx := context.Background()
	resRepo, _, _, _, svc := newResourceServiceFixture()

	if _, err := svc.UpdateResource(ctx, "missing", json.RawMessage(`{}`)); err == nil {
		t.Fatal("update of an unknown resource must fail")
	}

	_ = resRepo.Create(ctx, &domain.Resource{ID: "orion-pending", State: domain.ResourceStatePending})
	if _, err := svc.UpdateResource(ctx, "orion-pending", json.RawMessage(`{}`)); err == nil {
		t.Fatal("update of a non-AVAILABLE resource must fail")
	}

	_ = resRepo.Create(ctx, &domain.Resource{ID: "orion-available", State: domain.ResourceStateAvailable})
	resRepo.updateErr = fmt.Errorf("write failed")
	if _, err := svc.UpdateResource(ctx, "orion-available", json.RawMessage(`{}`)); err == nil {
		t.Fatal("update must surface the repository error")
	}
}

func TestUpdateResourceStartsOperation(t *testing.T) {
	ctx := context.Background()
	resRepo, _, _, _, svc := newResourceServiceFixture()
	_ = resRepo.Create(ctx, &domain.Resource{ID: "orion-upd", State: domain.ResourceStateAvailable, Generation: 1})

	resp, err := svc.UpdateResource(ctx, "orion-upd", json.RawMessage(`{"size":20}`))
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if resp.State != string(domain.ResourceStateUpdating) || resp.Generation != 2 {
		t.Fatalf("unexpected response: %+v", resp)
	}

	waitFor(t, func() bool {
		res, err := resRepo.Get(ctx, "orion-upd")
		return err == nil && res.State == domain.ResourceStateAvailable
	}, "update never completed")
}

func TestUpdateResourceFailsWhenOperationAlreadyRunning(t *testing.T) {
	ctx := context.Background()
	resRepo := newFaultResourceRepo()
	provRepo := &faultProviderRepo{}
	operator := newBlockingOperator()
	t.Cleanup(operator.close)
	rt := runtime.NewResourceRuntime(resRepo, operator, nil)
	svc := NewResourceService(resRepo, provRepo, rt, nil)

	_ = resRepo.Create(ctx, &domain.Resource{ID: "orion-busy", State: domain.ResourceStateAvailable})
	if err := rt.StartResource(ctx, "orion-busy", "hold", nil, ""); err != nil {
		t.Fatalf("hold: %v", err)
	}
	available, err := resRepo.Get(ctx, "orion-busy")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	available.State = domain.ResourceStateAvailable
	if err := resRepo.Update(ctx, available); err != nil {
		t.Fatalf("reset state: %v", err)
	}

	if _, err := svc.UpdateResource(ctx, "orion-busy", json.RawMessage(`{}`)); err == nil {
		t.Fatal("update must fail while another operation is running")
	}
}

func TestUpdateResourceEmitsUpdatedEvent(t *testing.T) {
	ctx := context.Background()
	resRepo := newFaultResourceRepo()
	provRepo := &faultProviderRepo{}
	opSvc := operationservice.NewOperationService(newFaultOperationRepo(), resRepo)
	outbox := events.NewMemoryOutbox()
	emitter := events.NewEmitter(outbox)
	rt := runtime.NewResourceRuntime(resRepo, succeedingOperator{}, opSvc, emitter)
	svc := NewResourceService(resRepo, provRepo, rt, opSvc, emitter)

	_ = resRepo.Create(ctx, &domain.Resource{ID: "orion-upd", State: domain.ResourceStateAvailable, Generation: 1})
	if _, err := svc.UpdateResource(ctx, "orion-upd", json.RawMessage(`{"size":20}`)); err != nil {
		t.Fatalf("update: %v", err)
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		entries, err := outbox.ClaimPending(ctx, 32)
		if err != nil {
			t.Fatalf("claim: %v", err)
		}
		for _, entry := range entries {
			if entry.Event.Type == events.KindResourceUpdated && entry.Event.ResourceID == "orion-upd" {
				return
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("resource.updated was never enqueued")
}
