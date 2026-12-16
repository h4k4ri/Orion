package application

import (
	"context"
	"errors"
	"testing"

	"github.com/horizon/orion/services/orion-placement/internal/domain"
	"github.com/horizon/orion/services/orion-placement/internal/ports"
)

type fakeStore struct {
	hosts         map[string]domain.Host
	providers     map[string]domain.ResourceProvider
	reservations  map[string]domain.Reservation
	getErr        error
	listErr       error
	saveErr       error
	updateAlloc   func(domain.AllocationUpdate) (domain.Host, error)
	createResErr  error
	getResErr     error
	deleteResErr  error
	listResErr    error
	cleanupErr    error
	cleanupCount  int64
	countErr      error
	count         int
	providerGet   func(string) (domain.ResourceProvider, error)
	providerList  func(string) ([]domain.ResourceProvider, error)
	providerSave  error
	providerDel   error
	reservations_ int
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		hosts:        map[string]domain.Host{},
		providers:    map[string]domain.ResourceProvider{},
		reservations: map[string]domain.Reservation{},
	}
}

func (s *fakeStore) SaveHost(_ context.Context, h domain.Host) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	s.hosts[h.HostID] = h
	return nil
}

func (s *fakeStore) GetHost(_ context.Context, hostID string) (domain.Host, error) {
	if s.getErr != nil {
		return domain.Host{}, s.getErr
	}
	h, ok := s.hosts[hostID]
	if !ok {
		return domain.Host{}, ports.ErrHostRecordNotFound
	}
	return h, nil
}

func (s *fakeStore) ListHosts(context.Context) ([]domain.Host, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	items := make([]domain.Host, 0, len(s.hosts))
	for _, h := range s.hosts {
		items = append(items, h)
	}
	return items, nil
}

func (s *fakeStore) UpdateAllocation(_ context.Context, req domain.AllocationUpdate) (domain.Host, error) {
	if s.updateAlloc != nil {
		return s.updateAlloc(req)
	}
	h, ok := s.hosts[req.HostID]
	if !ok {
		return domain.Host{}, ports.ErrHostRecordNotFound
	}
	if h.Generation != req.ExpectedGen {
		return domain.Host{}, ports.ErrConcurrentUpdate
	}
	h.Inventory.VCPUsAllocated += req.DeltaVCPUs
	h.Inventory.MemoryAllocatedMB += req.DeltaMemoryMB
	h.Inventory.DiskAllocatedGB += req.DeltaDiskGB
	h.Generation++
	s.hosts[h.HostID] = h
	return h, nil
}

func (s *fakeStore) CreateReservation(_ context.Context, r domain.Reservation) error {
	if s.createResErr != nil {
		return s.createResErr
	}
	s.reservations[r.ID] = r
	return nil
}

func (s *fakeStore) GetReservation(_ context.Context, id string) (domain.Reservation, error) {
	if s.getResErr != nil {
		return domain.Reservation{}, s.getResErr
	}
	r, ok := s.reservations[id]
	if !ok {
		return domain.Reservation{}, ErrReservationNotFound
	}
	return r, nil
}

func (s *fakeStore) DeleteReservation(_ context.Context, id string) error {
	if s.deleteResErr != nil {
		return s.deleteResErr
	}
	delete(s.reservations, id)
	return nil
}

func (s *fakeStore) DeleteReservationByHostAndProject(context.Context, string, string) error {
	return nil
}

func (s *fakeStore) ListReservationsByProject(_ context.Context, projectID string) ([]domain.Reservation, error) {
	if s.listResErr != nil {
		return nil, s.listResErr
	}
	items := make([]domain.Reservation, 0)
	for _, r := range s.reservations {
		if r.ProjectID == projectID {
			items = append(items, r)
		}
	}
	return items, nil
}

func (s *fakeStore) CountProjectInstancesOnHost(context.Context, string, string) (int, error) {
	return s.count, s.countErr
}

func (s *fakeStore) CleanupExpiredReservations(context.Context) (int64, error) {
	return s.cleanupCount, s.cleanupErr
}

