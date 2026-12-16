package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/horizon/orion/core/domain"
	"github.com/horizon/orion/core/ports"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	_ ports.ResourceRepository      = (*resourceRepository)(nil)
	_ ports.OperationRepository     = (*operationRepository)(nil)
	_ ports.ProviderRepository      = (*providerRepository)(nil)
	_ ports.RelationshipRepository  = (*relationshipRepository)(nil)
	_ ports.SagaExecutionRepository = (*sagaExecutionRepository)(nil)
)

var errBoom = errors.New("boom")

type dbCall struct {
	query string
	args  []any
}

type fakePool struct {
	execCalls     []dbCall
	queryCalls    []dbCall
	queryRowCalls []dbCall
	execErr       error
	queryValues   [][]any
	queryScanErr  error
	queryErr      error
	row           pgx.Row
	closed        bool
}

func (p *fakePool) Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
	p.execCalls = append(p.execCalls, dbCall{query: sql, args: arguments})
	if p.execErr != nil {
		return pgconn.CommandTag{}, p.execErr
	}
	return pgconn.CommandTag{}, nil
}

func (p *fakePool) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	p.queryCalls = append(p.queryCalls, dbCall{query: sql, args: args})
	if p.queryErr != nil {
		return nil, p.queryErr
	}
	return &fakeRows{values: p.queryValues, scanErr: p.queryScanErr}, nil
}

func (p *fakePool) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	p.queryRowCalls = append(p.queryRowCalls, dbCall{query: sql, args: args})
	return p.row
}

func (p *fakePool) Close() {
	p.closed = true
}

type fakeRow struct {
	values []any
	err    error
}

func (r *fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	return assignValues(dest, r.values)
}

type fakeRows struct {
	values  [][]any
	pos     int
	scanErr error
	iterErr error
	closed  bool
}

func (r *fakeRows) Close() { r.closed = true }

func (r *fakeRows) Err() error { return r.iterErr }

func (r *fakeRows) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }

func (r *fakeRows) FieldDescriptions() []pgconn.FieldDescription { return nil }

func (r *fakeRows) Next() bool {
	if r.pos >= len(r.values) {
		r.closed = true
		return false
	}
	r.pos++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	if r.pos == 0 || r.pos > len(r.values) {
		return errors.New("scan called without Next")
	}
	return assignValues(dest, r.values[r.pos-1])
}

func (r *fakeRows) Values() ([]any, error) {
	if r.pos == 0 || r.pos > len(r.values) {
		return nil, errors.New("values called without Next")
	}
	return r.values[r.pos-1], nil
}

func (r *fakeRows) RawValues() [][]byte { return nil }

func (r *fakeRows) Conn() *pgx.Conn { return nil }

func assignValues(dest []any, values []any) error {
	if len(dest) != len(values) {
		return fmt.Errorf("scan: %d destinations for %d values", len(dest), len(values))
	}
	for i, d := range dest {
		if d == nil || values[i] == nil {
			continue
		}
		target := reflect.ValueOf(d)
		if target.Kind() != reflect.Pointer || target.IsNil() {
			return fmt.Errorf("scan: destination %d is not a non-nil pointer", i)
		}
		value := reflect.ValueOf(values[i])
		if !value.Type().AssignableTo(target.Elem().Type()) {
			return fmt.Errorf("scan: value %d of type %s is not assignable to %s", i, value.Type(), target.Elem().Type())
		}
		target.Elem().Set(value)
	}
	return nil
}

func TestJSONObjectNormalizesEmptyPayloads(t *testing.T) {
	if got := string(jsonObject(nil)); got != `{}` {
		t.Fatalf("jsonObject(nil) = %s, want {}", got)
	}
	if got := string(jsonObject(json.RawMessage{})); got != `{}` {
		t.Fatalf("jsonObject(empty) = %s, want {}", got)
	}
	payload := json.RawMessage(`{"a":1}`)
	if got := string(jsonObject(payload)); got != string(payload) {
		t.Fatalf("jsonObject(payload) = %s, want %s", got, payload)
	}
}

