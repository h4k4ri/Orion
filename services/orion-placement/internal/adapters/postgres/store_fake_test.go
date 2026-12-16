package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/horizon/orion/services/orion-placement/internal/domain"
	"github.com/horizon/orion/services/orion-placement/internal/ports"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

var errDriver = errors.New("driver failure")

type fakeRow struct {
	values []any
	err    error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	return fillDest(dest, r.values)
}

type fakeRows struct {
	pgx.Rows
	values  [][]any
	index   int
	err     error
	scanErr error
	closed  bool
}

func (r *fakeRows) Close()     { r.closed = true }
func (r *fakeRows) Err() error { return r.err }
func (r *fakeRows) Next() bool { return r.index < len(r.values) }
func (r *fakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	values := r.values[r.index]
	r.index++
	return fillDest(dest, values)
}

type fakeTx struct {
	pgx.Tx
	execErrs   []error
	execCalls  int
	queryRow   pgx.Row
	queryRowFn func(string) pgx.Row
	queryRows  pgx.Rows
	queryErr   error
	commitErr  error
	rolled     bool
}

func (t *fakeTx) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	t.execCalls++
	if len(t.execErrs) >= t.execCalls && t.execErrs[t.execCalls-1] != nil {
		return pgconn.CommandTag{}, t.execErrs[t.execCalls-1]
	}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}
func (t *fakeTx) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	if t.queryRowFn != nil {
		return t.queryRowFn(sql)
	}
	return t.queryRow
}
func (t *fakeTx) Query(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
	if t.queryErr != nil {
		return nil, t.queryErr
	}
	return t.queryRows, nil
}
func (t *fakeTx) Commit(context.Context) error { return t.commitErr }
func (t *fakeTx) Rollback(context.Context) error {
	t.rolled = true
	return nil
}

type fakePool struct {
	execErr  error
	queryErr error
	tag      pgconn.CommandTag
	row      pgx.Row
	rows     pgx.Rows
	rowFn    func(string) pgx.Row
	queryFn  func(string) (pgx.Rows, error)
	beginErr error
	tx       pgx.Tx
}

func (p *fakePool) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	if p.execErr != nil {
		return pgconn.CommandTag{}, p.execErr
	}
	if p.tag.String() == "" {
		return pgconn.NewCommandTag("UPDATE 1"), nil
	}
	return p.tag, nil
}
func (p *fakePool) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	if p.queryFn != nil {
		return p.queryFn(sql)
	}
	if p.queryErr != nil {
		return nil, p.queryErr
	}
	return p.rows, nil
}
func (p *fakePool) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	if p.rowFn != nil {
		return p.rowFn(sql)
	}
	return p.row
}
func (p *fakePool) Begin(context.Context) (pgx.Tx, error) {
	if p.beginErr != nil {
		return nil, p.beginErr
	}
	return p.tx, nil
}

func fillDest(dest []any, values []any) error {
	if len(dest) != len(values) {
		return fmt.Errorf("scan: %d destinations for %d values", len(dest), len(values))
	}
	for i, target := range dest {
		value := values[i]
		if value == nil {
			continue
		}
		switch pointer := target.(type) {
		case *string:
			text, ok := value.(string)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not string", i, value)
			}
			*pointer = text
		case *int:
			number, ok := value.(int)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not int", i, value)
			}
			*pointer = number
		case *int64:
			number, ok := value.(int64)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not int64", i, value)
			}
			*pointer = number
		case *bool:
			flag, ok := value.(bool)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not bool", i, value)
			}
			*pointer = flag
		case *time.Time:
			stamp, ok := value.(time.Time)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not time.Time", i, value)
			}
			*pointer = stamp
		case *[]string:
			list, ok := value.([]string)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not []string", i, value)
			}
			*pointer = list
		case *[]byte:
			data, ok := value.([]byte)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not []byte", i, value)
			}
			*pointer = data
		case *pgtype.Text:
			text, ok := value.(string)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not string", i, value)
			}
			*pointer = pgtype.Text{String: text, Valid: true}
		case **string:
			text, ok := value.(string)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not string", i, value)
			}
			*pointer = &text
		default:
			return fmt.Errorf("scan: unsupported destination %T", target)
		}
	}
	return nil
}