func (s *fakeStore) SaveResourceProvider(_ context.Context, provider domain.ResourceProvider) error {
	if s.providerSave != nil {
		return s.providerSave
	}
	s.providers[provider.UUID] = provider
	return nil
}

func (s *fakeStore) GetResourceProvider(_ context.Context, uuid string) (domain.ResourceProvider, error) {
	if s.providerGet != nil {
		return s.providerGet(uuid)
	}
	provider, ok := s.providers[uuid]
	if !ok {
		return domain.ResourceProvider{}, ports.ErrResourceProviderNotFound
	}
	return provider, nil
}

func (s *fakeStore) ListResourceProviders(_ context.Context, root string) ([]domain.ResourceProvider, error) {
	if s.providerList != nil {
		return s.providerList(root)
	}
	items := make([]domain.ResourceProvider, 0)
	for _, provider := range s.providers {
		if root == "" || provider.RootProviderID == root {
			items = append(items, provider)
		}
	}
	return items, nil
}

func (s *fakeStore) DeleteResourceProvider(_ context.Context, uuid string) error {
	if s.providerDel != nil {
		return s.providerDel
	}
	delete(s.providers, uuid)
	return nil
}

type hostOnlyStore struct{ *fakeStore }

func (hostOnlyStore) SaveResourceProvider(context.Context, domain.ResourceProvider) error {
	return errors.New("unsupported")
}
func (hostOnlyStore) GetResourceProvider(context.Context, string) (domain.ResourceProvider, error) {
	return domain.ResourceProvider{}, errors.New("unsupported")
}
func (hostOnlyStore) ListResourceProviders(context.Context, string) ([]domain.ResourceProvider, error) {
	return nil, errors.New("unsupported")
}
func (hostOnlyStore) DeleteResourceProvider(context.Context, string) error {
	return errors.New("unsupported")
}

type noProviderStore struct{ *fakeStore }

func host(id string, overrides ...func(*domain.Host)) domain.Host {
	h := domain.Host{
		HostID:             id,
		CellID:             "cell-a",
		Group:              "general",
		Enabled:            true,
		NodeAgentURL:       "http://" + id + ":8084",
		VolumeHostAgentURL: "grpc://" + id + ":50055",
		Traits:             []string{"general", "kvm"},
		Inventory: domain.Inventory{
			VCPUsTotal:    16,
			MemoryMBTotal: 32768,
			DiskGBTotal:   1000,
		},
		Generation: 1,
	}
	for _, override := range overrides {
		override(&h)
	}
	return h
}

func seededStore(hosts ...domain.Host) *fakeStore {
	store := newFakeStore()
	for _, h := range hosts {
		store.hosts[h.HostID] = h
	}
	return store
}

func TestNewServiceConfiguredWeights(t *testing.T) {
	service := NewService(newFakeStore(), domain.ScoreWeights{VCPUs: 2, Memory: 0, Disk: 4})
	if service.scoreWeights.VCPUs != 2 || service.scoreWeights.Memory != 1.0/1024.0 || service.scoreWeights.Disk != 4 {
		t.Fatalf("unexpected weights: %#v", service.scoreWeights)
	}
}

func TestRegisterHostNewHostDefaults(t *testing.T) {
	store := newFakeStore()
	service := NewService(store)
	h := service.RegisterHost(context.Background(), domain.RegisterHostRequest{HostID: "host-new", CellID: "cell-a", Enabled: true})
	if h.Generation != 1 || len(h.Traits) != 0 || len(h.Inventory.NUMA) != 0 || len(h.Inventory.GPUs) != 0 {
		t.Fatalf("unexpected host: %#v", h)
	}
}

func TestRegisterHostPropagatesStorageFailureSilently(t *testing.T) {
	store := newFakeStore()
	store.saveErr = errors.New("db down")
	service := NewService(store)
	h := service.RegisterHost(context.Background(), domain.RegisterHostRequest{HostID: "host-a", CellID: "cell-a"})
	if h.HostID != "host-a" {
		t.Fatalf("expected host returned despite save failure, got %#v", h)
	}
}

