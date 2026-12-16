package postgres

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/horizon/orion/services/orion-placement/internal/domain"
	"github.com/horizon/orion/services/orion-placement/internal/ports"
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

func unique(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
}

func testHost(id string) domain.Host {
	return domain.Host{
		HostID:              id,
		CellID:              "cell-test",
		Group:               "general",
		Enabled:             true,
		NodeAgentURL:        "http://" + id + ":8084",
		VolumeHostAgentURL:  "grpc://" + id + ":50055",
		NetworkHostAgentURL: "grpc://" + id + ":50054",
		Traits:              []string{"general", "kvm"},
		Inventory: domain.Inventory{
			VCPUsTotal:    8,
			MemoryMBTotal: 16384,
			DiskGBTotal:   500,
			NUMA:          []domain.NUMANode{{ID: 0, VCPUs: []int{0, 1}, MemoryMBTotal: 8192}},
			GPUs:          []domain.GPUDevice{{ID: "gpu0", Vendor: "NVIDIA", Traits: []string{"gpu"}}},
		},
		Generation:       1,
		AvailabilityZone: "az-1",
		Topology:         domain.Topology{Datacenter: "dc-1", Rack: "rack-1", HostAggregate: "agg-1"},
	}
}

func TestStoreHostLifecycle(t *testing.T) {
	store, _ := openTestStore(t)
	ctx := context.Background()
	host := testHost(unique("host"))

	if err := store.SaveHost(ctx, host); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	got, err := store.GetHost(ctx, host.HostID)
	if err != nil {
		t.Fatalf("GetHost: %v", err)
	}
	if got.CellID != "cell-test" || got.Inventory.VCPUsTotal != 8 || got.AvailabilityZone != "az-1" || got.Topology.Rack != "rack-1" {
		t.Fatalf("unexpected host: %#v", got)
	}
	if len(got.Inventory.NUMA) != 1 || len(got.Inventory.NUMA[0].VCPUs) != 2 || len(got.Inventory.GPUs) != 1 {
		t.Fatalf("expected inventory details, got %#v", got.Inventory)
	}
	if len(got.Traits) != 2 || got.Traits[0] != "general" || got.Traits[1] != "kvm" {
		t.Fatalf("unexpected traits: %#v", got.Traits)
	}

	host.Drained = true
	host.Generation = 2
	if err := store.SaveHost(ctx, host); err != nil {
		t.Fatalf("SaveHost update: %v", err)
	}
	got, err = store.GetHost(ctx, host.HostID)
	if err != nil || !got.Drained || got.Generation != 2 {
		t.Fatalf("expected updated host, got %#v (%v)", got, err)
	}

	hosts, err := store.ListHosts(ctx)
	if err != nil {
		t.Fatalf("ListHosts: %v", err)
	}
	found := false
	for _, item := range hosts {
		if item.HostID == host.HostID {
			found = true
		}
	}
	if !found {
		t.Fatal("expected listed host")
	}

	if _, err := store.GetHost(ctx, "missing-"+host.HostID); !errors.Is(err, ports.ErrHostRecordNotFound) {
		t.Fatalf("expected host not found, got %v", err)
	}
}

func TestStoreUpdateAllocationConflicts(t *testing.T) {
	store, _ := openTestStore(t)
	ctx := context.Background()
	host := testHost(unique("host-alloc"))
	if err := store.SaveHost(ctx, host); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}

	updated, err := store.UpdateAllocation(ctx, domain.AllocationUpdate{HostID: host.HostID, ExpectedGen: host.Generation, DeltaVCPUs: 2, DeltaMemoryMB: 1024, DeltaDiskGB: 10})
	if err != nil {
		t.Fatalf("UpdateAllocation: %v", err)
	}
	if updated.Inventory.VCPUsAllocated != 2 || updated.Generation != host.Generation+1 {
		t.Fatalf("unexpected updated host: %#v", updated)
	}

	if _, err := store.UpdateAllocation(ctx, domain.AllocationUpdate{HostID: host.HostID, ExpectedGen: host.Generation}); !errors.Is(err, ports.ErrConcurrentUpdate) {
		t.Fatalf("expected concurrent update, got %v", err)
	}
	if _, err := store.UpdateAllocation(ctx, domain.AllocationUpdate{HostID: "missing-" + host.HostID, ExpectedGen: 1}); !errors.Is(err, ports.ErrHostRecordNotFound) {
		t.Fatalf("expected host not found, got %v", err)
	}
}

