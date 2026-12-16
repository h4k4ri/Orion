package postgres

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/horizon/orion/libs/go/kit/compute"
	"github.com/horizon/orion/libs/go/kit/task"
	cports "github.com/horizon/orion/services/orion-compute/internal/ports"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type fakeDB struct {
	execErr    error
	execTag    pgconn.CommandTag
	execSQL    string
	execArgs   []any
	execCalls  int
	querySQL   string
	queryRows  pgx.Rows
	queryErr   error
	queryRow   pgx.Row
	queryRowFn func(sql string) pgx.Row
}

func (f *fakeDB) Exec(_ context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
	f.execCalls++
	f.execSQL = sql
	f.execArgs = append([]any(nil), arguments...)
	if f.execErr != nil {
		return pgconn.CommandTag{}, f.execErr
	}
	if f.execTag.String() == "" {
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	}
	return f.execTag, nil
}

func (f *fakeDB) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	f.querySQL = sql
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	return f.queryRows, nil
}

func (f *fakeDB) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	f.querySQL = sql
	if f.queryRowFn != nil {
		return f.queryRowFn(sql)
	}
	return f.queryRow
}

type fakeRow struct {
	values []any
	err    error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	return assignValues(dest, r.values)
}

type fakeRows struct {
	rows      [][]any
	index     int
	err       error
	scanErrAt int
	closed    bool
}

func (r *fakeRows) Close() { r.closed = true }

func (r *fakeRows) Err() error { return r.err }

func (r *fakeRows) CommandTag() pgconn.CommandTag { return pgconn.NewCommandTag("SELECT 1") }

func (r *fakeRows) FieldDescriptions() []pgconn.FieldDescription { return nil }

func (r *fakeRows) Next() bool {
	if r.index >= len(r.rows) {
		r.closed = true
		return false
	}
	r.index++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.scanErrAt == r.index {
		return errors.New("scan failed")
	}
	if r.index == 0 || r.index > len(r.rows) {
		return errors.New("scan called before next")
	}
	return assignValues(dest, r.rows[r.index-1])
}

func (r *fakeRows) Values() ([]any, error) {
	if r.index == 0 || r.index > len(r.rows) {
		return nil, errors.New("values called before next")
	}
	return r.rows[r.index-1], nil
}

func (r *fakeRows) RawValues() [][]byte { return nil }

func (r *fakeRows) Conn() *pgx.Conn { return nil }

func assignValues(dest []any, values []any) error {
	if len(dest) != len(values) {
		return fmt.Errorf("expected %d destination values, got %d", len(values), len(dest))
	}
	for i := range dest {
		target := reflect.ValueOf(dest[i])
		if target.Kind() != reflect.Pointer || target.IsNil() {
			return fmt.Errorf("destination %d is not a pointer", i)
		}
		if values[i] == nil {
			target.Elem().SetZero()
			continue
		}
		source := reflect.ValueOf(values[i])
		if !source.Type().AssignableTo(target.Elem().Type()) {
			return fmt.Errorf("cannot assign %T to %T", values[i], dest[i])
		}
		target.Elem().Set(source)
	}
	return nil
}

func newTestStore(db *fakeDB) *Store {
	return &Store{pool: db, schema: "orion_compute"}
}

func serverValues() []any {
	now := time.Unix(1000, 0).UTC()
	return []any{
		"srv-1", "proj-1", "srv", "img-1", "tiny", 1, 512, 2,
		"cell-1", "host-1", []string{"port-1"}, []string{"vol-1"},
		"active", "tsk-1", now, now,
	}
}

func taskValues() []any {
	now := time.Unix(1000, 0).UTC()
	return []any{
		"tsk-1", "server.create", "project", "srv-1", "running",
		"usr-1", "req-1", "cell-1", "host-1", "", "", now, now,
	}
}

func TestQ(t *testing.T) {
	t.Parallel()

	store := newTestStore(&fakeDB{})
	if got := store.q("compute_servers"); got != "orion_compute.compute_servers" {
		t.Fatalf("unexpected qualified table: %s", got)
	}
}