func TestHeartbeatPreservesOperatorState(t *testing.T) {
	store := seededStore(host("host-a", func(h *domain.Host) { h.Enabled = false; h.Drained = true; h.Group = "ops" }))
	service := NewService(store)

	updated, err := service.HeartbeatHost(context.Background(), domain.RegisterHostRequest{HostID: "host-a", CellID: "cell-a", Enabled: true})
	if err != nil {
		t.Fatalf("HeartbeatHost: %v", err)
	}
	if updated.Enabled || !updated.Drained || updated.Group != "ops" {
		t.Fatalf("expected operator state preserved, got %#v", updated)
	}
	if updated.NodeAgentURL != "http://host-a:8084" {
		t.Fatalf("expected urls preserved, got %#v", updated)
	}
}

func TestHeartbeatErrors(t *testing.T) {
	store := newFakeStore()
	store.getErr = errors.New("db down")
	service := NewService(store)
	if _, err := service.HeartbeatHost(context.Background(), domain.RegisterHostRequest{HostID: "host-a"}); err == nil {
		t.Fatal("expected heartbeat error")
	}

	store.getErr = nil
	if _, err := service.HeartbeatHost(context.Background(), domain.RegisterHostRequest{HostID: "host-new", CellID: "cell-a"}); err != nil {
		t.Fatalf("expected heartbeat to create host, got %v", err)
	}
}

func TestUpdateHostTopology(t *testing.T) {
	store := seededStore(host("host-a"))
	service := NewService(store)
	if err := service.UpdateHostTopology(context.Background(), "host-a", "az-1", "dc-1", "rack-1", "agg-1"); err != nil {
		t.Fatalf("UpdateHostTopology: %v", err)
	}
	h := store.hosts["host-a"]
	if h.AvailabilityZone != "az-1" || h.Topology.Datacenter != "dc-1" || h.Topology.Rack != "rack-1" || h.Topology.HostAggregate != "agg-1" || h.Generation != 2 {
		t.Fatalf("unexpected topology: %#v", h)
	}
	if err := service.UpdateHostTopology(context.Background(), "missing", "az", "", "", ""); !errors.Is(err, ErrHostNotFound) {
		t.Fatalf("expected host not found, got %v", err)
	}
	store.getErr = errors.New("db down")
	if err := service.UpdateHostTopology(context.Background(), "host-a", "", "", "", ""); err == nil {
		t.Fatal("expected get error")
	}
}

func TestListAndGetHosts(t *testing.T) {
	store := seededStore(host("host-b"), host("host-a"))
	service := NewService(store)
	hosts := service.ListHosts(context.Background())
	if len(hosts) != 2 || hosts[0].HostID != "host-a" || hosts[1].HostID != "host-b" {
		t.Fatalf("expected sorted hosts, got %#v", hosts)
	}
	if _, err := service.GetHost(context.Background(), "host-a"); err != nil {
		t.Fatalf("GetHost: %v", err)
	}
	if _, err := service.GetHost(context.Background(), "missing"); !errors.Is(err, ErrHostNotFound) {
		t.Fatalf("expected host not found, got %v", err)
	}
	store.getErr = errors.New("db down")
	if _, err := service.GetHost(context.Background(), "host-a"); err == nil {
		t.Fatal("expected get error")
	}
}

func TestSelectHostBinPackingPrefersTightestHost(t *testing.T) {
	store := seededStore(
		host("host-tight", func(h *domain.Host) {
			h.Inventory.VCPUsAllocated = 12
			h.Inventory.MemoryAllocatedMB = 24576
			h.Inventory.DiskAllocatedGB = 900
		}),
		host("host-roomy"),
	)
	service := NewService(store)

	selection, err := service.SelectHost(context.Background(), domain.SelectHostRequest{VCPUs: 2, MemoryMB: 1024, DiskGB: 10})
	if err != nil {
		t.Fatalf("SelectHost: %v", err)
	}
	if selection.HostID != "host-tight" {
		t.Fatalf("expected bin packing to choose tight host, got %q", selection.HostID)
	}
}