func TestStoreResourceProviderLifecycle(t *testing.T) {
	store, _ := openTestStore(t)
	ctx := context.Background()
	rootID := unique("rp-root")
	childID := unique("rp-child")

	root := domain.ResourceProvider{
		UUID:           rootID,
		Name:           "root",
		RootProviderID: rootID,
		Generation:     1,
		Traits:         []string{"ssd"},
		Inventories:    map[string]domain.ProviderInventory{"disk": {Total: 100, Used: 10}},
	}
	if err := store.SaveResourceProvider(ctx, root); err != nil {
		t.Fatalf("SaveResourceProvider: %v", err)
	}
	child := domain.ResourceProvider{UUID: childID, Name: "child", ParentProviderID: rootID, RootProviderID: rootID, Generation: 1, Traits: []string{}}
	if err := store.SaveResourceProvider(ctx, child); err != nil {
		t.Fatalf("SaveResourceProvider child: %v", err)
	}

	got, err := store.GetResourceProvider(ctx, childID)
	if err != nil {
		t.Fatalf("GetResourceProvider: %v", err)
	}
	if got.ParentProviderID != rootID || got.RootProviderID != rootID {
		t.Fatalf("unexpected provider: %#v", got)
	}
	gotRoot, err := store.GetResourceProvider(ctx, rootID)
	if err != nil || gotRoot.Inventories["disk"].Total != 100 {
		t.Fatalf("unexpected root provider: %#v (%v)", gotRoot, err)
	}

	items, err := store.ListResourceProviders(ctx, rootID)
	if err != nil || len(items) != 2 {
		t.Fatalf("ListResourceProviders: %v %#v", err, items)
	}
	all, err := store.ListResourceProviders(ctx, "")
	if err != nil || len(all) < 2 {
		t.Fatalf("ListResourceProviders all: %v %d", err, len(all))
	}

	if err := store.DeleteResourceProvider(ctx, childID); err != nil {
		t.Fatalf("DeleteResourceProvider: %v", err)
	}
	if _, err := store.GetResourceProvider(ctx, childID); !errors.Is(err, ports.ErrResourceProviderNotFound) {
		t.Fatalf("expected provider not found, got %v", err)
	}
	if err := store.DeleteResourceProvider(ctx, rootID); err != nil {
		t.Fatalf("DeleteResourceProvider root: %v", err)
	}
}

func TestStoreReservationLifecycle(t *testing.T) {
	store, pool := openTestStore(t)
	ctx := context.Background()
	host := testHost(unique("host-res"))
	if err := store.SaveHost(ctx, host); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}

	now := time.Now().UTC()
	reservation := domain.Reservation{
		ID:           unique("rsv"),
		HostID:       host.HostID,
		ProjectID:    "proj-res",
		ServerID:     "srv-1",
		VCPUs:        2,
		MemoryMB:     1024,
		DiskGB:       10,
		FencingToken: now.UnixNano(),
		ExpiresAt:    now.Add(time.Hour).Unix(),
		CreatedAt:    now.Unix(),
	}
	if err := store.CreateReservation(ctx, reservation); err != nil {
		t.Fatalf("CreateReservation: %v", err)
	}
	got, err := store.GetReservation(ctx, reservation.ID)
	if err != nil {
		t.Fatalf("GetReservation: %v", err)
	}
	if got.HostID != host.HostID || got.VCPUs != 2 || got.ExpiresAt != reservation.ExpiresAt {
		t.Fatalf("unexpected reservation: %#v", got)
	}

	count, err := store.CountProjectInstancesOnHost(ctx, host.HostID, "proj-res")
	if err != nil || count != 1 {
		t.Fatalf("CountProjectInstancesOnHost: %v %d", err, count)
	}
	items, err := store.ListReservationsByProject(ctx, "proj-res")
	if err != nil || len(items) != 1 {
		t.Fatalf("ListReservationsByProject: %v %#v", err, items)
	}

	if err := store.DeleteReservation(ctx, reservation.ID); err != nil {
		t.Fatalf("DeleteReservation: %v", err)
	}
	if _, err := store.GetReservation(ctx, reservation.ID); err == nil {
		t.Fatal("expected reservation to be gone")
	}
	if err := store.DeleteReservation(ctx, reservation.ID); err != nil {
		t.Fatalf("DeleteReservation missing: %v", err)
	}

	if _, err := store.GetReservation(ctx, "missing-"+reservation.ID); err == nil {
		t.Fatal("expected missing reservation error")
	}

	missingHost := domain.Reservation{ID: unique("rsv"), HostID: "missing-" + host.HostID, ProjectID: "proj-res", ExpiresAt: now.Add(time.Hour).Unix(), CreatedAt: now.Unix()}
	if err := store.CreateReservation(ctx, missingHost); !errors.Is(err, ports.ErrHostRecordNotFound) {
		t.Fatalf("expected host not found, got %v", err)
	}

	tooLarge := domain.Reservation{ID: unique("rsv"), HostID: host.HostID, ProjectID: "proj-res", VCPUs: 1000, ExpiresAt: now.Add(time.Hour).Unix(), CreatedAt: now.Unix()}
	if err := store.CreateReservation(ctx, tooLarge); !errors.Is(err, ports.ErrInsufficientCapacity) {
		t.Fatalf("expected insufficient capacity, got %v", err)
	}

	hostAfter, err := store.GetHost(ctx, host.HostID)
	if err != nil {
		t.Fatalf("GetHost after delete: %v", err)
	}
	if hostAfter.Inventory.VCPUsAllocated != 0 || hostAfter.Inventory.MemoryAllocatedMB != 0 || hostAfter.Inventory.DiskAllocatedGB != 0 {
		t.Fatalf("expected allocations released, got %#v", hostAfter.Inventory)
	}

	if _, err := pool.Exec(ctx, `UPDATE orion_placement.placement_hosts SET vcpus_allocated=2, memory_mb_allocated=1024, disk_gb_allocated=10 WHERE host_id=$1`, host.HostID); err != nil {
		t.Fatalf("seed allocation: %v", err)
	}
}

