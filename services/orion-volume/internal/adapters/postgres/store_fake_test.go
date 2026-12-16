package postgres

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	volumekit "github.com/horizon/orion/libs/go/kit/volume"
	"github.com/horizon/orion/services/orion-volume/internal/ports"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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

type fakePool struct {
	execErr  error
	queryErr error
	tag      pgconn.CommandTag
	row      pgx.Row
	rows     pgx.Rows
	rowFn    func(string) pgx.Row
	queryFn  func(string) (pgx.Rows, error)
	sql      string
	args     []any
}

func (p *fakePool) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	p.sql = sql
	p.args = args
	if p.execErr != nil {
		return pgconn.CommandTag{}, p.execErr
	}
	if p.tag.String() == "" {
		return pgconn.NewCommandTag("UPDATE 1"), nil
	}
	return p.tag, nil
}

func (p *fakePool) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	p.sql = sql
	p.args = args
	if p.queryFn != nil {
		return p.queryFn(sql)
	}
	if p.queryErr != nil {
		return nil, p.queryErr
	}
	return p.rows, nil
}

func (p *fakePool) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	p.sql = sql
	p.args = args
	if p.rowFn != nil {
		return p.rowFn(sql)
	}
	return p.row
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
		case *time.Time:
			stamp, ok := value.(time.Time)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not time.Time", i, value)
			}
			*pointer = stamp
		default:
			return fmt.Errorf("scan: unsupported destination %T", target)
		}
	}
	return nil
}

func testStore(pool pgxPool) *Store { return &Store{pool: pool, schema: "orion_volume"} }

func TestQuotaAllocation(t *testing.T) {
	ctx := context.Background()
	store := testStore(&fakePool{row: fakeRow{values: []any{1}}})
	if err := store.AllocateProjectQuota(ctx, "proj-1", 1, 10); err != nil {
		t.Fatalf("AllocateProjectQuota: %v", err)
	}

	store = testStore(&fakePool{row: fakeRow{err: pgx.ErrNoRows}})
	if err := store.AllocateProjectQuota(ctx, "proj-1", 1, 10); !errors.Is(err, ports.ErrQuotaExceeded) {
		t.Fatalf("expected quota exceeded, got %v", err)
	}

	store = testStore(&fakePool{execErr: errDriver})
	if err := store.AllocateProjectQuota(ctx, "proj-1", 1, 10); !errors.Is(err, errDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}

	store = testStore(&fakePool{row: fakeRow{err: errDriver}})
	if err := store.AllocateProjectQuota(ctx, "proj-1", 1, 10); !errors.Is(err, errDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
}

func TestQuotaRelease(t *testing.T) {
	ctx := context.Background()
	if err := testStore(&fakePool{}).ReleaseProjectQuota(ctx, "proj-1", 1, 10); err != nil {
		t.Fatalf("ReleaseProjectQuota: %v", err)
	}
	if err := testStore(&fakePool{execErr: errDriver}).ReleaseProjectQuota(ctx, "proj-1", 1, 10); !errors.Is(err, errDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}
}

func TestFinalizers(t *testing.T) {
	ctx := context.Background()
	store := testStore(&fakePool{rows: &fakeRows{values: [][]any{{"backend.delete"}, {"quota.release"}}}})
	if err := store.EnsureFinalizers(ctx, "volume", "vol-1", []string{"backend.delete", "quota.release"}); err != nil {
		t.Fatalf("EnsureFinalizers: %v", err)
	}
	items, err := store.ListFinalizers(ctx, "volume", "vol-1")
	if err != nil || len(items) != 2 || items[0] != "backend.delete" {
		t.Fatalf("ListFinalizers: %v %#v", err, items)
	}
	if err := store.RemoveFinalizer(ctx, "volume", "vol-1", "backend.delete"); err != nil {
		t.Fatalf("RemoveFinalizer: %v", err)
	}

	if err := testStore(&fakePool{execErr: errDriver}).EnsureFinalizers(ctx, "volume", "vol-1", []string{"x"}); !errors.Is(err, errDriver) {
		t.Fatalf("expected ensure error, got %v", err)
	}
	if err := testStore(&fakePool{execErr: errDriver}).RemoveFinalizer(ctx, "volume", "vol-1", "x"); !errors.Is(err, errDriver) {
		t.Fatalf("expected remove error, got %v", err)
	}
	if _, err := testStore(&fakePool{queryErr: errDriver}).ListFinalizers(ctx, "volume", "vol-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected query error, got %v", err)
	}
	if _, err := testStore(&fakePool{rows: &fakeRows{values: [][]any{{"x"}}, scanErr: errDriver}}).ListFinalizers(ctx, "volume", "vol-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	if _, err := testStore(&fakePool{rows: &fakeRows{err: errDriver}}).ListFinalizers(ctx, "volume", "vol-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected rows error, got %v", err)
	}
}