func TestSelectHostSpreadPrefersRoomiestHost(t *testing.T) {
	store := seededStore(
		host("host-tight", func(h *domain.Host) {
			h.Inventory.VCPUsAllocated = 12
			h.Inventory.MemoryAllocatedMB = 24576
			h.Inventory.DiskAllocatedGB = 900
		}),
		host("host-roomy"),
	)
	service := NewService(store)

	selection, err := service.SelectHost(context.Background(), domain.SelectHostRequest{VCPUs: 2, ScoringStrategy: domain.ScoringStrategySpread})
	if err != nil {
		t.Fatalf("SelectHost: %v", err)
	}
	if selection.HostID != "host-roomy" {
		t.Fatalf("expected spread to choose roomy host, got %q", selection.HostID)
	}
}

func TestSelectHostFiltersCandidates(t *testing.T) {
	store := seededStore(
		host("host-a"),
		host("host-disabled", func(h *domain.Host) { h.Enabled = false }),
		host("host-drained", func(h *domain.Host) { h.Drained = true }),
		host("host-no-node", func(h *domain.Host) { h.NodeAgentURL = "" }),
		host("host-no-volume", func(h *domain.Host) { h.VolumeHostAgentURL = " " }),
		host("host-cell-b", func(h *domain.Host) { h.CellID = "cell-b" }),
		host("host-no-trait", func(h *domain.Host) { h.Traits = []string{"general"} }),
		host("host-az-2", func(h *domain.Host) { h.AvailabilityZone = "az-2" }),
		host("host-agg", func(h *domain.Host) { h.Topology.HostAggregate = "agg-a" }),
		host("host-small", func(h *domain.Host) {
			h.Inventory.VCPUsTotal = 1
			h.Inventory.MemoryMBTotal = 512
			h.Inventory.DiskGBTotal = 5
		}),
	)
	service := NewService(store)

	cases := []domain.SelectHostRequest{
		{AffinityHostID: "host-a"},
		{CellID: "cell-a"},
		{RequireNodeAgent: true},
		{RequireVolumeHostAgent: true},
		{TraitsRequired: []string{"kvm"}},
		{AvailabilityZones: []string{"az-2"}},
		{HostAggregate: "agg-a"},
		{VCPUs: 4, MemoryMB: 1024, DiskGB: 10},
	}
	for _, req := range cases {
		if _, err := service.SelectHost(context.Background(), req); err != nil {
			t.Fatalf("SelectHost(%#v): %v", req, err)
		}
	}
}

func TestSelectHostReportsNoCandidates(t *testing.T) {
	service := NewService(seededStore(host("host-a", func(h *domain.Host) { h.Enabled = false })))
	if _, err := service.SelectHost(context.Background(), domain.SelectHostRequest{}); !errors.Is(err, ErrNoValidHost) {
		t.Fatalf("expected no valid host, got %v", err)
	}
}

func TestSelectHostPropagatesStoreErrors(t *testing.T) {
	store := seededStore(host("host-a"))
	store.listErr = errors.New("db down")
	service := NewService(store)
	if _, err := service.SelectHost(context.Background(), domain.SelectHostRequest{}); err == nil {
		t.Fatal("expected list error")
	}

	store.listErr = nil
	store.updateAlloc = func(domain.AllocationUpdate) (domain.Host, error) { return domain.Host{}, errors.New("update failed") }
	if _, err := service.SelectHost(context.Background(), domain.SelectHostRequest{}); err == nil {
		t.Fatal("expected update error")
	}
}

func TestSelectHostRetriesConcurrentUpdate(t *testing.T) {
	store := seededStore(host("host-a"), host("host-b"))
	attempts := 0
	store.updateAlloc = func(req domain.AllocationUpdate) (domain.Host, error) {
		attempts++
		if attempts == 1 {
			return domain.Host{}, ports.ErrConcurrentUpdate
		}
		return domain.Host{HostID: req.HostID, CellID: "cell-a"}, nil
	}
	service := NewService(store)
	selection, err := service.SelectHost(context.Background(), domain.SelectHostRequest{})
	if err != nil {
		t.Fatalf("SelectHost: %v", err)
	}
	if selection.HostID == "" || attempts != 2 {
		t.Fatalf("expected retry on concurrent update, got %#v attempts=%d", selection, attempts)
	}
}