func TestSaveServer(t *testing.T) {
	t.Parallel()

	db := &fakeDB{}
	store := newTestStore(db)
	srv := compute.Server{
		ID:        "srv-1",
		ProjectID: "proj-1",
		PortIDs:   []string{"port-1"},
		VolumeIDs: []string{"vol-1"},
		Status:    "active",
	}

	if err := store.SaveServer(context.Background(), srv); err != nil {
		t.Fatalf("SaveServer returned error: %v", err)
	}
	if db.execCalls != 1 || db.execSQL == "" {
		t.Fatalf("unexpected exec calls: %d", db.execCalls)
	}
	if len(db.execArgs) != 16 {
		t.Fatalf("unexpected argument count: %d", len(db.execArgs))
	}

	db.execErr = errors.New("write failed")
	if err := store.SaveServer(context.Background(), srv); err == nil {
		t.Fatal("expected exec error")
	}
}

func TestGetServer(t *testing.T) {
	t.Parallel()

	db := &fakeDB{queryRow: fakeRow{values: serverValues()}}
	store := newTestStore(db)

	srv, err := store.GetServer(context.Background(), "srv-1")
	if err != nil {
		t.Fatalf("GetServer returned error: %v", err)
	}
	if srv.ID != "srv-1" || srv.CellID != "cell-1" || len(srv.PortIDs) != 1 || srv.CreatedAt.Unix() != 1000 {
		t.Fatalf("unexpected server: %#v", srv)
	}
}

func TestGetServerMapsNoRows(t *testing.T) {
	t.Parallel()

	store := newTestStore(&fakeDB{queryRow: fakeRow{err: pgx.ErrNoRows}})
	_, err := store.GetServer(context.Background(), "srv-1")
	if !errors.Is(err, cports.ErrServerNotFound) {
		t.Fatalf("expected ErrServerNotFound, got %v", err)
	}
}