func TestSaveAndGetVolume(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	volume := volumekit.Volume{ID: "vol-1", ProjectID: "proj-1", Name: "data", SizeGB: 10, CellID: "cell-a", HostID: "host-a", Status: "available", BackendType: "lvm", DevicePath: "/dev/x", AttachedServerID: "srv-1", CreatedAt: now, UpdatedAt: now}

	pool := &fakePool{}
	if err := testStore(pool).SaveVolume(ctx, volume); err != nil {
		t.Fatalf("SaveVolume: %v", err)
	}
	if len(pool.args) != 12 {
		t.Fatalf("unexpected save args: %#v", pool.args)
	}
	if err := testStore(&fakePool{execErr: errDriver}).SaveVolume(ctx, volume); !errors.Is(err, errDriver) {
		t.Fatalf("expected save error, got %v", err)
	}

	row := fakeRow{values: []any{"vol-1", "proj-1", "data", 10, "cell-a", "host-a", "available", "lvm", "/dev/x", "srv-1", now, now}}
	got, err := testStore(&fakePool{row: row}).GetVolume(ctx, "vol-1")
	if err != nil {
		t.Fatalf("GetVolume: %v", err)
	}
	if got.ID != "vol-1" || got.SizeGB != 10 || got.AttachedServerID != "srv-1" || !got.CreatedAt.Equal(now) {
		t.Fatalf("unexpected volume: %#v", got)
	}
	if _, err := testStore(&fakePool{row: fakeRow{err: pgx.ErrNoRows}}).GetVolume(ctx, "missing"); !errors.Is(err, ports.ErrVolumeRecordNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
	if _, err := testStore(&fakePool{row: fakeRow{err: errDriver}}).GetVolume(ctx, "vol-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
}

func TestListAndDeleteVolumes(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	row := []any{"vol-1", "proj-1", "data", 10, "cell-a", "host-a", "available", "lvm", "", "", now, now}

	items, err := testStore(&fakePool{rows: &fakeRows{values: [][]any{row}}}).ListVolumes(ctx)
	if err != nil || len(items) != 1 || items[0].ID != "vol-1" {
		t.Fatalf("ListVolumes: %v %#v", err, items)
	}
	if _, err := testStore(&fakePool{queryErr: errDriver}).ListVolumes(ctx); !errors.Is(err, errDriver) {
		t.Fatalf("expected query error, got %v", err)
	}
	if _, err := testStore(&fakePool{rows: &fakeRows{values: [][]any{row}, scanErr: errDriver}}).ListVolumes(ctx); !errors.Is(err, errDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	if _, err := testStore(&fakePool{rows: &fakeRows{err: errDriver}}).ListVolumes(ctx); !errors.Is(err, errDriver) {
		t.Fatalf("expected rows error, got %v", err)
	}

	if err := testStore(&fakePool{}).DeleteVolume(ctx, "vol-1"); err != nil {
		t.Fatalf("DeleteVolume: %v", err)
	}
	if err := testStore(&fakePool{execErr: errDriver}).DeleteVolume(ctx, "vol-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected delete error, got %v", err)
	}
}

func TestSnapshotStore(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	snapshot := volumekit.VolumeSnapshot{ID: "snap-1", VolumeID: "vol-1", ProjectID: "proj-1", Name: "snap", SizeGB: 10, Status: "available", CreatedAt: now, UpdatedAt: now}

	if err := testStore(&fakePool{}).SaveSnapshot(ctx, snapshot); err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}
	if err := testStore(&fakePool{execErr: errDriver}).SaveSnapshot(ctx, snapshot); !errors.Is(err, errDriver) {
		t.Fatalf("expected save error, got %v", err)
	}

	row := fakeRow{values: []any{"snap-1", "vol-1", "proj-1", "snap", 10, "available", now, now}}
	got, err := testStore(&fakePool{row: row}).GetSnapshot(ctx, "snap-1")
	if err != nil || got.Name != "snap" || got.SizeGB != 10 {
		t.Fatalf("GetSnapshot: %v %#v", err, got)
	}
	if _, err := testStore(&fakePool{row: fakeRow{err: pgx.ErrNoRows}}).GetSnapshot(ctx, "missing"); !errors.Is(err, ports.ErrSnapshotRecordNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
	if _, err := testStore(&fakePool{row: fakeRow{err: errDriver}}).GetSnapshot(ctx, "snap-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}

	snapshotRow := []any{"snap-1", "vol-1", "proj-1", "snap", 10, "available", now, now}
	items, err := testStore(&fakePool{rows: &fakeRows{values: [][]any{snapshotRow}}}).ListSnapshots(ctx, "proj-1", "vol-1")
	if err != nil || len(items) != 1 || items[0].ID != "snap-1" {
		t.Fatalf("ListSnapshots: %v %#v", err, items)
	}
	if _, err := testStore(&fakePool{queryErr: errDriver}).ListSnapshots(ctx, "", ""); !errors.Is(err, errDriver) {
		t.Fatalf("expected query error, got %v", err)
	}
	if _, err := testStore(&fakePool{rows: &fakeRows{values: [][]any{snapshotRow}, scanErr: errDriver}}).ListSnapshots(ctx, "", ""); !errors.Is(err, errDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	if _, err := testStore(&fakePool{rows: &fakeRows{err: errDriver}}).ListSnapshots(ctx, "", ""); !errors.Is(err, errDriver) {
		t.Fatalf("expected rows error, got %v", err)
	}

	if err := testStore(&fakePool{}).DeleteSnapshot(ctx, "snap-1"); err != nil {
		t.Fatalf("DeleteSnapshot: %v", err)
	}
	if err := testStore(&fakePool{execErr: errDriver}).DeleteSnapshot(ctx, "snap-1"); !errors.Is(err, errDriver) {
		t.Fatalf("expected delete error, got %v", err)
	}
}