func TestSelectHostAntiAffinityDeprioritizesProject(t *testing.T) {
	store := seededStore(
		host("host-a", func(h *domain.Host) {
			h.Inventory.VCPUsAllocated = 14
		}),
		host("host-b", func(h *domain.Host) {
			h.Inventory.VCPUsAllocated = 13
		}),
	)
	store.count = 10
	service := NewService(store)
	selection, err := service.SelectHost(context.Background(), domain.SelectHostRequest{AntiAffinityProjectID: "proj-1"})
	if err != nil {
		t.Fatalf("SelectHost: %v", err)
	}
	if selection.HostID != "host-a" {
		t.Fatalf("expected anti-affinity penalty to change ranking, got %q", selection.HostID)
	}

	store.countErr = errors.New("count failed")
	if _, err := service.SelectHost(context.Background(), domain.SelectHostRequest{AntiAffinityProjectID: "proj-1"}); err == nil {
		t.Fatal("expected count error")
	}
}

func TestSelectHostCustomScoreWeights(t *testing.T) {
	store := seededStore(
		host("host-tight", func(h *domain.Host) { h.Inventory.VCPUsAllocated = 15 }),
		host("host-roomy"),
	)
	service := NewService(store)
	selection, err := service.SelectHost(context.Background(), domain.SelectHostRequest{
		ScoringStrategy: "unknown",
		ScoreWeights:    domain.ScoreWeights{VCPUs: 1, Memory: 1, Disk: 1},
	})
	if err != nil {
		t.Fatalf("SelectHost: %v", err)
	}
	if selection.HostID != "host-tight" {
		t.Fatalf("expected unknown strategy to fall back to bin packing, got %q", selection.HostID)
	}
}

func TestReleaseHostClampsAllocations(t *testing.T) {
	store := seededStore(host("host-a", func(h *domain.Host) {
		h.Inventory.VCPUsAllocated = 2
		h.Inventory.MemoryAllocatedMB = 1024
		h.Inventory.DiskAllocatedGB = 5
	}))
	service := NewService(store)

	if err := service.ReleaseHost(context.Background(), domain.ReleaseHostRequest{HostID: "host-a", VCPUs: 4, MemoryMB: 2048, DiskGB: 10}); err != nil {
		t.Fatalf("ReleaseHost: %v", err)
	}
	h := store.hosts["host-a"]
	if h.Inventory.VCPUsAllocated != 0 || h.Inventory.MemoryAllocatedMB != 0 || h.Inventory.DiskAllocatedGB != 0 || h.Generation != 2 {
		t.Fatalf("expected clamped allocations, got %#v", h)
	}

	if err := service.ReleaseHost(context.Background(), domain.ReleaseHostRequest{HostID: "missing"}); !errors.Is(err, ErrHostNotFound) {
		t.Fatalf("expected host not found, got %v", err)
	}
	store.getErr = errors.New("db down")
	if err := service.ReleaseHost(context.Background(), domain.ReleaseHostRequest{HostID: "host-a"}); err == nil {
		t.Fatal("expected get error")
	}
}

func TestUpdateHostState(t *testing.T) {
	store := seededStore(host("host-a"))
	service := NewService(store)
	enabled := false
	drained := true

	updated, err := service.UpdateHostState(context.Background(), domain.UpdateHostStateRequest{HostID: "host-a", Enabled: &enabled, Drained: &drained})
	if err != nil {
		t.Fatalf("UpdateHostState: %v", err)
	}
	if updated.Enabled || !updated.Drained || updated.Generation != 2 {
		t.Fatalf("unexpected host state: %#v", updated)
	}

	if _, err := service.UpdateHostState(context.Background(), domain.UpdateHostStateRequest{HostID: "missing"}); !errors.Is(err, ErrHostNotFound) {
		t.Fatalf("expected host not found, got %v", err)
	}
	store.getErr = errors.New("db down")
	if _, err := service.UpdateHostState(context.Background(), domain.UpdateHostStateRequest{HostID: "host-a"}); err == nil {
		t.Fatal("expected get error")
	}

	store.getErr = nil
	store.saveErr = errors.New("db down")
	if _, err := service.UpdateHostState(context.Background(), domain.UpdateHostStateRequest{HostID: "host-a"}); err == nil {
		t.Fatal("expected save error")
	}
}

