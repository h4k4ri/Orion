package memory

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/horizon/orion/core/domain"
)

func TestResourceRepositoryRoundtrip(t *testing.T) {
	ctx := context.Background()
	repo := NewResourceRepository()

	res := &domain.Resource{
		ID:          "orion-res-1",
		TenantID:    "tenant-a",
		ProjectID:   "project-1",
		Kind:        "orion.io/test.widget",
		Version:     "v1",
		ProviderID:  "prov-1",
		State:       domain.ResourceStatePending,
		DesiredSpec: []byte(`{"size":1}`),
		Generation:  1,
	}
	if err := repo.Create(ctx, res); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := repo.Create(ctx, res); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate create: got %v, want ErrAlreadyExists", err)
	}

	got, err := repo.Get(ctx, "orion-res-1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Kind != "orion.io/test.widget" || got.State != domain.ResourceStatePending {
		t.Fatalf("unexpected resource: %+v", got)
	}
	if string(got.DesiredSpec) != `{"size":1}` {
		t.Fatalf("spec not preserved: %s", got.DesiredSpec)
	}

	// Getters hand out clones: mutating the result must not touch the store.
	got.DesiredSpec[0] = 'X'
	got.State = domain.ResourceStateError
	again, err := repo.Get(ctx, "orion-res-1")
	if err != nil {
		t.Fatalf("get after mutation: %v", err)
	}
	if string(again.DesiredSpec) != `{"size":1}` || again.State != domain.ResourceStatePending {
		t.Fatalf("store mutated through returned value: %+v", again)
	}

	listed, err := repo.List(ctx, "tenant-a", "project-1")
	if err != nil || len(listed) != 1 {
		t.Fatalf("list: %v (len=%d)", err, len(listed))
	}
	if other, err := repo.List(ctx, "tenant-a", "other"); err != nil || len(other) != 0 {
		t.Fatalf("list other project: %v (len=%d)", err, len(other))
	}
	byKind, err := repo.ListByKind(ctx, "orion.io/test.widget", "v1")
	if err != nil || len(byKind) != 1 {
		t.Fatalf("list by kind: %v (len=%d)", err, len(byKind))
	}
	all, err := repo.ListAll(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("list all: %v (len=%d)", err, len(all))
	}

	again.State = domain.ResourceStateAvailable
	again.Generation = 2
	if err := repo.Update(ctx, again); err != nil {
		t.Fatalf("update: %v", err)
	}
	updated, _ := repo.Get(ctx, "orion-res-1")
	if updated.State != domain.ResourceStateAvailable || updated.Generation != 2 {
		t.Fatalf("update not persisted: %+v", updated)
	}
	if err := repo.Update(ctx, &domain.Resource{ID: "missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing: got %v, want ErrNotFound", err)
	}

	if err := repo.Delete(ctx, "orion-res-1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := repo.Get(ctx, "orion-res-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get deleted: got %v, want ErrNotFound", err)
	}
	if err := repo.Delete(ctx, "orion-res-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing: got %v, want ErrNotFound", err)
	}
}

func TestOperationRepositoryRoundtrip(t *testing.T) {
	ctx := context.Background()
	repo := NewOperationRepository()

	op := &domain.Operation{
		OperationID:    "op-1",
		IdempotencyKey: "idem-1",
		TenantID:       "tenant-a",
		ProjectID:      "project-1",
		Resource:       "orion-res-1",
		OperationName:  "create",
		State:          domain.OperationStatePending,
		MaxAttempts:    1,
	}
	if err := repo.Create(ctx, op); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := repo.Create(ctx, op); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate create: got %v, want ErrAlreadyExists", err)
	}

	got, err := repo.Get(ctx, "op-1")
	if err != nil || got.OperationName != "create" {
		t.Fatalf("get: %v (%+v)", err, got)
	}
	byKey, err := repo.GetByIdempotencyKey(ctx, "idem-1")
	if err != nil || byKey.OperationID != "op-1" {
		t.Fatalf("get by idempotency key: %v", err)
	}
	if _, err := repo.GetByIdempotencyKey(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get by missing key: got %v, want ErrNotFound", err)
	}
	if _, err := repo.Get(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get missing: got %v, want ErrNotFound", err)
	}

	byResource, err := repo.ListByResource(ctx, "orion-res-1")
	if err != nil || len(byResource) != 1 {
		t.Fatalf("list by resource: %v (len=%d)", err, len(byResource))
	}

	got.State = domain.OperationStateRunning
	if err := repo.Update(ctx, got); err != nil {
		t.Fatalf("update: %v", err)
	}
	updated, _ := repo.Get(ctx, "op-1")
	if updated.State != domain.OperationStateRunning {
		t.Fatalf("update not persisted: %+v", updated)
	}
	if err := repo.Update(ctx, &domain.Operation{OperationID: "missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing: got %v, want ErrNotFound", err)
	}
}

