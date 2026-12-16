package postgres

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	volumekit "github.com/horizon/orion/libs/go/kit/volume"
	"github.com/horizon/orion/services/orion-volume/internal/ports"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The adapter is verified against a real PostgreSQL instance. Set
// ORION_TEST_DB_DSN to run it; the default test run skips when no database is
// available so unit tests stay hermetic.
func openTestStore(t *testing.T) (*Store, *pgxpool.Pool) {
	t.Helper()
	dsn := os.Getenv("ORION_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("ORION_TEST_DB_DSN not set; skipping PostgreSQL adapter integration test")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	store, err := New(ctx, pool)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return store, pool
}

func suffix() string {
	return fmt.Sprintf("%d", time.Now().UnixNano())
}

func TestStoreVolumeLifecycle(t *testing.T) {
	store, _ := openTestStore(t)
	ctx := context.Background()
	id := "vol-" + suffix()
	now := time.Now().UTC().Truncate(time.Microsecond)

	volume := volumekit.Volume{
		ID:          id,
		ProjectID:   "proj-test",
		Name:        "data",
		SizeGB:      10,
		CellID:      "cell-a",
		HostID:      "host-a",
		Status:      "available",
		BackendType: "lvm",
		DevicePath:  "/dev/orion/" + id,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := store.SaveVolume(ctx, volume); err != nil {
		t.Fatalf("SaveVolume: %v", err)
	}

	got, err := store.GetVolume(ctx, id)
	if err != nil {
		t.Fatalf("GetVolume: %v", err)
	}
	if got.Name != "data" || got.SizeGB != 10 || got.DevicePath != volume.DevicePath || got.HostID != "host-a" {
		t.Fatalf("unexpected volume: %#v", got)
	}
	if !got.CreatedAt.Equal(now) || !got.UpdatedAt.Equal(now) {
		t.Fatalf("unexpected timestamps: %#v", got)
	}

	volume.Status = "in-use"
	volume.AttachedServerID = "srv-1"
	volume.UpdatedAt = now.Add(time.Minute)
	if err := store.SaveVolume(ctx, volume); err != nil {
		t.Fatalf("SaveVolume update: %v", err)
	}
	got, err = store.GetVolume(ctx, id)
	if err != nil || got.Status != "in-use" || got.AttachedServerID != "srv-1" {
		t.Fatalf("expected updated volume, got %#v (%v)", got, err)
	}

	items, err := store.ListVolumes(ctx)
	if err != nil {
		t.Fatalf("ListVolumes: %v", err)
	}
	found := false
	for _, item := range items {
		if item.ID == id {
			found = true
		}
	}
	if !found {
		t.Fatal("expected listed volume")
	}

	if err := store.DeleteVolume(ctx, id); err != nil {
		t.Fatalf("DeleteVolume: %v", err)
	}
	if _, err := store.GetVolume(ctx, id); !errors.Is(err, ports.ErrVolumeRecordNotFound) {
		t.Fatalf("expected not found after delete, got %v", err)
	}
}

func TestStoreQuotaLifecycle(t *testing.T) {
	store, pool := openTestStore(t)
	ctx := context.Background()
	projectID := "proj-" + suffix()

	if err := store.AllocateProjectQuota(ctx, projectID, 1, 10); err != nil {
		t.Fatalf("AllocateProjectQuota: %v", err)
	}
	if err := store.ReleaseProjectQuota(ctx, projectID, 1, 10); err != nil {
		t.Fatalf("ReleaseProjectQuota: %v", err)
	}

	if _, err := pool.Exec(ctx, `UPDATE orion_volume.project_quotas SET volumes_limit=0, volume_gb_limit=0 WHERE project_id=$1`, projectID); err != nil {
		t.Fatalf("tighten quota: %v", err)
	}
	if err := store.AllocateProjectQuota(ctx, projectID, 1, 1); !errors.Is(err, ports.ErrQuotaExceeded) {
		t.Fatalf("expected quota exceeded, got %v", err)
	}
}

func TestStoreFinalizersLifecycle(t *testing.T) {
	store, _ := openTestStore(t)
	ctx := context.Background()
	resourceID := "vol-" + suffix()

	if err := store.EnsureFinalizers(ctx, "volume", resourceID, []string{"backend.delete", "quota.release"}); err != nil {
		t.Fatalf("EnsureFinalizers: %v", err)
	}
	if err := store.EnsureFinalizers(ctx, "volume", resourceID, []string{"backend.delete"}); err != nil {
		t.Fatalf("EnsureFinalizers idempotent: %v", err)
	}
	items, err := store.ListFinalizers(ctx, "volume", resourceID)
	if err != nil {
		t.Fatalf("ListFinalizers: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected two finalizers, got %#v", items)
	}
	if err := store.RemoveFinalizer(ctx, "volume", resourceID, "backend.delete"); err != nil {
		t.Fatalf("RemoveFinalizer: %v", err)
	}
	items, err = store.ListFinalizers(ctx, "volume", resourceID)
	if err != nil || len(items) != 1 || items[0] != "quota.release" {
		t.Fatalf("unexpected finalizers after remove: %#v (%v)", items, err)
	}
	if err := store.RemoveFinalizer(ctx, "volume", resourceID, "quota.release"); err != nil {
		t.Fatalf("RemoveFinalizer: %v", err)
	}
}

func TestStoreSnapshotLifecycle(t *testing.T) {
	store, _ := openTestStore(t)
	ctx := context.Background()
	volumeID := "vol-" + suffix()
	snapshotID := "snap-" + suffix()
	now := time.Now().UTC().Truncate(time.Microsecond)

	if err := store.SaveVolume(ctx, volumekit.Volume{ID: volumeID, ProjectID: "proj-test", Name: "data", SizeGB: 10, Status: "available", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveVolume: %v", err)
	}

	snapshot := volumekit.VolumeSnapshot{
		ID:        snapshotID,
		VolumeID:  volumeID,
		ProjectID: "proj-test",
		Name:      "snap",
		SizeGB:    10,
		Status:    "available",
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := store.SaveSnapshot(ctx, snapshot); err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}
	got, err := store.GetSnapshot(ctx, snapshotID)
	if err != nil {
		t.Fatalf("GetSnapshot: %v", err)
	}
	if got.VolumeID != volumeID || got.Name != "snap" || got.SizeGB != 10 || got.Status != "available" {
		t.Fatalf("unexpected snapshot: %#v", got)
	}

	snapshot.Name = "renamed"
	snapshot.Status = "deleting"
	if err := store.SaveSnapshot(ctx, snapshot); err != nil {
		t.Fatalf("SaveSnapshot update: %v", err)
	}
	items, err := store.ListSnapshots(ctx, "proj-test", volumeID)
	if err != nil {
		t.Fatalf("ListSnapshots: %v", err)
	}
	found := false
	for _, item := range items {
		if item.ID == snapshotID && item.Name == "renamed" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected listed snapshot, got %#v", items)
	}

	if err := store.DeleteSnapshot(ctx, snapshotID); err != nil {
		t.Fatalf("DeleteSnapshot: %v", err)
	}
	if _, err := store.GetSnapshot(ctx, snapshotID); !errors.Is(err, ports.ErrSnapshotRecordNotFound) {
		t.Fatalf("expected snapshot not found, got %v", err)
	}
}