func TestNewStoreErrorAndClose(t *testing.T) {
	if _, err := NewStore("://not-a-dsn"); err == nil {
		t.Fatal("NewStore must reject a malformed DSN")
	}

	store, err := NewStore("postgres://orion:orion@127.0.0.1:1/orion?sslmode=disable&pool_max_conns=1")
	if err != nil {
		t.Fatalf("NewStore with valid DSN: %v", err)
	}
	store.Close()
}

func TestStoreAccessorsSharePoolAndCloseIt(t *testing.T) {
	pool := &fakePool{}
	store := &Store{pool: pool}

	if store.ResourceRepository() == nil || store.OperationRepository() == nil ||
		store.ProviderRepository() == nil || store.RelationshipRepository() == nil ||
		store.SagaExecutionRepository() == nil {
		t.Fatal("repository accessors must not return nil")
	}

	store.Close()
	if !pool.closed {
		t.Fatal("Store.Close must close the pool")
	}
}

func TestResourceRepositoryCreateUpdateDelete(t *testing.T) {
	pool := &fakePool{}
	repo := &resourceRepository{pool: pool}
	ctx := context.Background()

	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	res := &domain.Resource{
		ID: "res-1", TenantID: "tenant-1", ProjectID: "project-1",
		Kind: "orion.io/storage.volume", Version: "v1", ProviderID: "prov-1",
		State: domain.ResourceStatePending, DesiredSpec: json.RawMessage(`{"sizeGb":10}`),
		Generation: 1, CreatedAt: now, UpdatedAt: now,
	}

	if err := repo.Create(ctx, res); err != nil {
		t.Fatalf("create: %v", err)
	}
	if len(pool.execCalls) != 1 {
		t.Fatalf("expected 1 exec call, got %d", len(pool.execCalls))
	}
	if len(pool.execCalls[0].args) != 14 || pool.execCalls[0].args[0] != "res-1" {
		t.Fatalf("unexpected create args: %#v", pool.execCalls[0].args)
	}

	res.State = domain.ResourceStateAvailable
	res.Generation = 2
	if err := repo.Update(ctx, res); err != nil {
		t.Fatalf("update: %v", err)
	}
	if len(pool.execCalls) != 2 || pool.execCalls[1].args[1] != domain.ResourceStateAvailable {
		t.Fatalf("unexpected update args: %#v", pool.execCalls[1].args)
	}

	if err := repo.Delete(ctx, res.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if len(pool.execCalls) != 3 || pool.execCalls[2].args[0] != res.ID {
		t.Fatalf("unexpected delete args: %#v", pool.execCalls[2].args)
	}

	pool.execErr = errBoom
	if err := repo.Create(ctx, res); !errors.Is(err, errBoom) {
		t.Fatalf("create error not propagated: %v", err)
	}
	if err := repo.Update(ctx, res); !errors.Is(err, errBoom) {
		t.Fatalf("update error not propagated: %v", err)
	}
	if err := repo.Delete(ctx, res.ID); !errors.Is(err, errBoom) {
		t.Fatalf("delete error not propagated: %v", err)
	}
}

func resourceValues(id, tenant, project string, at time.Time) []any {
	return []any{
		id, tenant, project, "orion.io/storage.volume", "v1", "prov-1", "ext-1",
		domain.ResourceStateAvailable, json.RawMessage(`{"sizeGb":10}`), json.RawMessage(`{"ready":true}`),
		int64(2), int64(1), at, at.Add(time.Minute), (*time.Time)(nil), (*time.Time)(nil),
	}
}

func TestResourceRepositoryGetScansRow(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	pool := &fakePool{row: &fakeRow{values: resourceValues("res-1", "tenant-1", "project-1", now)}}
	repo := &resourceRepository{pool: pool}

	res, err := repo.Get(context.Background(), "res-1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if res.ID != "res-1" || res.State != domain.ResourceStateAvailable || res.Generation != 2 {
		t.Fatalf("unexpected resource: %+v", res)
	}
	if string(res.DesiredSpec) != `{"sizeGb":10}` {
		t.Fatalf("raw payload not preserved: %s", res.DesiredSpec)
	}
	if len(pool.queryRowCalls) != 1 || pool.queryRowCalls[0].args[0] != "res-1" {
		t.Fatalf("unexpected query row call: %#v", pool.queryRowCalls)
	}

	pool.row = &fakeRow{err: pgx.ErrNoRows}
	if _, err := repo.Get(context.Background(), "missing"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("scan error not propagated: %v", err)
	}
}

func TestResourceRepositoryListQueries(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()

	pool := &fakePool{queryValues: [][]any{
		resourceValues("res-1", "tenant-1", "project-1", now),
		resourceValues("res-2", "tenant-1", "project-1", now.Add(time.Hour)),
	}}
	repo := &resourceRepository{pool: pool}

	list, err := repo.List(ctx, "tenant-1", "project-1")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 2 || list[1].ID != "res-2" {
		t.Fatalf("unexpected list: %+v", list)
	}
	if pool.queryCalls[0].args[0] != "tenant-1" || pool.queryCalls[0].args[1] != "project-1" {
		t.Fatalf("unexpected list args: %#v", pool.queryCalls[0].args)
	}

	byKind, err := repo.ListByKind(ctx, "orion.io/storage.volume", "v1")
	if err != nil || len(byKind) != 2 {
		t.Fatalf("list by kind: %d, %v", len(byKind), err)
	}
	all, err := repo.ListAll(ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("list all: %d, %v", len(all), err)
	}

	pool.queryErr = errBoom
	if _, err := repo.List(ctx, "tenant-1", "project-1"); !errors.Is(err, errBoom) {
		t.Fatalf("list error not propagated: %v", err)
	}
	if _, err := repo.ListByKind(ctx, "k", "v1"); !errors.Is(err, errBoom) {
		t.Fatalf("list by kind error not propagated: %v", err)
	}
	if _, err := repo.ListAll(ctx); !errors.Is(err, errBoom) {
		t.Fatalf("list all error not propagated: %v", err)
	}

	pool.queryErr = nil
	pool.queryValues = [][]any{resourceValues("res-1", "t", "p", now)}
	pool.queryScanErr = errBoom
	if _, err := repo.List(ctx, "t", "p"); !errors.Is(err, errBoom) {
		t.Fatalf("row scan error not propagated: %v", err)
	}
}

func operationValues(id string, at time.Time) []any {
	return []any{
		id, "req-1", "idem-1", "tenant-1", "project-1", "prov-1",
		"res-1", "v1", "create", domain.OperationStateRunning, 1, 3,
		sql.NullString{String: "E1", Valid: true}, sql.NullString{String: "failed", Valid: true},
		(*time.Time)(nil), (*time.Time)(nil), (*time.Time)(nil), at,
	}
}

func TestOperationRepositoryCreateHandlesOptionalIdempotencyKey(t *testing.T) {
	pool := &fakePool{}
	repo := &operationRepository{pool: pool}
	ctx := context.Background()
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

	withKey := &domain.Operation{OperationID: "op-1", IdempotencyKey: "idem-1", State: domain.OperationStatePending, CreatedAt: now}
	if err := repo.Create(ctx, withKey); err != nil {
		t.Fatalf("create with key: %v", err)
	}
	if pool.execCalls[0].args[2] != "idem-1" {
		t.Fatalf("idempotency key not bound: %#v", pool.execCalls[0].args)
	}

	withoutKey := &domain.Operation{OperationID: "op-2", State: domain.OperationStatePending, CreatedAt: now}
	if err := repo.Create(ctx, withoutKey); err != nil {
		t.Fatalf("create without key: %v", err)
	}
	if pool.execCalls[1].args[2] != nil {
		t.Fatalf("empty idempotency key must bind NULL, got %#v", pool.execCalls[1].args[2])
	}

	pool.execErr = errBoom
	if err := repo.Create(ctx, withKey); !errors.Is(err, errBoom) {
		t.Fatalf("create error not propagated: %v", err)
	}
}

func TestOperationRepositoryGetAndIdempotencyLookup(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	pool := &fakePool{row: &fakeRow{values: operationValues("op-1", now)}}
	repo := &operationRepository{pool: pool}

	op, err := repo.Get(context.Background(), "op-1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if op.OperationID != "op-1" || op.State != domain.OperationStateRunning || op.ErrorCode != "E1" {
		t.Fatalf("unexpected operation: %+v", op)
	}

	op, err = repo.GetByIdempotencyKey(context.Background(), "idem-1")
	if err != nil || op.IdempotencyKey != "idem-1" {
		t.Fatalf("get by idempotency key: %+v, %v", op, err)
	}
	if pool.queryRowCalls[1].args[0] != "idem-1" {
		t.Fatalf("unexpected idempotency lookup args: %#v", pool.queryRowCalls[1].args)
	}

	pool.row = &fakeRow{err: pgx.ErrNoRows}
	if _, err := repo.Get(context.Background(), "missing"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("get error not propagated: %v", err)
	}
	if _, err := repo.GetByIdempotencyKey(context.Background(), "missing"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("lookup error not propagated: %v", err)
	}
}

func TestOperationRepositoryUpdateAndList(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	pool := &fakePool{queryValues: [][]any{operationValues("op-1", now)}}
	repo := &operationRepository{pool: pool}

	op := &domain.Operation{OperationID: "op-1", State: domain.OperationStateSucceeded, Attempt: 2}
	if err := repo.Update(ctx, op); err != nil {
		t.Fatalf("update: %v", err)
	}
	if len(pool.execCalls) != 1 || pool.execCalls[0].args[1] != domain.OperationStateSucceeded {
		t.Fatalf("unexpected update args: %#v", pool.execCalls[0].args)
	}

	ops, err := repo.ListByResource(ctx, "res-1")
	if err != nil || len(ops) != 1 || ops[0].ErrorMessage != "failed" {
		t.Fatalf("list by resource: %+v, %v", ops, err)
	}
	if pool.queryCalls[0].args[0] != "res-1" {
		t.Fatalf("unexpected list args: %#v", pool.queryCalls[0].args)
	}

	pool.execErr = errBoom
	if err := repo.Update(ctx, op); !errors.Is(err, errBoom) {
		t.Fatalf("update error not propagated: %v", err)
	}
	pool.queryErr = errBoom
	if _, err := repo.ListByResource(ctx, "res-1"); !errors.Is(err, errBoom) {
		t.Fatalf("list error not propagated: %v", err)
	}
	pool.queryErr = nil
	pool.queryValues = [][]any{operationValues("op-1", now)}
	pool.queryScanErr = errBoom
	if _, err := repo.ListByResource(ctx, "res-1"); !errors.Is(err, errBoom) {
		t.Fatalf("row scan error not propagated: %v", err)
	}
}

func providerValues(id string, at time.Time) []any {
	return []any{
		id, "plugin-1", "provider", "127.0.0.1:1",
		json.RawMessage(`{"region":"us-east-1"}`), json.RawMessage(`{"storage":true}`),
		domain.ProviderStateEnabled, domain.HealthStateHealthy, int64(1), int64(1), at, at,
	}
}

func TestProviderRepositoryCreateNormalizesJSON(t *testing.T) {
	pool := &fakePool{}
	repo := &providerRepository{pool: pool}

	prov := &domain.Provider{ProviderID: "prov-1", PluginID: "plugin-1", Name: "p", Endpoint: "e"}
	if err := repo.Create(context.Background(), prov); err != nil {
		t.Fatalf("create: %v", err)
	}
	args := pool.execCalls[0].args
	if string(args[4].(json.RawMessage)) != `{}` || string(args[5].(json.RawMessage)) != `{}` {
		t.Fatalf("empty JSON payloads must be normalized to {}: %#v", args)
	}

	pool.execErr = errBoom
	if err := repo.Create(context.Background(), prov); !errors.Is(err, errBoom) {
		t.Fatalf("create error not propagated: %v", err)
	}
}

func TestProviderRepositoryReads(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	pool := &fakePool{
		row:         &fakeRow{values: providerValues("prov-1", now)},
		queryValues: [][]any{providerValues("prov-1", now)},
	}
	repo := &providerRepository{pool: pool}

	prov, err := repo.Get(ctx, "prov-1")
	if err != nil || prov.Name != "provider" || prov.HealthState != domain.HealthStateHealthy {
		t.Fatalf("get: %+v, %v", prov, err)
	}
	list, err := repo.List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %d, %v", len(list), err)
	}
	byPlugin, err := repo.ListByPlugin(ctx, "plugin-1")
	if err != nil || len(byPlugin) != 1 {
		t.Fatalf("list by plugin: %d, %v", len(byPlugin), err)
	}
	if pool.queryCalls[1].args[0] != "plugin-1" {
		t.Fatalf("unexpected plugin args: %#v", pool.queryCalls[1].args)
	}

	pool.row = &fakeRow{err: pgx.ErrNoRows}
	if _, err := repo.Get(ctx, "missing"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("get error not propagated: %v", err)
	}
	pool.queryErr = errBoom
	if _, err := repo.List(ctx); !errors.Is(err, errBoom) {
		t.Fatalf("list error not propagated: %v", err)
	}
	if _, err := repo.ListByPlugin(ctx, "plugin-1"); !errors.Is(err, errBoom) {
		t.Fatalf("list by plugin error not propagated: %v", err)
	}
	pool.queryErr = nil
	pool.queryValues = [][]any{providerValues("prov-1", now)}
	pool.queryScanErr = errBoom
	if _, err := repo.List(ctx); !errors.Is(err, errBoom) {
		t.Fatalf("row scan error not propagated: %v", err)
	}
}