func TestGetServerReportsScanError(t *testing.T) {
	t.Parallel()

	store := newTestStore(&fakeDB{queryRow: fakeRow{err: errors.New("scan failed")}})
	_, err := store.GetServer(context.Background(), "srv-1")
	if err == nil || err.Error() != "scan failed" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestListServers(t *testing.T) {
	t.Parallel()

	db := &fakeDB{queryRows: &fakeRows{rows: [][]any{serverValues(), serverValues()}}}
	store := newTestStore(db)

	servers, err := store.ListServers(context.Background())
	if err != nil {
		t.Fatalf("ListServers returned error: %v", err)
	}
	if len(servers) != 2 {
		t.Fatalf("unexpected server count: %d", len(servers))
	}
}

func TestListServersErrors(t *testing.T) {
	t.Parallel()

	store := newTestStore(&fakeDB{queryErr: errors.New("query failed")})
	if _, err := store.ListServers(context.Background()); err == nil {
		t.Fatal("expected query error")
	}

	store = newTestStore(&fakeDB{queryRows: &fakeRows{rows: [][]any{serverValues()}, scanErrAt: 1}})
	if _, err := store.ListServers(context.Background()); err == nil {
		t.Fatal("expected scan error")
	}

	store = newTestStore(&fakeDB{queryRows: &fakeRows{err: errors.New("rows failed")}})
	if _, err := store.ListServers(context.Background()); err == nil {
		t.Fatal("expected rows error")
	}
}

func TestDeleteServer(t *testing.T) {
	t.Parallel()

	db := &fakeDB{}
	store := newTestStore(db)
	if err := store.DeleteServer(context.Background(), "srv-1"); err != nil {
		t.Fatalf("DeleteServer returned error: %v", err)
	}
	if len(db.execArgs) != 1 || db.execArgs[0] != "srv-1" {
		t.Fatalf("unexpected arguments: %#v", db.execArgs)
	}

	db.execErr = errors.New("delete failed")
	if err := store.DeleteServer(context.Background(), "srv-1"); err == nil {
		t.Fatal("expected exec error")
	}
}

func TestAllocateProjectQuota(t *testing.T) {
	t.Parallel()

	db := &fakeDB{queryRow: fakeRow{values: []any{1}}}
	store := newTestStore(db)
	if err := store.AllocateProjectQuota(context.Background(), "proj-1", 1, 2, 1024); err != nil {
		t.Fatalf("AllocateProjectQuota returned error: %v", err)
	}

	db.execErr = errors.New("insert failed")
	if err := store.AllocateProjectQuota(context.Background(), "proj-1", 1, 2, 1024); err == nil {
		t.Fatal("expected insert error")
	}

	db = &fakeDB{queryRowFn: func(string) pgx.Row { return fakeRow{err: pgx.ErrNoRows} }}
	store = newTestStore(db)
	if err := store.AllocateProjectQuota(context.Background(), "proj-1", 1, 2, 1024); !errors.Is(err, cports.ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded, got %v", err)
	}

	db = &fakeDB{queryRow: fakeRow{err: errors.New("update failed")}}
	store = newTestStore(db)
	if err := store.AllocateProjectQuota(context.Background(), "proj-1", 1, 2, 1024); err == nil || err.Error() != "update failed" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestReleaseProjectQuota(t *testing.T) {
	t.Parallel()

	db := &fakeDB{}
	store := newTestStore(db)
	if err := store.ReleaseProjectQuota(context.Background(), "proj-1", 1, 2, 1024); err != nil {
		t.Fatalf("ReleaseProjectQuota returned error: %v", err)
	}

	db.execErr = errors.New("release failed")
	if err := store.ReleaseProjectQuota(context.Background(), "proj-1", 1, 2, 1024); err == nil {
		t.Fatal("expected exec error")
	}
}

func TestEnsureFinalizers(t *testing.T) {
	t.Parallel()

	db := &fakeDB{}
	store := newTestStore(db)
	if err := store.EnsureFinalizers(context.Background(), "server", "srv-1", []string{"a", "b"}); err != nil {
		t.Fatalf("EnsureFinalizers returned error: %v", err)
	}
	if db.execCalls != 2 {
		t.Fatalf("unexpected exec calls: %d", db.execCalls)
	}

	db = &fakeDB{}
	store = newTestStore(db)
	if err := store.EnsureFinalizers(context.Background(), "server", "srv-1", nil); err != nil {
		t.Fatalf("EnsureFinalizers returned error: %v", err)
	}
	if db.execCalls != 0 {
		t.Fatalf("unexpected exec calls: %d", db.execCalls)
	}

	calls := 0
	db = &fakeDB{}
	store = newTestStore(db)
	store.pool = &failingExecDB{fakeDB: db, failAt: 2, calls: &calls}
	if err := store.EnsureFinalizers(context.Background(), "server", "srv-1", []string{"a", "b"}); err == nil {
		t.Fatal("expected exec error")
	}
}

type failingExecDB struct {
	*fakeDB
	failAt int
	calls  *int
}

func (f *failingExecDB) Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
	*f.calls++
	if *f.calls == f.failAt {
		return pgconn.CommandTag{}, errors.New("finalizer insert failed")
	}
	return f.fakeDB.Exec(ctx, sql, arguments...)
}

func TestRemoveFinalizer(t *testing.T) {
	t.Parallel()

	db := &fakeDB{}
	store := newTestStore(db)
	if err := store.RemoveFinalizer(context.Background(), "server", "srv-1", "a"); err != nil {
		t.Fatalf("RemoveFinalizer returned error: %v", err)
	}

	db.execErr = errors.New("remove failed")
	if err := store.RemoveFinalizer(context.Background(), "server", "srv-1", "a"); err == nil {
		t.Fatal("expected exec error")
	}
}

func TestListFinalizers(t *testing.T) {
	t.Parallel()

	store := newTestStore(&fakeDB{queryRows: &fakeRows{rows: [][]any{{"a"}, {"b"}}}})
	finalizers, err := store.ListFinalizers(context.Background(), "server", "srv-1")
	if err != nil {
		t.Fatalf("ListFinalizers returned error: %v", err)
	}
	if len(finalizers) != 2 || finalizers[0] != "a" || finalizers[1] != "b" {
		t.Fatalf("unexpected finalizers: %#v", finalizers)
	}
}

func TestListFinalizersErrors(t *testing.T) {
	t.Parallel()

	store := newTestStore(&fakeDB{queryErr: errors.New("query failed")})
	if _, err := store.ListFinalizers(context.Background(), "server", "srv-1"); err == nil {
		t.Fatal("expected query error")
	}

	store = newTestStore(&fakeDB{queryRows: &fakeRows{rows: [][]any{{"a"}}, scanErrAt: 1}})
	if _, err := store.ListFinalizers(context.Background(), "server", "srv-1"); err == nil {
		t.Fatal("expected scan error")
	}

	store = newTestStore(&fakeDB{queryRows: &fakeRows{err: errors.New("rows failed")}})
	if _, err := store.ListFinalizers(context.Background(), "server", "srv-1"); err == nil {
		t.Fatal("expected rows error")
	}
}

func TestCreateTaskIfAbsentWithoutRequestID(t *testing.T) {
	t.Parallel()

	db := &fakeDB{}
	store := newTestStore(db)
	created, ok, err := store.CreateTaskIfAbsent(context.Background(), task.Task{ID: "tsk-1"})
	if err != nil || !ok || created.ID != "tsk-1" {
		t.Fatalf("unexpected result: %#v ok=%v err=%v", created, ok, err)
	}

	db.execErr = errors.New("save failed")
	if _, _, err := store.CreateTaskIfAbsent(context.Background(), task.Task{ID: "tsk-1"}); err == nil {
		t.Fatal("expected save error")
	}
}

func TestCreateTaskIfAbsentInserts(t *testing.T) {
	t.Parallel()

	db := &fakeDB{}
	store := newTestStore(db)
	created, ok, err := store.CreateTaskIfAbsent(context.Background(), task.Task{ID: "tsk-1", RequestID: "req-1"})
	if err != nil || !ok || created.ID != "tsk-1" {
		t.Fatalf("unexpected result: %#v ok=%v err=%v", created, ok, err)
	}

	db.execErr = errors.New("insert failed")
	if _, _, err := store.CreateTaskIfAbsent(context.Background(), task.Task{ID: "tsk-1", RequestID: "req-1"}); err == nil {
		t.Fatal("expected insert error")
	}
}

func TestCreateTaskIfAbsentReturnsExisting(t *testing.T) {
	t.Parallel()

	db := &fakeDB{
		execTag:    pgconn.NewCommandTag("INSERT 0 0"),
		queryRowFn: func(string) pgx.Row { return fakeRow{values: taskValues()} },
	}
	store := newTestStore(db)
	existing, ok, err := store.CreateTaskIfAbsent(context.Background(), task.Task{ID: "tsk-new", RequestID: "req-1"})
	if err != nil {
		t.Fatalf("CreateTaskIfAbsent returned error: %v", err)
	}
	if ok {
		t.Fatal("expected existing task")
	}
	if existing.ID != "tsk-1" {
		t.Fatalf("unexpected existing task: %#v", existing)
	}

	db = &fakeDB{execTag: pgconn.NewCommandTag("INSERT 0 0"), queryRowFn: func(string) pgx.Row { return fakeRow{err: errors.New("lookup failed")} }}
	store = newTestStore(db)
	if _, _, err := store.CreateTaskIfAbsent(context.Background(), task.Task{ID: "tsk-new", RequestID: "req-1"}); err == nil {
		t.Fatal("expected lookup error")
	}
}

func TestSaveTask(t *testing.T) {
	t.Parallel()

	db := &fakeDB{}
	store := newTestStore(db)
	if err := store.SaveTask(context.Background(), task.Task{ID: "tsk-1", Status: task.StatusRunning}); err != nil {
		t.Fatalf("SaveTask returned error: %v", err)
	}
	if len(db.execArgs) != 13 {
		t.Fatalf("unexpected argument count: %d", len(db.execArgs))
	}

	db.execErr = errors.New("save failed")
	if err := store.SaveTask(context.Background(), task.Task{ID: "tsk-1"}); err == nil {
		t.Fatal("expected exec error")
	}
}

func TestGetTask(t *testing.T) {
	t.Parallel()

	store := newTestStore(&fakeDB{queryRow: fakeRow{values: taskValues()}})
	got, err := store.GetTask(context.Background(), "tsk-1")
	if err != nil {
		t.Fatalf("GetTask returned error: %v", err)
	}
	if got.ID != "tsk-1" || got.Status != task.StatusRunning {
		t.Fatalf("unexpected task: %#v", got)
	}

	store = newTestStore(&fakeDB{queryRow: fakeRow{err: pgx.ErrNoRows}})
	if _, err := store.GetTask(context.Background(), "tsk-1"); !errors.Is(err, cports.ErrTaskNotFound) {
		t.Fatalf("expected ErrTaskNotFound, got %v", err)
	}

	store = newTestStore(&fakeDB{queryRow: fakeRow{err: errors.New("scan failed")}})
	if _, err := store.GetTask(context.Background(), "tsk-1"); err == nil {
		t.Fatal("expected scan error")
	}
}

func TestGetTaskByRequest(t *testing.T) {
	t.Parallel()

	store := newTestStore(&fakeDB{queryRow: fakeRow{values: taskValues()}})
	got, err := store.GetTaskByRequest(context.Background(), "server.create", "req-1")
	if err != nil {
		t.Fatalf("GetTaskByRequest returned error: %v", err)
	}
	if got.ID != "tsk-1" {
		t.Fatalf("unexpected task: %#v", got)
	}

	store = newTestStore(&fakeDB{queryRow: fakeRow{err: pgx.ErrNoRows}})
	if _, err := store.GetTaskByRequest(context.Background(), "server.create", "req-1"); !errors.Is(err, cports.ErrTaskNotFound) {
		t.Fatalf("expected ErrTaskNotFound, got %v", err)
	}

	store = newTestStore(&fakeDB{queryRow: fakeRow{err: errors.New("scan failed")}})
	if _, err := store.GetTaskByRequest(context.Background(), "server.create", "req-1"); err == nil {
		t.Fatal("expected scan error")
	}
}

func TestScanServer(t *testing.T) {
	t.Parallel()

	srv, err := scanServer(fakeRow{values: serverValues()})
	if err != nil {
		t.Fatalf("scanServer returned error: %v", err)
	}
	if srv.ID != "srv-1" || len(srv.VolumeIDs) != 1 {
		t.Fatalf("unexpected server: %#v", srv)
	}

	if _, err := scanServer(fakeRow{values: []any{"too-short"}}); err == nil {
		t.Fatal("expected scan error")
	}
}

func TestScanTask(t *testing.T) {
	t.Parallel()

	got, err := scanTask(fakeRow{values: taskValues()})
	if err != nil {
		t.Fatalf("scanTask returned error: %v", err)
	}
	if got.ID != "tsk-1" || got.Status != task.StatusRunning {
		t.Fatalf("unexpected task: %#v", got)
	}

	if _, err := scanTask(fakeRow{values: []any{"too-short"}}); err == nil {
		t.Fatal("expected scan error")
	}
}

func TestStringSlice(t *testing.T) {
	t.Parallel()

	if got := stringSlice(nil); got == nil || len(got) != 0 {
		t.Fatalf("expected empty non-nil slice, got %#v", got)
	}
	values := []string{"a"}
	if got := stringSlice(values); len(got) != 1 || got[0] != "a" {
		t.Fatalf("unexpected slice: %#v", got)
	}
}