func testStore(pool pgxPool) *Store { return &Store{pool: pool, schema: "orion_placement"} }

func hostRow() []any {
	return []any{
		"host-a", "cell-a", "general", true, false, []string{"general", "kvm"},
		"http://host-a:8084", "grpc://host-a:50055", "grpc://host-a:50054",
		8, 2, 16384, 1024, 500, 10,
		[]byte(`[{"id":0,"vcpus":[0,1],"memory_mb_total":8192}]`),
		[]byte(`[{"id":"gpu0","vendor":"NVIDIA"}]`),
		int64(3), "az-1", "dc-1", "rack-1", "agg-1",
	}
}

func TestSaveAndGetHost(t *testing.T) {
	ctx := context.Background()
	host := domain.Host{HostID: "host-a", CellID: "cell-a", Enabled: true, Traits: []string{"general"}, Generation: 1}

	if err := testStore(&fakePool{}).SaveHost(ctx, host); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	if err := testStore(&fakePool{execErr: errDriver}).SaveHost(ctx, host); !errors.Is(err, errDriver) {
		t.Fatalf("expected save error, got %v", err)
	}

	got, err := testStore(&fakePool{row: fakeRow{values: hostRow()}}).GetHost(ctx, "host-a")
	if err != nil {
		t.Fatalf("GetHost: %v", err)
	}
	if got.HostID != "host-a" || !got.Enabled || len(got.Inventory.NUMA) != 1 || len(got.Inventory.GPUs) != 1 || got.AvailabilityZone != "az-1" || got.Topology.HostAggregate != "agg-1" || got.Generation != 3 {
		t.Fatalf("unexpected host: %#v", got)
	}

	optionalNil := hostRow()
	optionalNil[18], optionalNil[19], optionalNil[20], optionalNil[21] = nil, nil, nil, nil
	if _, err := testStore(&fakePool{row: fakeRow{values: optionalNil}}).GetHost(ctx, "host-a"); err != nil {
		t.Fatalf("GetHost optional: %v", err)
	}
	if _, err := testStore(&fakePool{row: fakeRow{err: pgx.ErrNoRows}}).GetHost(ctx, "missing"); !errors.Is(err, ports.ErrHostRecordNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
	if _, err := testStore(&fakePool{row: fakeRow{err: errDriver}}).GetHost(ctx, "host-a"); !errors.Is(err, errDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
}

func TestScanHostRejectsInvalidInventoryJSON(t *testing.T) {
	badNUMA := hostRow()
	badNUMA[15] = []byte("{")
	if _, err := testStore(&fakePool{row: fakeRow{values: badNUMA}}).GetHost(context.Background(), "host-a"); err == nil {
		t.Fatal("expected numa decode error")
	}
	badGPU := hostRow()
	badGPU[16] = []byte("{")
	if _, err := testStore(&fakePool{row: fakeRow{values: badGPU}}).GetHost(context.Background(), "host-a"); err == nil {
		t.Fatal("expected gpu decode error")
	}
}

func TestListHosts(t *testing.T) {
	ctx := context.Background()
	items, err := testStore(&fakePool{rows: &fakeRows{values: [][]any{hostRow()}}}).ListHosts(ctx)
	if err != nil || len(items) != 1 || items[0].HostID != "host-a" {
		t.Fatalf("ListHosts: %v %#v", err, items)
	}
	if _, err := testStore(&fakePool{queryErr: errDriver}).ListHosts(ctx); !errors.Is(err, errDriver) {
		t.Fatalf("expected query error, got %v", err)
	}
	if _, err := testStore(&fakePool{rows: &fakeRows{values: [][]any{hostRow()}, scanErr: errDriver}}).ListHosts(ctx); !errors.Is(err, errDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	if _, err := testStore(&fakePool{rows: &fakeRows{err: errDriver}}).ListHosts(ctx); !errors.Is(err, errDriver) {
		t.Fatalf("expected rows error, got %v", err)
	}
}

func TestUpdateAllocation(t *testing.T) {
	ctx := context.Background()
	pool := &fakePool{rowFn: func(sql string) pgx.Row {
		if strings.Contains(sql, "UPDATE") {
			return fakeRow{values: hostRow()}
		}
		return fakeRow{values: hostRow()}
	}}
	got, err := testStore(pool).UpdateAllocation(ctx, domain.AllocationUpdate{HostID: "host-a", ExpectedGen: 3})
	if err != nil || got.HostID != "host-a" {
		t.Fatalf("UpdateAllocation: %v %#v", err, got)
	}

	conflictPool := &fakePool{rowFn: func(sql string) pgx.Row {
		if strings.Contains(sql, "UPDATE") {
			return fakeRow{err: pgx.ErrNoRows}
		}
		return fakeRow{values: hostRow()}
	}}
	if _, err := testStore(conflictPool).UpdateAllocation(ctx, domain.AllocationUpdate{HostID: "host-a"}); !errors.Is(err, ports.ErrConcurrentUpdate) {
		t.Fatalf("expected concurrent update, got %v", err)
	}

	missingPool := &fakePool{rowFn: func(sql string) pgx.Row {
		if strings.Contains(sql, "UPDATE") {
			return fakeRow{err: pgx.ErrNoRows}
		}
		return fakeRow{err: pgx.ErrNoRows}
	}}
	if _, err := testStore(missingPool).UpdateAllocation(ctx, domain.AllocationUpdate{HostID: "host-a"}); !errors.Is(err, ports.ErrHostRecordNotFound) {
		t.Fatalf("expected host not found, got %v", err)
	}
}

func TestResourceProviderStore(t *testing.T) {
	ctx := context.Background()
	provider := domain.ResourceProvider{UUID: "rp-1", Name: "root", RootProviderID: "rp-1", Generation: 1, Traits: []string{"ssd"}, Inventories: map[string]domain.ProviderInventory{"disk": {Total: 10}}}
	if err := testStore(&fakePool{}).SaveResourceProvider(ctx, provider); err != nil {
		t.Fatalf("SaveResourceProvider: %v", err)
	}
	if err := testStore(&fakePool{execErr: errDriver}).SaveResourceProvider(ctx, provider); !errors.Is(err, errDriver) {
		t.Fatalf("expected save error, got %v", err)
	}

	row := fakeRow{values: []any{"rp-1", "root", "parent-1", "rp-1", int64(2), []string{"ssd"}, []byte(`{"disk":{"total":10}}`)}}
	got, err := testStore(&fakePool{row: row}).GetResourceProvider(ctx, "rp-1")
	if err != nil || got.ParentProviderID != "parent-1" || got.Inventories["disk"].Total != 10 {
		t.Fatalf("GetResourceProvider: %v %#v", err, got)
	}
	childRow := fakeRow{values: []any{"rp-2", "child", nil, "rp-1", int64(1), []string{}, []byte(`{}`)}}
	if got, err := testStore(&fakePool{row: childRow}).GetResourceProvider(ctx, "rp-2"); err != nil || got.ParentProviderID != "" {
		t.Fatalf("GetResourceProvider child: %v %#v", err, got)
	}
	if _, err := testStore(&fakePool{row: fakeRow{err: pgx.ErrNoRows}}).GetResourceProvider(ctx, "missing"); !errors.Is(err, ports.ErrResourceProviderNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
	if _, err := testStore(&fakePool{row: fakeRow{err: errDriver}}).GetResourceProvider(ctx, "rp-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}

	items, err := testStore(&fakePool{rows: &fakeRows{values: [][]any{row.values}}}).ListResourceProviders(ctx, "rp-1")
	if err != nil || len(items) != 1 || items[0].UUID != "rp-1" {
		t.Fatalf("ListResourceProviders: %v %#v", err, items)
	}
	if _, err := testStore(&fakePool{queryErr: errDriver}).ListResourceProviders(ctx, ""); !errors.Is(err, errDriver) {
		t.Fatalf("expected query error, got %v", err)
	}
	if _, err := testStore(&fakePool{rows: &fakeRows{values: [][]any{row.values}, scanErr: errDriver}}).ListResourceProviders(ctx, ""); !errors.Is(err, errDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	if _, err := testStore(&fakePool{rows: &fakeRows{err: errDriver}}).ListResourceProviders(ctx, ""); !errors.Is(err, errDriver) {
		t.Fatalf("expected rows error, got %v", err)
	}
	if err := testStore(&fakePool{}).DeleteResourceProvider(ctx, "rp-1"); err != nil {
		t.Fatalf("DeleteResourceProvider: %v", err)
	}
	if err := testStore(&fakePool{execErr: errDriver}).DeleteResourceProvider(ctx, "rp-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected delete error, got %v", err)
	}
}

func TestCreateReservationStore(t *testing.T) {
	ctx := context.Background()
	reservation := domain.Reservation{ID: "rsv-1", HostID: "host-a", ProjectID: "proj-1", VCPUs: 2, MemoryMB: 1024, DiskGB: 10, ExpiresAt: time.Now().Add(time.Hour).Unix(), CreatedAt: time.Now().Unix()}
	hostValues := []any{true, false, 8, 1, 16384, 1024, 500, 10}

	success := &fakePool{tx: &fakeTx{queryRow: fakeRow{values: hostValues}}}
	if err := testStore(success).CreateReservation(ctx, reservation); err != nil {
		t.Fatalf("CreateReservation: %v", err)
	}

	if err := testStore(&fakePool{beginErr: errDriver}).CreateReservation(ctx, reservation); !errors.Is(err, errDriver) {
		t.Fatalf("expected begin error, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{queryRow: fakeRow{err: pgx.ErrNoRows}}}).CreateReservation(ctx, reservation); !errors.Is(err, ports.ErrHostRecordNotFound) {
		t.Fatalf("expected host not found, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{queryRow: fakeRow{err: errDriver}}}).CreateReservation(ctx, reservation); !errors.Is(err, errDriver) {
		t.Fatalf("expected host scan error, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{queryRow: fakeRow{values: []any{false, false, 8, 0, 16384, 0, 500, 0}}}}).CreateReservation(ctx, reservation); !errors.Is(err, ports.ErrInsufficientCapacity) {
		t.Fatalf("expected insufficient capacity, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{queryRow: fakeRow{values: hostValues}, execErrs: []error{errDriver}}}).CreateReservation(ctx, reservation); !errors.Is(err, errDriver) {
		t.Fatalf("expected allocation error, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{queryRow: fakeRow{values: hostValues}, execErrs: []error{nil, errDriver}}}).CreateReservation(ctx, reservation); !errors.Is(err, errDriver) {
		t.Fatalf("expected insert error, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{queryRow: fakeRow{values: hostValues}, commitErr: errDriver}}).CreateReservation(ctx, reservation); !errors.Is(err, errDriver) {
		t.Fatalf("expected commit error, got %v", err)
	}
}

func TestGetAndDeleteReservationStore(t *testing.T) {
	ctx := context.Background()
	expires := time.Now().Add(time.Hour)
	created := time.Now().Add(-time.Hour)
	row := fakeRow{values: []any{"rsv-1", "host-a", "proj-1", "srv-1", 2, 1024, 10, int64(5), expires, created}}

	got, err := testStore(&fakePool{row: row}).GetReservation(ctx, "rsv-1")
	if err != nil || got.ID != "rsv-1" || got.ExpiresAt != expires.Unix() || got.CreatedAt != created.Unix() {
		t.Fatalf("GetReservation: %v %#v", err, got)
	}
	if _, err := testStore(&fakePool{row: fakeRow{err: pgx.ErrNoRows}}).GetReservation(ctx, "missing"); !errors.Is(err, errOpNotFound) {
		t.Fatalf("expected operation not found, got %v", err)
	}
	if _, err := testStore(&fakePool{row: fakeRow{err: errDriver}}).GetReservation(ctx, "rsv-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}

	if err := testStore(&fakePool{tx: &fakeTx{queryRow: fakeRow{values: []any{"host-a", 2, 1024, 10}}}}).DeleteReservation(ctx, "rsv-1"); err != nil {
		t.Fatalf("DeleteReservation: %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{queryRow: fakeRow{err: pgx.ErrNoRows}}}).DeleteReservation(ctx, "missing"); err != nil {
		t.Fatalf("DeleteReservation missing: %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{queryRow: fakeRow{err: errDriver}}}).DeleteReservation(ctx, "rsv-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{queryRow: fakeRow{values: []any{"host-a", 2, 1024, 10}}, execErrs: []error{errDriver}}}).DeleteReservation(ctx, "rsv-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected delete error, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{queryRow: fakeRow{values: []any{"host-a", 2, 1024, 10}}, execErrs: []error{nil, errDriver}}}).DeleteReservation(ctx, "rsv-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected release error, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{queryRow: fakeRow{values: []any{"host-a", 2, 1024, 10}}, commitErr: errDriver}}).DeleteReservation(ctx, "rsv-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected commit error, got %v", err)
	}
	if err := testStore(&fakePool{beginErr: errDriver}).DeleteReservation(ctx, "rsv-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected begin error, got %v", err)
	}
}

func TestDeleteReservationByHostAndProjectStore(t *testing.T) {
	ctx := context.Background()
	success := &fakeTx{queryRowFn: func(sql string) pgx.Row {
		if strings.Contains(sql, "SUM") {
			return fakeRow{values: []any{2, 1024, 10}}
		}
		return fakeRow{values: []any{"host-a"}}
	}}
	if err := testStore(&fakePool{tx: success}).DeleteReservationByHostAndProject(ctx, "host-a", "proj-1"); err != nil {
		t.Fatalf("DeleteReservationByHostAndProject: %v", err)
	}

	empty := &fakeTx{queryRowFn: func(sql string) pgx.Row {
		if strings.Contains(sql, "SUM") {
			return fakeRow{values: []any{0, 0, 0}}
		}
		return fakeRow{values: []any{"host-a"}}
	}}
	if err := testStore(&fakePool{tx: empty}).DeleteReservationByHostAndProject(ctx, "host-a", "proj-1"); err != nil {
		t.Fatalf("DeleteReservationByHostAndProject empty: %v", err)
	}

	if err := testStore(&fakePool{beginErr: errDriver}).DeleteReservationByHostAndProject(ctx, "host-a", "proj-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected begin error, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{queryRowFn: func(string) pgx.Row { return fakeRow{err: pgx.ErrNoRows} }}}).DeleteReservationByHostAndProject(ctx, "host-a", "proj-1"); err != nil {
		t.Fatalf("expected missing host to be ignored, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{queryRowFn: func(sql string) pgx.Row {
		if strings.Contains(sql, "SUM") {
			return fakeRow{err: errDriver}
		}
		return fakeRow{values: []any{"host-a"}}
	}}}).DeleteReservationByHostAndProject(ctx, "host-a", "proj-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected sum error, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{queryRowFn: func(sql string) pgx.Row {
		if strings.Contains(sql, "SUM") {
			return fakeRow{values: []any{2, 1024, 10}}
		}
		return fakeRow{values: []any{"host-a"}}
	}, execErrs: []error{errDriver}}}).DeleteReservationByHostAndProject(ctx, "host-a", "proj-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected delete error, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{queryRowFn: func(sql string) pgx.Row {
		if strings.Contains(sql, "SUM") {
			return fakeRow{values: []any{2, 1024, 10}}
		}
		return fakeRow{values: []any{"host-a"}}
	}, execErrs: []error{nil, errDriver}}}).DeleteReservationByHostAndProject(ctx, "host-a", "proj-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected release error, got %v", err)
	}
	if err := testStore(&fakePool{tx: &fakeTx{queryRowFn: func(sql string) pgx.Row {
		if strings.Contains(sql, "SUM") {
			return fakeRow{values: []any{2, 1024, 10}}
		}
		return fakeRow{values: []any{"host-a"}}
	}, commitErr: errDriver}}).DeleteReservationByHostAndProject(ctx, "host-a", "proj-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected commit error, got %v", err)
	}
}