func TestProviderRepositoryUpdateAndDelete(t *testing.T) {
	pool := &fakePool{}
	repo := &providerRepository{pool: pool}
	ctx := context.Background()
	prov := &domain.Provider{ProviderID: "prov-1", Name: "p", Endpoint: "e", HealthState: domain.HealthStateDegraded}

	if err := repo.Update(ctx, prov); err != nil {
		t.Fatalf("update: %v", err)
	}
	if pool.execCalls[0].args[1] != "p" || pool.execCalls[0].args[6] != domain.HealthStateDegraded {
		t.Fatalf("unexpected update args: %#v", pool.execCalls[0].args)
	}
	if err := repo.Delete(ctx, "prov-1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if pool.execCalls[1].args[0] != "prov-1" {
		t.Fatalf("unexpected delete args: %#v", pool.execCalls[1].args)
	}

	pool.execErr = errBoom
	if err := repo.Update(ctx, prov); !errors.Is(err, errBoom) {
		t.Fatalf("update error not propagated: %v", err)
	}
	if err := repo.Delete(ctx, "prov-1"); !errors.Is(err, errBoom) {
		t.Fatalf("delete error not propagated: %v", err)
	}
}

func relationshipValues(id string, at time.Time) []any {
	return []any{
		id, "orion.io/storage.attachment", "tenant-1", "project-1", "src-1", "tgt-1",
		domain.RelationshipStateActive, json.RawMessage(`{"readOnly":true}`), int64(2), int64(1), at, at,
	}
}

func TestRelationshipRepositoryLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	pool := &fakePool{
		row:         &fakeRow{values: relationshipValues("rel-1", now)},
		queryValues: [][]any{relationshipValues("rel-1", now)},
	}
	repo := &relationshipRepository{pool: pool}

	rel := &domain.ResourceRelationship{
		ID: "rel-1", RelationshipKind: "orion.io/storage.attachment", TenantID: "tenant-1", ProjectID: "project-1",
		SourceResourceID: "src-1", TargetResourceID: "tgt-1", State: domain.RelationshipStatePending,
	}
	if err := repo.Create(ctx, rel); err != nil {
		t.Fatalf("create: %v", err)
	}
	if string(pool.execCalls[0].args[7].(json.RawMessage)) != `{}` {
		t.Fatalf("empty relationship config must normalize to {}: %#v", pool.execCalls[0].args)
	}

	got, err := repo.Get(ctx, "rel-1")
	if err != nil || got.State != domain.RelationshipStateActive {
		t.Fatalf("get: %+v, %v", got, err)
	}

	rel.State = domain.RelationshipStateActive
	rel.Generation = 2
	if err := repo.Update(ctx, rel); err != nil {
		t.Fatalf("update: %v", err)
	}
	if pool.execCalls[1].args[1] != domain.RelationshipStateActive {
		t.Fatalf("unexpected update args: %#v", pool.execCalls[1].args)
	}

	list, err := repo.List(ctx, "tenant-1", "project-1")
	if err != nil || len(list) != 1 || list[0].ID != "rel-1" {
		t.Fatalf("list: %+v, %v", list, err)
	}

	if err := repo.Delete(ctx, "rel-1"); err != nil {
		t.Fatalf("delete: %v", err)
	}

	pool.row = &fakeRow{err: pgx.ErrNoRows}
	if _, err := repo.Get(ctx, "missing"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("get error not propagated: %v", err)
	}
	pool.execErr = errBoom
	if err := repo.Create(ctx, rel); !errors.Is(err, errBoom) {
		t.Fatalf("create error not propagated: %v", err)
	}
	if err := repo.Update(ctx, rel); !errors.Is(err, errBoom) {
		t.Fatalf("update error not propagated: %v", err)
	}
	if err := repo.Delete(ctx, "rel-1"); !errors.Is(err, errBoom) {
		t.Fatalf("delete error not propagated: %v", err)
	}
	pool.queryErr = errBoom
	if _, err := repo.List(ctx, "tenant-1", "project-1"); !errors.Is(err, errBoom) {
		t.Fatalf("list error not propagated: %v", err)
	}
	pool.queryErr = nil
	pool.queryValues = [][]any{relationshipValues("rel-1", now)}
	pool.queryScanErr = errBoom
	if _, err := repo.List(ctx, "tenant-1", "project-1"); !errors.Is(err, errBoom) {
		t.Fatalf("row scan error not propagated: %v", err)
	}
}