func TestStoreReservationBulkOperations(t *testing.T) {
	store, pool := openTestStore(t)
	ctx := context.Background()
	host := testHost(unique("host-bulk"))
	if err := store.SaveHost(ctx, host); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	now := time.Now().UTC()

	first := domain.Reservation{ID: unique("rsv"), HostID: host.HostID, ProjectID: "proj-bulk", VCPUs: 1, MemoryMB: 512, DiskGB: 5, ExpiresAt: now.Add(time.Hour).Unix(), CreatedAt: now.Unix()}
	second := domain.Reservation{ID: unique("rsv"), HostID: host.HostID, ProjectID: "proj-bulk", VCPUs: 1, MemoryMB: 512, DiskGB: 5, ExpiresAt: now.Add(time.Hour).Unix(), CreatedAt: now.Unix()}
	for _, reservation := range []domain.Reservation{first, second} {
		if err := store.CreateReservation(ctx, reservation); err != nil {
			t.Fatalf("CreateReservation: %v", err)
		}
	}

	if err := store.DeleteReservationByHostAndProject(ctx, host.HostID, "proj-bulk"); err != nil {
		t.Fatalf("DeleteReservationByHostAndProject: %v", err)
	}
	items, err := store.ListReservationsByProject(ctx, "proj-bulk")
	if err != nil || len(items) != 0 {
		t.Fatalf("expected reservations removed, got %#v (%v)", items, err)
	}
	if err := store.DeleteReservationByHostAndProject(ctx, "missing-"+host.HostID, "proj-bulk"); err != nil {
		t.Fatalf("DeleteReservationByHostAndProject missing host: %v", err)
	}

	expired := domain.Reservation{ID: unique("rsv"), HostID: host.HostID, ProjectID: "proj-expired", VCPUs: 1, MemoryMB: 256, DiskGB: 5, ExpiresAt: now.Add(-time.Hour).Unix(), CreatedAt: now.Add(-2 * time.Hour).Unix()}
	if _, err := pool.Exec(ctx, `INSERT INTO orion_placement.placement_reservations(id, host_id, project_id, server_id, vcpus, memory_mb, disk_gb, fencing_token, expires_at, created_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		expired.ID, expired.HostID, expired.ProjectID, "", expired.VCPUs, expired.MemoryMB, expired.DiskGB, 1, time.Unix(expired.ExpiresAt, 0), time.Unix(expired.CreatedAt, 0)); err != nil {
		t.Fatalf("insert expired reservation: %v", err)
	}
	count, err := store.CleanupExpiredReservations(ctx)
	if err != nil || count < 1 {
		t.Fatalf("CleanupExpiredReservations: %v %d", err, count)
	}
}
