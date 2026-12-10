package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/horizon/orion/core/domain"
	"github.com/jackc/pgx/v5"
)

// TestPostgresStoreIntegration exercises the real PostgreSQL adapter end to
// end (roundtrips for every repository, the idempotency unique index and the
// saga state machines). It is skipped unless ORION_PG_SMOKE_DSN points at a
// migrated database, so normal test runs stay hermetic:
//
//	ORION_PG_SMOKE_DSN=postgres://orion:orion@127.0.0.1:15432/orion?sslmode=disable \
//	  go test ./adapters/postgres/ -run TestPostgresStoreIntegration -count=1
func TestPostgresStoreIntegration(t *testing.T) {
	dsn := os.Getenv("ORION_PG_SMOKE_DSN")
	if dsn == "" {
		t.Skip("ORION_PG_SMOKE_DSN not set; skipping live PostgreSQL integration test")
	}

	store, err := NewStore(dsn)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	suffix := uuid.New().String()[:8]
	resourceID := "orion-pg-" + suffix
	providerID := "prov-pg-" + suffix
	operationID := "op-pg-" + suffix
	idempotencyKey := "idem-pg-" + suffix
	relationshipID := "rel-pg-" + suffix
	executionID := "exec-pg-" + suffix
	stepID := "step-pg-" + suffix
	pluginID := "plugin-pg-" + suffix

	// Raw cleanup for saga tables: the repository API has no deletes and the
	// foreign keys chain steps → executions → relationships.
	cleanupSaga := func() {
		_, _ = store.pool.Exec(ctx, "DELETE FROM saga_steps WHERE execution_id = $1", executionID)
		_, _ = store.pool.Exec(ctx, "DELETE FROM relationship_executions WHERE execution_id = $1", executionID)
		_, _ = store.pool.Exec(ctx, "DELETE FROM resource_relationships WHERE id = $1", relationshipID)
	}
	cleanupSaga()
	defer cleanupSaga()
	t.Cleanup(func() {
		_ = store.ResourceRepository().Delete(ctx, resourceID)
		_ = store.ProviderRepository().Delete(ctx, providerID)
		_, _ = store.pool.Exec(ctx, "DELETE FROM operations WHERE operation_id = $1", operationID)
	})

	// --- ResourceRepository roundtrip -------------------------------------
	resRepo := store.ResourceRepository()
	resource := &domain.Resource{
		ID:         resourceID,
		TenantID:   "tenant-smoke",
		ProjectID:  "proj-smoke",
		Kind:       "orion.io/storage.volume",
		Version:    "v1",
		ProviderID: providerID,
		State:      domain.ResourceStatePending,
		Generation: 1,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := resRepo.Create(ctx, resource); err != nil {
		t.Fatalf("resource create: %v", err)
	}
	got, err := resRepo.Get(ctx, resourceID)
	if err != nil {
		t.Fatalf("resource get: %v", err)
	}
	if got.Kind != resource.Kind || got.State != domain.ResourceStatePending {
		t.Fatalf("resource roundtrip mismatch: %#v", got)
	}

	got.State = domain.ResourceStateAvailable
	got.Generation = 2
	got.ActualState = json.RawMessage(`{"externalId":"ext-1"}`)
	if err := resRepo.Update(ctx, got); err != nil {
		t.Fatalf("resource update: %v", err)
	}
	updated, err := resRepo.Get(ctx, resourceID)
	if err != nil || updated.State != domain.ResourceStateAvailable || updated.Generation != 2 {
		t.Fatalf("resource after update: state=%v gen=%d err=%v", updated.State, updated.Generation, err)
	}

	listed, err := resRepo.List(ctx, "tenant-smoke", "proj-smoke")
	if err != nil || len(listed) == 0 {
		t.Fatalf("resource list: len=%d err=%v", len(listed), err)
	}
	byKind, err := resRepo.ListByKind(ctx, "orion.io/storage.volume", "v1")
	if err != nil || len(byKind) == 0 {
		t.Fatalf("resource list by kind: len=%d err=%v", len(byKind), err)
	}
	all, err := resRepo.ListAll(ctx)
	if err != nil || len(all) == 0 {
		t.Fatalf("resource list all: len=%d err=%v", len(all), err)
	}
	if err := resRepo.Delete(ctx, resourceID); err != nil {
		t.Fatalf("resource delete: %v", err)
	}
	if _, err := resRepo.Get(ctx, resourceID); err == nil {
		t.Fatal("resource get after delete must fail")
	}

	// --- OperationRepository: idempotency unique index ---------------------
	opRepo := store.OperationRepository()
	operation := &domain.Operation{
		OperationID:     operationID,
		RequestID:       "req-smoke",
		IdempotencyKey:  idempotencyKey,
		TenantID:        "tenant-smoke",
		ProjectID:       "proj-smoke",
		ProviderID:      providerID,
		Resource:        resourceID,
		ResourceVersion: "v1",
		OperationName:   "create",
		State:           domain.OperationStatePending,
		Attempt:         1,
		MaxAttempts:     3,
		CreatedAt:       now,
	}
	if err := opRepo.Create(ctx, operation); err != nil {
		t.Fatalf("operation create: %v", err)
	}
	byKey, err := opRepo.GetByIdempotencyKey(ctx, idempotencyKey)
	if err != nil || byKey.OperationID != operationID {
		t.Fatalf("operation by idempotency key: %#v err=%v", byKey, err)
	}
	duplicate := *operation
	if err := opRepo.Create(ctx, &duplicate); err == nil {
		t.Fatal("duplicate idempotency key must violate the unique index")
	}
	byKey.State = domain.OperationStateRunning
	if err := opRepo.Update(ctx, byKey); err != nil {
		t.Fatalf("operation update: %v", err)
	}
	ops, err := opRepo.ListByResource(ctx, resourceID)
	if err != nil || len(ops) == 0 || ops[0].State != domain.OperationStateRunning {
		t.Fatalf("operation list by resource: %#v err=%v", ops, err)
	}

	// --- ProviderRepository roundtrip --------------------------------------
	provRepo := store.ProviderRepository()
	provider := &domain.Provider{
		ProviderID:            providerID,
		PluginID:              pluginID,
		NodeID:                "node-smoke",
		Name:                  "smoke-provider",
		Endpoint:              "127.0.0.1:1",
		Config:                json.RawMessage(`{}`),
		EffectiveCapabilities: json.RawMessage(`{}`),
		AdministrativeState:   domain.ProviderStateEnabled,
		HealthState:           domain.HealthStateUnknown,
		Generation:            1,
		CreatedAt:             now,
		LastSeenAt:            now,
	}
	if err := provRepo.Create(ctx, provider); err != nil {
		t.Fatalf("provider create: %v", err)
	}
	gotProvider, err := provRepo.Get(ctx, providerID)
	if err != nil || gotProvider.Name != provider.Name {
		t.Fatalf("provider get: %#v err=%v", gotProvider, err)
	}
	gotProvider.HealthState = domain.HealthStateHealthy
	if err := provRepo.Update(ctx, gotProvider); err != nil {
		t.Fatalf("provider update: %v", err)
	}
	providers, err := provRepo.List(ctx)
	if err != nil || len(providers) == 0 {
		t.Fatalf("provider list: len=%d err=%v", len(providers), err)
	}
	byPlugin, err := provRepo.ListByPlugin(ctx, pluginID)
	if err != nil || len(byPlugin) != 1 {
		t.Fatalf("provider list by plugin: len=%d err=%v", len(byPlugin), err)
	}
	if err := provRepo.Delete(ctx, providerID); err != nil {
		t.Fatalf("provider delete: %v", err)
	}
	if _, err := provRepo.Get(ctx, providerID); err == nil {
		t.Fatal("provider get after delete must fail")
	}

	// --- Relationship + saga state machines --------------------------------
	relRepo := store.RelationshipRepository()
	relationship := &domain.ResourceRelationship{
		ID:               relationshipID,
		RelationshipKind: "orion.io/storage.attachment",
		TenantID:         "tenant-smoke",
		ProjectID:        "proj-smoke",
		SourceResourceID: "orion-src-" + suffix,
		TargetResourceID: "orion-tgt-" + suffix,
		State:            domain.RelationshipStatePending,
		Generation:       1,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := relRepo.Create(ctx, relationship); err != nil {
		t.Fatalf("relationship create: %v", err)
	}
	gotRel, err := relRepo.Get(ctx, relationshipID)
	if err != nil || gotRel.RelationshipKind != relationship.RelationshipKind {
		t.Fatalf("relationship get: %#v err=%v", gotRel, err)
	}
	gotRel.State = domain.RelationshipStateActive
	if err := relRepo.Update(ctx, gotRel); err != nil {
		t.Fatalf("relationship update to ACTIVE: %v", err)
	}
	rels, err := relRepo.List(ctx, "tenant-smoke", "proj-smoke")
	if err != nil || len(rels) == 0 {
		t.Fatalf("relationship list: len=%d err=%v", len(rels), err)
	}

	sagaRepo := store.SagaExecutionRepository()
	execution := &domain.RelationshipExecution{
		ExecutionID:    executionID,
		RelationshipID: relationshipID,
		Operation:      "attach",
		State:          domain.RelationshipStatePending,
		StartedAt:      now,
	}
	if err := sagaRepo.CreateExecution(ctx, execution); err != nil {
		t.Fatalf("execution create: %v", err)
	}
	gotExec, err := sagaRepo.GetExecution(ctx, executionID)
	if err != nil || gotExec.Operation != "attach" {
		t.Fatalf("execution get: %#v err=%v", gotExec, err)
	}
	// The saga persists relationship states (ACTIVE/DELETED/...), not
	// operation states — this is the assertion that catches a CHECK
	// constraint mismatch in relationship_executions.
	gotExec.State = domain.RelationshipStateActive
	completed := now
	gotExec.CompletedAt = &completed
	if err := sagaRepo.UpdateExecution(ctx, gotExec); err != nil {
		t.Fatalf("execution update to ACTIVE: %v", err)
	}
	afterExec, err := sagaRepo.GetExecution(ctx, executionID)
	if err != nil || afterExec.State != domain.RelationshipStateActive {
		t.Fatalf("execution after update: state=%v err=%v", afterExec.State, err)
	}

	started := now
	step := &domain.SagaStepExecution{
		StepID:               stepID,
		ExecutionID:          executionID,
		StepIndex:            0,
		Role:                 "source",
		Operation:            "prepare",
		Input:                json.RawMessage(`{"resource_id":"ext-1"}`),
		State:                domain.StepStatePending,
		CompensationRequired: true,
		StartedAt:            &started,
	}
	if err := sagaRepo.CreateStep(ctx, step); err != nil {
		t.Fatalf("step create: %v", err)
	}
	step.State = domain.StepStateCompensating
	if err := sagaRepo.UpdateStep(ctx, step); err != nil {
		t.Fatalf("step update to COMPENSATING: %v", err)
	}
	steps, err := sagaRepo.ListStepsByExecution(ctx, executionID)
	if err != nil || len(steps) != 1 || steps[0].State != domain.StepStateCompensating {
		t.Fatalf("steps: len=%d state=%v err=%v", len(steps), steps, err)
	}

	// --- Missing rows use pgx.ErrNoRows ------------------------------------
	if _, err := opRepo.Get(ctx, "missing-op"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("missing operation must be pgx.ErrNoRows, got %v", err)
	}
}