func TestProviderRepositoryRoundtrip(t *testing.T) {
	ctx := context.Background()
	repo := NewProviderRepository()

	prov := &domain.Provider{
		ProviderID:          "prov-1",
		PluginID:            "plugin-1",
		NodeID:              "node-1",
		Endpoint:            "127.0.0.1:9000",
		Config:              []byte(`{"key":"value"}`),
		AdministrativeState: domain.ProviderStateEnabled,
		HealthState:         domain.HealthStateUnknown,
		Generation:          1,
	}
	if err := repo.Create(ctx, prov); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := repo.Create(ctx, prov); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate create: got %v, want ErrAlreadyExists", err)
	}

	got, err := repo.Get(ctx, "prov-1")
	if err != nil || got.PluginID != "plugin-1" {
		t.Fatalf("get: %v (%+v)", err, got)
	}
	// Clone semantics: editing the returned config must not leak into the store.
	got.Config[1] = 'X'
	again, _ := repo.Get(ctx, "prov-1")
	if string(again.Config) != `{"key":"value"}` {
		t.Fatalf("store mutated through returned value: %s", again.Config)
	}

	all, err := repo.List(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("list: %v (len=%d)", err, len(all))
	}
	byPlugin, err := repo.ListByPlugin(ctx, "plugin-1")
	if err != nil || len(byPlugin) != 1 {
		t.Fatalf("list by plugin: %v (len=%d)", err, len(byPlugin))
	}
	if other, err := repo.ListByPlugin(ctx, "other"); err != nil || len(other) != 0 {
		t.Fatalf("list by other plugin: %v (len=%d)", err, len(other))
	}

	got.HealthState = domain.HealthStateHealthy
	if err := repo.Update(ctx, got); err != nil {
		t.Fatalf("update: %v", err)
	}
	if err := repo.Delete(ctx, "prov-1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := repo.Get(ctx, "prov-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get deleted: got %v, want ErrNotFound", err)
	}
	if err := repo.Delete(ctx, "prov-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing: got %v, want ErrNotFound", err)
	}
}

func TestRelationshipRepositoryRoundtrip(t *testing.T) {
	ctx := context.Background()
	repo := NewRelationshipRepository()

	rel := &domain.ResourceRelationship{
		ID:               "rel-1",
		RelationshipKind: "orion.io/storage.attachment",
		TenantID:         "tenant-a",
		ProjectID:        "project-1",
		SourceResourceID: "res-a",
		TargetResourceID: "res-b",
		State:            domain.RelationshipStatePending,
		Config:           []byte(`{"mode":"virtio"}`),
		Generation:       1,
	}
	if err := repo.Create(ctx, rel); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := repo.Create(ctx, rel); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate create: got %v, want ErrAlreadyExists", err)
	}

	got, err := repo.Get(ctx, "rel-1")
	if err != nil || got.State != domain.RelationshipStatePending {
		t.Fatalf("get: %v (%+v)", err, got)
	}
	got.Config[1] = 'X'
	again, _ := repo.Get(ctx, "rel-1")
	if string(again.Config) != `{"mode":"virtio"}` {
		t.Fatalf("store mutated through returned value: %s", again.Config)
	}

	listed, err := repo.List(ctx, "tenant-a", "project-1")
	if err != nil || len(listed) != 1 {
		t.Fatalf("list: %v (len=%d)", err, len(listed))
	}
	if other, err := repo.List(ctx, "tenant-b", "project-1"); err != nil || len(other) != 0 {
		t.Fatalf("list other tenant: %v (len=%d)", err, len(other))
	}

	got.State = domain.RelationshipStateActive
	if err := repo.Update(ctx, got); err != nil {
		t.Fatalf("update: %v", err)
	}
	if err := repo.Update(ctx, &domain.ResourceRelationship{ID: "missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing: got %v, want ErrNotFound", err)
	}
	if err := repo.Delete(ctx, "rel-1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := repo.Get(ctx, "rel-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get deleted: got %v, want ErrNotFound", err)
	}
}