func executionValues(id string, at time.Time) []any {
	return []any{
		id, "rel-1", "attach", domain.RelationshipStateActive,
		sql.NullString{String: "E1", Valid: true}, sql.NullString{String: "failed", Valid: true},
		at, (*time.Time)(nil),
	}
}

func TestSagaExecutionRepositoryExecutionLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	pool := &fakePool{row: &fakeRow{values: executionValues("exec-1", now)}}
	repo := &sagaExecutionRepository{pool: pool}

	execution := &domain.RelationshipExecution{
		ExecutionID: "exec-1", RelationshipID: "rel-1", Operation: "attach",
		State: domain.RelationshipStatePending, StartedAt: now,
	}
	if err := repo.CreateExecution(ctx, execution); err != nil {
		t.Fatalf("create execution: %v", err)
	}
	if pool.execCalls[0].args[0] != "exec-1" || pool.execCalls[0].args[3] != domain.RelationshipStatePending {
		t.Fatalf("unexpected create execution args: %#v", pool.execCalls[0].args)
	}

	got, err := repo.GetExecution(ctx, "exec-1")
	if err != nil || got.State != domain.RelationshipStateActive || got.ErrorCode != "E1" {
		t.Fatalf("get execution: %+v, %v", got, err)
	}

	execution.State = domain.RelationshipStateDeleted
	if err := repo.UpdateExecution(ctx, execution); err != nil {
		t.Fatalf("update execution: %v", err)
	}
	if pool.execCalls[1].args[1] != domain.RelationshipStateDeleted {
		t.Fatalf("unexpected update execution args: %#v", pool.execCalls[1].args)
	}

	pool.row = &fakeRow{err: pgx.ErrNoRows}
	if _, err := repo.GetExecution(ctx, "missing"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("get execution error not propagated: %v", err)
	}
	pool.execErr = errBoom
	if err := repo.CreateExecution(ctx, execution); !errors.Is(err, errBoom) {
		t.Fatalf("create execution error not propagated: %v", err)
	}
	if err := repo.UpdateExecution(ctx, execution); !errors.Is(err, errBoom) {
		t.Fatalf("update execution error not propagated: %v", err)
	}
}