func TestReservationsLifecycle(t *testing.T) {
	store := newFakeStore()
	service := NewService(store)

	reservation, err := service.CreateReservation(context.Background(), domain.CreateReservationRequest{HostID: "host-a", ProjectID: "proj-1", VCPUs: 2})
	if err != nil {
		t.Fatalf("CreateReservation: %v", err)
	}
	if reservation.ID == "" || reservation.ExpiresAt == 0 || reservation.FencingToken == 0 {
		t.Fatalf("unexpected reservation: %#v", reservation)
	}

	if _, err := service.GetReservation(context.Background(), reservation.ID); err != nil {
		t.Fatalf("GetReservation: %v", err)
	}
	if _, err := service.GetReservation(context.Background(), "missing"); !errors.Is(err, ErrReservationNotFound) {
		t.Fatalf("expected reservation not found, got %v", err)
	}

	items, err := service.ListReservations(context.Background(), "proj-1")
	if err != nil || len(items) != 1 {
		t.Fatalf("ListReservations: %v %#v", err, items)
	}
	if err := service.DeleteReservation(context.Background(), reservation.ID); err != nil {
		t.Fatalf("DeleteReservation: %v", err)
	}
	if len(store.reservations) != 0 {
		t.Fatalf("expected reservation deleted, got %#v", store.reservations)
	}
}

func TestReservationErrors(t *testing.T) {
	store := newFakeStore()
	service := NewService(store)
	store.createResErr = errors.New("db down")
	if _, err := service.CreateReservation(context.Background(), domain.CreateReservationRequest{}); err == nil {
		t.Fatal("expected create error")
	}

	store.getResErr = errors.New("db down")
	if _, err := service.GetReservation(context.Background(), "r"); err == nil {
		t.Fatal("expected get error")
	}

	store.deleteResErr = errors.New("db down")
	if err := service.DeleteReservation(context.Background(), "r"); err == nil {
		t.Fatal("expected delete error")
	}

	store.listResErr = errors.New("db down")
	if _, err := service.ListReservations(context.Background(), "p"); err == nil {
		t.Fatal("expected list error")
	}
}

func TestCleanupExpiredReservations(t *testing.T) {
	store := newFakeStore()
	store.cleanupCount = 3
	service := NewService(store)
	count, err := service.CleanupExpiredReservations(context.Background())
	if err != nil || count != 3 {
		t.Fatalf("CleanupExpiredReservations: %v %d", err, count)
	}
	store.cleanupErr = errors.New("db down")
	if _, err := service.CleanupExpiredReservations(context.Background()); err == nil {
		t.Fatal("expected cleanup error")
	}
}