func TestListReservationsAndCount(t *testing.T) {
	ctx := context.Background()
	expires := time.Now().Add(time.Hour)
	row := []any{"rsv-1", "host-a", "proj-1", "srv-1", 2, 1024, 10, int64(5), expires, time.Now()}

	items, err := testStore(&fakePool{rows: &fakeRows{values: [][]any{row}}}).ListReservationsByProject(ctx, "proj-1")
	if err != nil || len(items) != 1 || items[0].ID != "rsv-1" {
		t.Fatalf("ListReservationsByProject: %v %#v", err, items)
	}
	if _, err := testStore(&fakePool{queryErr: errDriver}).ListReservationsByProject(ctx, "proj-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected query error, got %v", err)
	}
	if _, err := testStore(&fakePool{rows: &fakeRows{values: [][]any{row}, scanErr: errDriver}}).ListReservationsByProject(ctx, "proj-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	if _, err := testStore(&fakePool{rows: &fakeRows{err: errDriver}}).ListReservationsByProject(ctx, "proj-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected rows error, got %v", err)
	}

	count, err := testStore(&fakePool{row: fakeRow{values: []any{3}}}).CountProjectInstancesOnHost(ctx, "host-a", "proj-1")
	if err != nil || count != 3 {
		t.Fatalf("CountProjectInstancesOnHost: %v %d", err, count)
	}
	if _, err := testStore(&fakePool{row: fakeRow{err: errDriver}}).CountProjectInstancesOnHost(ctx, "host-a", "proj-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
}