func stepValues(id string, at time.Time) []any {
	return []any{
		id, "exec-1", 0, "source", "prepare",
		json.RawMessage(`{"resourceId":"ext-1"}`), json.RawMessage(`{"ok":true}`),
		domain.StepStateSucceeded, true, json.RawMessage(`{"undo":true}`),
		sql.NullString{}, sql.NullString{}, &at, (*time.Time)(nil),
	}
}

func TestSagaExecutionRepositoryStepLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	pool := &fakePool{queryValues: [][]any{stepValues("step-1", now)}}
	repo := &sagaExecutionRepository{pool: pool}

	step := &domain.SagaStepExecution{
		StepID: "step-1", ExecutionID: "exec-1", StepIndex: 0, Role: "source", Operation: "prepare",
		State: domain.StepStatePending, CompensationRequired: true, StartedAt: &now,
	}
	if err := repo.CreateStep(ctx, step); err != nil {
		t.Fatalf("create step: %v", err)
	}
	if len(pool.execCalls[0].args) != 11 || pool.execCalls[0].args[0] != "step-1" {
		t.Fatalf("unexpected create step args: %#v", pool.execCalls[0].args)
	}

	step.State = domain.StepStateCompensating
	if err := repo.UpdateStep(ctx, step); err != nil {
		t.Fatalf("update step: %v", err)
	}
	if pool.execCalls[1].args[2] != domain.StepStateCompensating {
		t.Fatalf("unexpected update step args: %#v", pool.execCalls[1].args)
	}

	steps, err := repo.ListStepsByExecution(ctx, "exec-1")
	if err != nil || len(steps) != 1 || steps[0].State != domain.StepStateSucceeded {
		t.Fatalf("list steps: %+v, %v", steps, err)
	}
	if pool.queryCalls[0].args[0] != "exec-1" {
		t.Fatalf("unexpected list steps args: %#v", pool.queryCalls[0].args)
	}

	pool.execErr = errBoom
	if err := repo.CreateStep(ctx, step); !errors.Is(err, errBoom) {
		t.Fatalf("create step error not propagated: %v", err)
	}
	if err := repo.UpdateStep(ctx, step); !errors.Is(err, errBoom) {
		t.Fatalf("update step error not propagated: %v", err)
	}
	pool.execErr = nil
	pool.queryErr = errBoom
	if _, err := repo.ListStepsByExecution(ctx, "exec-1"); !errors.Is(err, errBoom) {
		t.Fatalf("list steps error not propagated: %v", err)
	}
	pool.queryErr = nil
	pool.queryValues = [][]any{stepValues("step-1", now)}
	pool.queryScanErr = errBoom
	if _, err := repo.ListStepsByExecution(ctx, "exec-1"); !errors.Is(err, errBoom) {
		t.Fatalf("row scan error not propagated: %v", err)
	}
}