func TestResourceProviderLifecycle(t *testing.T) {
	store := newFakeStore()
	service := NewService(store)

	root, err := service.CreateResourceProvider(context.Background(), domain.CreateResourceProviderRequest{Name: " root ", Traits: []string{" SSD ", "ssd"}, Inventories: map[string]domain.ProviderInventory{"disk": {Total: 100}}})
	if err != nil {
		t.Fatalf("CreateResourceProvider: %v", err)
	}
	if root.UUID == "" || root.Name != "root" || root.RootProviderID != root.UUID || root.Generation != 1 || len(root.Traits) != 1 {
		t.Fatalf("unexpected provider: %#v", root)
	}

	child, err := service.CreateResourceProvider(context.Background(), domain.CreateResourceProviderRequest{UUID: "child", Name: "child", ParentProviderID: root.UUID})
	if err != nil {
		t.Fatalf("CreateResourceProvider child: %v", err)
	}
	if child.RootProviderID != root.UUID {
		t.Fatalf("expected child root, got %#v", child)
	}

	if _, err := service.GetResourceProvider(context.Background(), "child"); err != nil {
		t.Fatalf("GetResourceProvider: %v", err)
	}
	if _, err := service.GetResourceProvider(context.Background(), "missing"); !errors.Is(err, ErrResourceProviderNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}

	items, err := service.ListResourceProviders(context.Background(), root.UUID)
	if err != nil || len(items) != 2 {
		t.Fatalf("ListResourceProviders: %v %#v", err, items)
	}

	updated, err := service.UpdateResourceProvider(context.Background(), domain.UpdateResourceProviderRequest{UUID: "child", Name: "renamed", Traits: []string{"GPU"}, Inventories: map[string]domain.ProviderInventory{"gpu": {Total: 2}}})
	if err != nil {
		t.Fatalf("UpdateResourceProvider: %v", err)
	}
	if updated.Name != "renamed" || updated.Generation != 2 || len(updated.Traits) != 1 || updated.Inventories["gpu"].Total != 2 {
		t.Fatalf("unexpected provider update: %#v", updated)
	}

	if err := service.DeleteResourceProvider(context.Background(), "child"); err != nil {
		t.Fatalf("DeleteResourceProvider child: %v", err)
	}
	if err := service.DeleteResourceProvider(context.Background(), root.UUID); err != nil {
		t.Fatalf("DeleteResourceProvider root: %v", err)
	}
}

func TestResourceProviderErrors(t *testing.T) {
	store := newFakeStore()
	service := NewService(store)

	if _, err := service.CreateResourceProvider(context.Background(), domain.CreateResourceProviderRequest{Name: " "}); !errors.Is(err, ErrResourceProviderConflict) {
		t.Fatalf("expected name conflict, got %v", err)
	}
	if _, err := service.CreateResourceProvider(context.Background(), domain.CreateResourceProviderRequest{Name: "child", ParentProviderID: "missing"}); !errors.Is(err, ErrResourceProviderNotFound) {
		t.Fatalf("expected parent not found, got %v", err)
	}

	store.providerGet = func(string) (domain.ResourceProvider, error) {
		return domain.ResourceProvider{}, errors.New("db down")
	}
	if _, err := service.CreateResourceProvider(context.Background(), domain.CreateResourceProviderRequest{Name: "child", ParentProviderID: "parent"}); err == nil {
		t.Fatal("expected parent lookup error")
	}
	store.providerGet = nil

	store.providerSave = errors.New("db down")
	if _, err := service.CreateResourceProvider(context.Background(), domain.CreateResourceProviderRequest{Name: "root"}); err == nil {
		t.Fatal("expected save error")
	}
	store.providerSave = nil

	store.providers["root"] = domain.ResourceProvider{UUID: "root", RootProviderID: "root"}
	store.providerSave = errors.New("db down")
	if _, err := service.UpdateResourceProvider(context.Background(), domain.UpdateResourceProviderRequest{UUID: "root"}); err == nil {
		t.Fatal("expected update save error")
	}
	store.providerSave = nil

	store.providers["child"] = domain.ResourceProvider{UUID: "child", ParentProviderID: "root", RootProviderID: "root"}
	if err := service.DeleteResourceProvider(context.Background(), "root"); !errors.Is(err, ErrResourceProviderConflict) {
		t.Fatalf("expected hierarchy conflict, got %v", err)
	}

	store.providerList = func(string) ([]domain.ResourceProvider, error) { return nil, errors.New("db down") }
	if err := service.DeleteResourceProvider(context.Background(), "child"); err == nil {
		t.Fatal("expected list error")
	}
	store.providerList = nil

	store.providerDel = errors.New("db down")
	if err := service.DeleteResourceProvider(context.Background(), "child"); err == nil {
		t.Fatal("expected delete error")
	}
}