func TestSagaExecutionRepositoryRoundtrip(t *testing.T) {
	ctx := context.Background()
	repo := NewSagaExecutionRepository()

	exec := &domain.RelationshipExecution{
		ExecutionID:    "exec-1",
		RelationshipID: "rel-1",
		Operation:      "attach",
		State:          domain.RelationshipStatePending,
	}
	if err := repo.CreateExecution(ctx, exec); err != nil {
		t.Fatalf("create execution: %v", err)
	}
	if err := repo.CreateExecution(ctx, exec); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate create execution: got %v, want ErrAlreadyExists", err)
	}

	step := &domain.SagaStepExecution{
		StepID:      "step-1",
		ExecutionID: "exec-1",
		StepIndex:   0,
		Role:        "source",
		Operation:   "prepare",
		Input:       []byte(`{"a":1}`),
		State:       domain.StepStatePending,
	}
	if err := repo.CreateStep(ctx, step); err != nil {
		t.Fatalf("create step: %v", err)
	}
	if err := repo.CreateStep(ctx, step); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate create step: got %v, want ErrAlreadyExists", err)
	}

	got, err := repo.GetExecution(ctx, "exec-1")
	if err != nil || got.Operation != "attach" {
		t.Fatalf("get execution: %v (%+v)", err, got)
	}
	if _, err := repo.GetExecution(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get missing execution: got %v, want ErrNotFound", err)
	}

	steps, err := repo.ListStepsByExecution(ctx, "exec-1")
	if err != nil || len(steps) != 1 {
		t.Fatalf("list steps: %v (len=%d)", err, len(steps))
	}
	steps[0].Input[1] = 'X'
	againSteps, _ := repo.ListStepsByExecution(ctx, "exec-1")
	if string(againSteps[0].Input) != `{"a":1}` {
		t.Fatalf("store mutated through returned value: %s", againSteps[0].Input)
	}

	steps[0].State = domain.StepStateSucceeded
	if err := repo.UpdateStep(ctx, steps[0]); err != nil {
		t.Fatalf("update step: %v", err)
	}
	if err := repo.UpdateStep(ctx, &domain.SagaStepExecution{StepID: "missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing step: got %v, want ErrNotFound", err)
	}

	got.State = domain.RelationshipStateActive
	if err := repo.UpdateExecution(ctx, got); err != nil {
		t.Fatalf("update execution: %v", err)
	}
	if err := repo.UpdateExecution(ctx, &domain.RelationshipExecution{ExecutionID: "missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing execution: got %v, want ErrNotFound", err)
	}
}

// TestRepositoriesConcurrentAccess hammers every store from several
// goroutines; the race detector is the real assertion here.
func TestRepositoriesConcurrentAccess(t *testing.T) {
	ctx := context.Background()
	resources := NewResourceRepository()
	operations := NewOperationRepository()
	providers := NewProviderRepository()
	relationships := NewRelationshipRepository()
	sagas := NewSagaExecutionRepository()

	const workers = 8
	const perWorker = 25

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				id := fmt.Sprintf("res-%d-%d", w, i)
				res := &domain.Resource{
					ID: id, TenantID: "tenant", ProjectID: "project",
					Kind: "orion.io/test.widget", Version: "v1", Generation: 1,
				}
				_ = resources.Create(ctx, res)
				_, _ = resources.Get(ctx, id)
				_, _ = resources.List(ctx, "tenant", "project")
				_ = resources.Update(ctx, res)
				_, _ = resources.ListAll(ctx)

				opID := fmt.Sprintf("op-%d-%d", w, i)
				op := &domain.Operation{
					OperationID: opID, IdempotencyKey: id, Resource: id,
					State: domain.OperationStatePending, MaxAttempts: 1,
				}
				_ = operations.Create(ctx, op)
				_, _ = operations.Get(ctx, opID)
				_, _ = operations.GetByIdempotencyKey(ctx, id)
				_, _ = operations.ListByResource(ctx, id)
				op.State = domain.OperationStateRunning
				_ = operations.Update(ctx, op)

				provID := fmt.Sprintf("prov-%d-%d", w, i)
				prov := &domain.Provider{
					ProviderID: provID, PluginID: fmt.Sprintf("plugin-%d", w),
					Config: []byte(`{}`), Generation: 1,
				}
				_ = providers.Create(ctx, prov)
				_, _ = providers.Get(ctx, provID)
				_, _ = providers.ListByPlugin(ctx, prov.PluginID)
				_, _ = providers.List(ctx)

				relID := fmt.Sprintf("rel-%d-%d", w, i)
				rel := &domain.ResourceRelationship{
					ID: relID, TenantID: "tenant", ProjectID: "project",
					Generation: 1,
				}
				_ = relationships.Create(ctx, rel)
				_, _ = relationships.Get(ctx, relID)
				_, _ = relationships.List(ctx, "tenant", "project")

				execID := fmt.Sprintf("exec-%d-%d", w, i)
				_ = sagas.CreateExecution(ctx, &domain.RelationshipExecution{
					ExecutionID: execID, RelationshipID: relID, Operation: "attach",
				})
				_ = sagas.CreateStep(ctx, &domain.SagaStepExecution{
					StepID: fmt.Sprintf("step-%d-%d", w, i), ExecutionID: execID,
					StepIndex: i,
				})
				_, _ = sagas.GetExecution(ctx, execID)
				_, _ = sagas.ListStepsByExecution(ctx, execID)
			}
		}(w)
	}
	wg.Wait()

	all, err := resources.ListAll(ctx)
	if err != nil {
		t.Fatalf("list all: %v", err)
	}
	if len(all) != workers*perWorker {
		t.Fatalf("resources: got %d, want %d", len(all), workers*perWorker)
	}
	provs, _ := providers.List(ctx)
	if len(provs) != workers*perWorker {
		t.Fatalf("providers: got %d, want %d", len(provs), workers*perWorker)
	}
}