func TestCleanupExpiredReservationsStore(t *testing.T) {
	ctx := context.Background()
	rows := &fakeRows{values: [][]any{
		{"host-a", 2, 1024, 10},
		{"host-a", 1, 512, 5},
	}}
	if count, err := testStore(&fakePool{tx: &fakeTx{queryRows: rows}}).CleanupExpiredReservations(ctx); err != nil || count != 2 {
		t.Fatalf("CleanupExpiredReservations: %v %d", err, count)
	}
	if _, err := testStore(&fakePool{beginErr: errDriver}).CleanupExpiredReservations(ctx); !errors.Is(err, errDriver) {
		t.Fatalf("expected begin error, got %v", err)
	}
	if _, err := testStore(&fakePool{tx: &fakeTx{queryErr: errDriver}}).CleanupExpiredReservations(ctx); !errors.Is(err, errDriver) {
		t.Fatalf("expected query error, got %v", err)
	}
	if _, err := testStore(&fakePool{tx: &fakeTx{queryRows: &fakeRows{values: [][]any{{"host-a", 1, 1, 1}}, scanErr: errDriver}}}).CleanupExpiredReservations(ctx); !errors.Is(err, errDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	if _, err := testStore(&fakePool{tx: &fakeTx{queryRows: &fakeRows{err: errDriver}}}).CleanupExpiredReservations(ctx); !errors.Is(err, errDriver) {
		t.Fatalf("expected rows error, got %v", err)
	}
	if _, err := testStore(&fakePool{tx: &fakeTx{queryRows: &fakeRows{values: [][]any{{"host-a", 1, 1, 1}}}, execErrs: []error{errDriver}}}).CleanupExpiredReservations(ctx); !errors.Is(err, errDriver) {
		t.Fatalf("expected update error, got %v", err)
	}
	if _, err := testStore(&fakePool{tx: &fakeTx{queryRows: &fakeRows{values: [][]any{{"host-a", 1, 1, 1}}}, commitErr: errDriver}}).CleanupExpiredReservations(ctx); !errors.Is(err, errDriver) {
		t.Fatalf("expected commit error, got %v", err)
	}
}