func TestResourceProviderUnsupportedStore(t *testing.T) {
	service := NewService(hostOnlyStore{newFakeStore()})
	if _, err := service.CreateResourceProvider(context.Background(), domain.CreateResourceProviderRequest{Name: "x"}); err == nil {
		t.Fatal("expected create error")
	}
	if _, err := service.GetResourceProvider(context.Background(), "x"); err == nil {
		t.Fatal("expected get error")
	}
	if _, err := service.ListResourceProviders(context.Background(), ""); err == nil {
		t.Fatal("expected list error")
	}
	if _, err := service.UpdateResourceProvider(context.Background(), domain.UpdateResourceProviderRequest{UUID: "x"}); err == nil {
		t.Fatal("expected update error")
	}
	if err := service.DeleteResourceProvider(context.Background(), "x"); err == nil {
		t.Fatal("expected delete error")
	}
}

func TestHelperFunctions(t *testing.T) {
	if cloneInventories(nil) != nil {
		t.Fatal("expected nil inventories")
	}
	original := map[string]domain.ProviderInventory{"a": {Total: 1}}
	cloned := cloneInventories(original)
	cloned["a"] = domain.ProviderInventory{Total: 2}
	if original["a"].Total != 1 {
		t.Fatal("expected cloned map")
	}

	if got := normalizeStrings([]string{" B ", "a", "", "b", "A"}); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("unexpected normalized strings: %#v", got)
	}
	if got := normalizeTraits(nil); len(got) != 0 {
		t.Fatalf("expected empty traits, got %#v", got)
	}

	nodes := normalizeNUMA([]domain.NUMANode{{ID: 2, VCPUs: []int{3, 1}}, {ID: 1}})
	if nodes[0].ID != 1 || nodes[1].VCPUs[0] != 1 || nodes[1].VCPUs[1] != 3 {
		t.Fatalf("unexpected numa normalization: %#v", nodes)
	}
	if got := normalizeNUMA(nil); len(got) != 0 {
		t.Fatalf("expected empty numa, got %#v", got)
	}

	gpus := normalizeGPUs([]domain.GPUDevice{{ID: " b ", Traits: []string{" X "}}, {ID: "a"}})
	if gpus[0].ID != "a" || gpus[1].ID != "b" || gpus[1].Traits[0] != "x" {
		t.Fatalf("unexpected gpu normalization: %#v", gpus)
	}
	if got := normalizeGPUs(nil); len(got) != 0 {
		t.Fatalf("expected empty gpus, got %#v", got)
	}

	merged := mergeNUMAAllocations([]domain.NUMANode{{ID: 1}}, []domain.NUMANode{{ID: 1, MemoryAllocatedMB: 512}})
	if merged[0].MemoryAllocatedMB != 512 {
		t.Fatalf("expected numa allocation merge, got %#v", merged)
	}
	if got := mergeNUMAAllocations(nil, nil); len(got) != 0 {
		t.Fatalf("expected empty merge, got %#v", got)
	}

	mergedGPUs := mergeGPUAllocations([]domain.GPUDevice{{ID: "gpu0"}}, []domain.GPUDevice{{ID: "gpu0", AllocatedTo: "srv-1"}})
	if mergedGPUs[0].AllocatedTo != "srv-1" {
		t.Fatalf("expected gpu allocation merge, got %#v", mergedGPUs)
	}
	if got := mergeGPUAllocations(nil, nil); len(got) != 0 {
		t.Fatalf("expected empty gpu merge, got %#v", got)
	}

	if got := coalesceString(" value ", "fallback"); got != "value" {
		t.Fatalf("unexpected coalesce: %q", got)
	}
	if got := coalesceString(" ", " fallback "); got != "fallback" {
		t.Fatalf("unexpected coalesce fallback: %q", got)
	}
	if !hasTraits([]string{"a", "b"}, []string{"a"}) {
		t.Fatal("expected traits present")
	}
	if hasTraits([]string{"a"}, []string{"b"}) {
		t.Fatal("expected missing trait")
	}
	h := host("host-a")
	if availableVCPUs(h) != 16 || availableMemoryMB(h) != 32768 || availableDiskGB(h) != 1000 {
		t.Fatal("unexpected available resources")
	}
}
