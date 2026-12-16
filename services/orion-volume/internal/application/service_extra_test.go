package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/horizon/orion/libs/go/kit/events"
	volumekit "github.com/horizon/orion/libs/go/kit/volume"
	"github.com/horizon/orion/services/orion-volume/internal/ports"
)

type fakeStore struct {
	volumes       map[string]volumekit.Volume
	snapshots     map[string]volumekit.VolumeSnapshot
	finalizers    map[string][]string
	saveErr       error
	getErr        error
	listErr       error
	deleteErr     error
	snapshotSave  error
	snapshotGet   error
	snapshotList  error
	snapshotDel   error
	quotaAllocErr error
	quotaFreeErr  error
	finalizerErr  error
	removeErr     func(string) error
	listFinalErr  error
	allocs        int
	frees         int
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		volumes:    map[string]volumekit.Volume{},
		snapshots:  map[string]volumekit.VolumeSnapshot{},
		finalizers: map[string][]string{},
	}
}

func (s *fakeStore) SaveVolume(_ context.Context, v volumekit.Volume) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	s.volumes[v.ID] = v
	return nil
}

func (s *fakeStore) GetVolume(_ context.Context, id string) (volumekit.Volume, error) {
	if s.getErr != nil {
		return volumekit.Volume{}, s.getErr
	}
	v, ok := s.volumes[id]
	if !ok {
		return volumekit.Volume{}, ports.ErrVolumeRecordNotFound
	}
	return v, nil
}

func (s *fakeStore) ListVolumes(context.Context) ([]volumekit.Volume, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	items := make([]volumekit.Volume, 0, len(s.volumes))
	for _, v := range s.volumes {
		items = append(items, v)
	}
	return items, nil
}

func (s *fakeStore) DeleteVolume(_ context.Context, id string) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	delete(s.volumes, id)
	return nil
}

func (s *fakeStore) AllocateProjectQuota(context.Context, string, int, int) error {
	if s.quotaAllocErr != nil {
		return s.quotaAllocErr
	}
	s.allocs++
	return nil
}

func (s *fakeStore) ReleaseProjectQuota(context.Context, string, int, int) error {
	s.frees++
	return s.quotaFreeErr
}

func (s *fakeStore) EnsureFinalizers(_ context.Context, resourceType, resourceID string, items []string) error {
	if s.finalizerErr != nil {
		return s.finalizerErr
	}
	key := resourceType + "/" + resourceID
	s.finalizers[key] = append(s.finalizers[key], items...)
	return nil
}

func (s *fakeStore) RemoveFinalizer(_ context.Context, resourceType, resourceID, finalizer string) error {
	if s.removeErr != nil {
		if err := s.removeErr(finalizer); err != nil {
			return err
		}
	}
	key := resourceType + "/" + resourceID
	var kept []string
	for _, item := range s.finalizers[key] {
		if item != finalizer {
			kept = append(kept, item)
		}
	}
	s.finalizers[key] = kept
	return nil
}

func (s *fakeStore) ListFinalizers(_ context.Context, resourceType, resourceID string) ([]string, error) {
	if s.listFinalErr != nil {
		return nil, s.listFinalErr
	}
	return s.finalizers[resourceType+"/"+resourceID], nil
}

func (s *fakeStore) SaveSnapshot(_ context.Context, item volumekit.VolumeSnapshot) error {
	if s.snapshotSave != nil {
		return s.snapshotSave
	}
	s.snapshots[item.ID] = item
	return nil
}

func (s *fakeStore) GetSnapshot(_ context.Context, id string) (volumekit.VolumeSnapshot, error) {
	if s.snapshotGet != nil {
		return volumekit.VolumeSnapshot{}, s.snapshotGet
	}
	item, ok := s.snapshots[id]
	if !ok {
		return volumekit.VolumeSnapshot{}, ports.ErrSnapshotRecordNotFound
	}
	return item, nil
}

func (s *fakeStore) ListSnapshots(_ context.Context, projectID, volumeID string) ([]volumekit.VolumeSnapshot, error) {
	if s.snapshotList != nil {
		return nil, s.snapshotList
	}
	items := make([]volumekit.VolumeSnapshot, 0)
	for _, item := range s.snapshots {
		if (projectID == "" || item.ProjectID == projectID) && (volumeID == "" || item.VolumeID == volumeID) {
			items = append(items, item)
		}
	}
	return items, nil
}

func (s *fakeStore) DeleteSnapshot(_ context.Context, id string) error {
	if s.snapshotDel != nil {
		return s.snapshotDel
	}
	delete(s.snapshots, id)
	return nil
}

type volumeOnlyStore struct {
	volumes map[string]volumekit.Volume
}

func (s *volumeOnlyStore) SaveVolume(_ context.Context, v volumekit.Volume) error {
	s.volumes[v.ID] = v
	return nil
}
func (s *volumeOnlyStore) GetVolume(_ context.Context, id string) (volumekit.Volume, error) {
	v, ok := s.volumes[id]
	if !ok {
		return volumekit.Volume{}, ports.ErrVolumeRecordNotFound
	}
	return v, nil
}
func (s *volumeOnlyStore) ListVolumes(context.Context) ([]volumekit.Volume, error) {
	items := make([]volumekit.Volume, 0, len(s.volumes))
	for _, v := range s.volumes {
		items = append(items, v)
	}
	return items, nil
}
func (s *volumeOnlyStore) DeleteVolume(context.Context, string) error { return nil }

type fakeAgent struct {
	device      string
	createErr   error
	deleteErr   error
	observeErr  error
	observe     ports.VolumeObservation
	observeByID map[string]ports.VolumeObservation
	snapCreate  error
	snapDelete  error
	snapRestore error
	deleted     []string
	restored    []string
}

func (a *fakeAgent) CreateVolume(context.Context, string, ports.CreateVolumeRequest) (ports.CreateVolumeResult, error) {
	if a.createErr != nil {
		return ports.CreateVolumeResult{}, a.createErr
	}
	return ports.CreateVolumeResult{DevicePath: a.device}, nil
}
func (a *fakeAgent) DeleteVolume(_ context.Context, _ string, volumeID string) error {
	a.deleted = append(a.deleted, volumeID)
	return a.deleteErr
}
func (a *fakeAgent) ObserveVolume(_ context.Context, _ string, volumeID string) (ports.VolumeObservation, error) {
	if a.observeErr != nil {
		return ports.VolumeObservation{}, a.observeErr
	}
	if observation, ok := a.observeByID[volumeID]; ok {
		return observation, nil
	}
	return a.observe, nil
}
func (a *fakeAgent) CreateSnapshot(context.Context, string, string, string) error {
	return a.snapCreate
}
func (a *fakeAgent) DeleteSnapshot(context.Context, string, string, string) error {
	return a.snapDelete
}
func (a *fakeAgent) RestoreSnapshot(_ context.Context, _ string, _ string, snapshotID string) error {
	if a.snapRestore != nil {
		return a.snapRestore
	}
	a.restored = append(a.restored, snapshotID)
	return nil
}

type fakeHosts struct {
	selection  ports.HostSelection
	selectErr  error
	releaseErr error
	releases   []ports.ReleaseHostRequest
	listErr    error
	list       []ports.HostRecord
	getErr     error
	host       ports.HostRecord
}

func (h *fakeHosts) GetHost(context.Context, string) (ports.HostRecord, error) {
	return h.host, h.getErr
}
func (h *fakeHosts) ListHosts(context.Context) ([]ports.HostRecord, error) {
	return h.list, h.listErr
}
func (h *fakeHosts) SelectHost(context.Context, ports.SelectHostRequest) (ports.HostSelection, error) {
	return h.selection, h.selectErr
}
func (h *fakeHosts) ReleaseHost(_ context.Context, req ports.ReleaseHostRequest) error {
	h.releases = append(h.releases, req)
	return h.releaseErr
}

type recordingPublisher struct {
	events []events.ResourceEvent
}

func (p *recordingPublisher) PublishTask(context.Context, events.TaskEvent) error { return nil }
func (p *recordingPublisher) PublishResource(_ context.Context, event events.ResourceEvent) error {
	p.events = append(p.events, event)
	return nil
}

func volumeWith(overrides ...func(*volumekit.Volume)) volumekit.Volume {
	now := time.Now().UTC()
	v := volumekit.Volume{
		ID:          "vol-1",
		ProjectID:   "proj-1",
		Name:        "data",
		SizeGB:      10,
		CellID:      "cell-a",
		HostID:      "host-a",
		Status:      "available",
		BackendType: "lvm",
		DevicePath:  "/dev/orion/vol-1",
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	for _, override := range overrides {
		override(&v)
	}
	return v
}

func TestCreateVolumeCommitsQuotaAndPublishes(t *testing.T) {
	store := newFakeStore()
	hosts := &fakeHosts{selection: ports.HostSelection{CellID: "cell-selected", HostID: "host-a"}}
	publisher := &recordingPublisher{}
	service := NewService(store, &fakeAgent{device: "/dev/orion/new"}, hosts, publisher, "cell-a")

	item, err := service.CreateVolume(context.Background(), volumekit.CreateVolumeRequest{ProjectID: "proj-1", Name: "data", SizeGB: 10})
	if err != nil {
		t.Fatalf("CreateVolume: %v", err)
	}
	if item.Status != "available" || item.DevicePath != "/dev/orion/new" || item.CellID != "cell-selected" {
		t.Fatalf("unexpected volume: %#v", item)
	}
	if store.allocs != 1 || store.frees != 0 {
		t.Fatalf("expected committed quota, allocs=%d frees=%d", store.allocs, store.frees)
	}
	if len(publisher.events) != 1 || publisher.events[0].EventType != "volume.created" {
		t.Fatalf("expected created event, got %#v", publisher.events)
	}
	if _, ok := store.volumes[item.ID]; !ok {
		t.Fatal("expected volume persisted")
	}
}

func TestCreateVolumeRejectsInvalidSize(t *testing.T) {
	service := NewService(newFakeStore(), &fakeAgent{}, &fakeHosts{}, nil, "cell-a")
	if _, err := service.CreateVolume(context.Background(), volumekit.CreateVolumeRequest{ProjectID: "proj-1", SizeGB: 0}); !errors.Is(err, ErrInvalidSize) {
		t.Fatalf("expected ErrInvalidSize, got %v", err)
	}
}

func TestCreateVolumePropagatesQuotaExceeded(t *testing.T) {
	store := newFakeStore()
	store.quotaAllocErr = ports.ErrQuotaExceeded
	service := NewService(store, &fakeAgent{}, &fakeHosts{}, nil, "cell-a")
	if _, err := service.CreateVolume(context.Background(), volumekit.CreateVolumeRequest{ProjectID: "proj-1", SizeGB: 1}); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("expected quota exceeded, got %v", err)
	}
}

func TestCreateVolumeReportsHostSelectionFailure(t *testing.T) {
	hosts := &fakeHosts{selectErr: ports.ErrNoValidHost}
	store := newFakeStore()
	service := NewService(store, &fakeAgent{}, hosts, nil, "cell-a")
	if _, err := service.CreateVolume(context.Background(), volumekit.CreateVolumeRequest{ProjectID: "proj-1", SizeGB: 1}); !errors.Is(err, ports.ErrNoValidHost) {
		t.Fatalf("expected ErrNoValidHost, got %v", err)
	}
	if store.frees != 1 {
		t.Fatalf("expected quota released, got %d", store.frees)
	}

	hosts.selectErr = errors.New("placement down")
	if _, err := service.CreateVolume(context.Background(), volumekit.CreateVolumeRequest{ProjectID: "proj-1", SizeGB: 1}); err == nil {
		t.Fatal("expected placement error")
	}
}

func TestCreateVolumeBackendUnavailableReleasesAllocation(t *testing.T) {
	store := newFakeStore()
	hosts := &fakeHosts{selection: ports.HostSelection{HostID: "host-a"}}
	agent := &fakeAgent{createErr: ports.ErrBackendUnavailable}
	service := NewService(store, agent, hosts, nil, "cell-a")

	if _, err := service.CreateVolume(context.Background(), volumekit.CreateVolumeRequest{ProjectID: "proj-1", SizeGB: 10}); !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("expected ErrBackendUnavailable, got %v", err)
	}
	if len(hosts.releases) != 1 || hosts.releases[0].HostID != "host-a" || hosts.releases[0].DiskGB != 10 {
		t.Fatalf("expected host release, got %#v", hosts.releases)
	}
	if store.frees != 1 {
		t.Fatalf("expected quota release, got %d", store.frees)
	}
}

func TestCreateVolumeRollsBackOnStoreFailure(t *testing.T) {
	store := newFakeStore()
	store.saveErr = errors.New("db down")
	hosts := &fakeHosts{selection: ports.HostSelection{HostID: "host-a"}}
	agent := &fakeAgent{device: "/dev/x"}
	service := NewService(store, agent, hosts, nil, "cell-a")

	if _, err := service.CreateVolume(context.Background(), volumekit.CreateVolumeRequest{ProjectID: "proj-1", SizeGB: 5}); err == nil {
		t.Fatal("expected save error")
	}
	if len(agent.deleted) != 1 || len(hosts.releases) != 1 || store.frees != 1 {
		t.Fatalf("expected cleanup, deleted=%v releases=%v frees=%d", agent.deleted, hosts.releases, store.frees)
	}
}

func TestReconcileUpdatesObservedState(t *testing.T) {
	store := newFakeStore()
	store.volumes["gone"] = volumeWith(func(v *volumekit.Volume) { v.ID = "gone" })
	store.volumes["started"] = volumeWith(func(v *volumekit.Volume) { v.ID = "started"; v.Status = "creating" })
	store.volumes["attached"] = volumeWith(func(v *volumekit.Volume) { v.ID = "attached"; v.AttachedServerID = "srv-1"; v.Status = "available" })
	store.volumes["stable"] = volumeWith(func(v *volumekit.Volume) { v.ID = "stable"; v.Status = "available" })
	store.volumes["detached"] = volumeWith(func(v *volumekit.Volume) { v.ID = "detached"; v.Status = "available" })
	store.volumes["unassigned"] = volumeWith(func(v *volumekit.Volume) { v.ID = "unassigned"; v.HostID = "" })

	agent := &fakeAgent{
		observe: ports.VolumeObservation{Exists: true, DevicePath: "/dev/new"},
		observeByID: map[string]ports.VolumeObservation{
			"gone": {Exists: false},
		},
	}
	hosts := &fakeHosts{}
	service := NewService(store, agent, hosts, nil, "cell-a")

	reconciled, err := service.Reconcile(context.Background())
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if reconciled < 3 {
		t.Fatalf("expected multiple reconciled volumes, got %d", reconciled)
	}
	if got := store.volumes["gone"].Status; got != "error" {
		t.Fatalf("expected gone volume error status, got %q", got)
	}
	if got := store.volumes["attached"].Status; got != "in-use" {
		t.Fatalf("expected attached volume in-use, got %q", got)
	}
	if got := store.volumes["detached"].DevicePath; got != "/dev/new" {
		t.Fatalf("expected device path updated, got %q", got)
	}
}

func TestReconcilePropagatesBackendOutage(t *testing.T) {
	store := newFakeStore()
	store.volumes["v"] = volumeWith()
	agent := &fakeAgent{observeErr: ports.ErrBackendUnavailable}
	service := NewService(store, agent, &fakeHosts{}, nil, "cell-a")

	if _, err := service.Reconcile(context.Background()); !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("expected backend unavailable, got %v", err)
	}

	store.listErr = errors.New("db down")
	if _, err := service.Reconcile(context.Background()); err == nil {
		t.Fatal("expected list error")
	}
}

func TestReconcileReturnsSaveError(t *testing.T) {
	store := newFakeStore()
	store.volumes["v"] = volumeWith(func(v *volumekit.Volume) { v.Status = "available" })
	agent := &fakeAgent{observe: ports.VolumeObservation{Exists: true, DevicePath: "/dev/changed"}}
	service := NewService(store, agent, &fakeHosts{}, nil, "cell-a")

	store.saveErr = errors.New("db down")
	if _, err := service.Reconcile(context.Background()); err == nil {
		t.Fatal("expected save error")
	}
}

func TestGetVolumeAndList(t *testing.T) {
	store := newFakeStore()
	store.volumes["vol-1"] = volumeWith()
	service := NewService(store, &fakeAgent{}, &fakeHosts{}, nil, "cell-a")

	item, err := service.GetVolume(context.Background(), "vol-1")
	if err != nil || item.ID != "vol-1" {
		t.Fatalf("GetVolume: %v %#v", err, item)
	}
	if _, err := service.GetVolume(context.Background(), "missing"); !errors.Is(err, ErrVolumeNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
	store.getErr = errors.New("db down")
	if _, err := service.GetVolume(context.Background(), "vol-1"); err == nil {
		t.Fatal("expected get error")
	}
	if got := service.ListVolumes(context.Background()); len(got) != 1 {
		t.Fatalf("expected one volume, got %#v", got)
	}
	store.listErr = errors.New("db down")
	if got := service.ListVolumes(context.Background()); got != nil {
		t.Fatalf("expected nil on list error, got %#v", got)
	}
}

func TestDeleteVolumeReleasesResources(t *testing.T) {
	store := newFakeStore()
	store.volumes["vol-1"] = volumeWith()
	hosts := &fakeHosts{}
	agent := &fakeAgent{}
	service := NewService(store, agent, hosts, nil, "cell-a")

	if err := service.DeleteVolume(context.Background(), "vol-1"); err != nil {
		t.Fatalf("DeleteVolume: %v", err)
	}
	if _, ok := store.volumes["vol-1"]; ok {
		t.Fatal("expected volume deleted")
	}
	if len(agent.deleted) != 1 || len(hosts.releases) != 1 || store.frees != 1 {
		t.Fatalf("unexpected cleanup: deleted=%v releases=%v frees=%d", agent.deleted, hosts.releases, store.frees)
	}
	if len(store.finalizers["volume/vol-1"]) != 0 {
		t.Fatalf("expected finalizers cleared, got %v", store.finalizers["volume/vol-1"])
	}
}

func TestDeleteVolumeGuards(t *testing.T) {
	store := newFakeStore()
	service := NewService(store, &fakeAgent{}, &fakeHosts{}, nil, "cell-a")
	if err := service.DeleteVolume(context.Background(), "missing"); !errors.Is(err, ErrVolumeNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}

	store.volumes["vol-1"] = volumeWith(func(v *volumekit.Volume) { v.AttachedServerID = "srv-1" })
	if err := service.DeleteVolume(context.Background(), "vol-1"); !errors.Is(err, ErrVolumeInUse) {
		t.Fatalf("expected in use, got %v", err)
	}

	store.getErr = errors.New("db down")
	if err := service.DeleteVolume(context.Background(), "vol-1"); err == nil {
		t.Fatal("expected get error")
	}
}

func TestDeleteVolumeFailurePaths(t *testing.T) {
	cases := []struct {
		name   string
		config func(*fakeStore, *fakeAgent, *fakeHosts)
	}{
		{"finalizer ensure", func(s *fakeStore, _ *fakeAgent, _ *fakeHosts) { s.finalizerErr = errors.New("finalizer") }},
		{"backend unavailable", func(_ *fakeStore, a *fakeAgent, _ *fakeHosts) { a.deleteErr = ports.ErrBackendUnavailable }},
		{"backend error", func(_ *fakeStore, a *fakeAgent, _ *fakeHosts) { a.deleteErr = errors.New("backend") }},
		{"remove backend", func(s *fakeStore, _ *fakeAgent, _ *fakeHosts) {
			s.removeErr = func(name string) error {
				if name == "backend.delete" {
					return errors.New("remove")
				}
				return nil
			}
		}},
		{"release host", func(_ *fakeStore, _ *fakeAgent, h *fakeHosts) { h.releaseErr = errors.New("release") }},
		{"quota release", func(s *fakeStore, _ *fakeAgent, _ *fakeHosts) { s.quotaFreeErr = errors.New("quota") }},
		{"remaining finalizer", func(s *fakeStore, _ *fakeAgent, _ *fakeHosts) {
			s.removeErr = func(string) error { return nil }
			s.finalizers["volume/vol-1"] = []string{"stuck"}
		}},
		{"delete record", func(s *fakeStore, _ *fakeAgent, _ *fakeHosts) { s.deleteErr = errors.New("delete") }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newFakeStore()
			store.volumes["vol-1"] = volumeWith()
			agent := &fakeAgent{}
			hosts := &fakeHosts{}
			tc.config(store, agent, hosts)
			service := NewService(store, agent, hosts, nil, "cell-a")
			if err := service.DeleteVolume(context.Background(), "vol-1"); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestAttachVolumeAssignsHostAndPublishes(t *testing.T) {
	store := newFakeStore()
	store.volumes["vol-1"] = volumeWith(func(v *volumekit.Volume) { v.HostID = ""; v.Status = "available" })
	publisher := &recordingPublisher{}
	service := NewService(store, &fakeAgent{}, &fakeHosts{}, publisher, "cell-a")

	item, err := service.AttachVolume(context.Background(), "vol-1", "srv-1", "host-b")
	if err != nil {
		t.Fatalf("AttachVolume: %v", err)
	}
	if item.HostID != "host-b" || item.AttachedServerID != "srv-1" || item.Status != "in-use" {
		t.Fatalf("unexpected volume: %#v", item)
	}
	if len(publisher.events) != 1 || publisher.events[0].EventType != "volume.attached" {
		t.Fatalf("expected attached event, got %#v", publisher.events)
	}
}

func TestAttachVolumeErrors(t *testing.T) {
	store := newFakeStore()
	store.volumes["vol-1"] = volumeWith(func(v *volumekit.Volume) { v.AttachedServerID = "srv-other" })
	service := NewService(store, &fakeAgent{}, &fakeHosts{}, nil, "cell-a")
	if _, err := service.AttachVolume(context.Background(), "vol-1", "srv-1", "host-a"); !errors.Is(err, ErrVolumeInUse) {
		t.Fatalf("expected in use, got %v", err)
	}

	store.volumes["vol-1"] = volumeWith()
	store.saveErr = errors.New("db down")
	if _, err := service.AttachVolume(context.Background(), "vol-1", "srv-1", ""); err == nil {
		t.Fatal("expected save error")
	}

	if _, err := service.AttachVolume(context.Background(), "missing", "srv-1", ""); !errors.Is(err, ErrVolumeNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}

func TestDetachVolumeLifecycle(t *testing.T) {
	store := newFakeStore()
	store.volumes["vol-1"] = volumeWith(func(v *volumekit.Volume) { v.AttachedServerID = "srv-1"; v.Status = "in-use" })
	publisher := &recordingPublisher{}
	service := NewService(store, &fakeAgent{}, &fakeHosts{}, publisher, "cell-a")

	item, err := service.DetachVolume(context.Background(), "vol-1")
	if err != nil {
		t.Fatalf("DetachVolume: %v", err)
	}
	if item.AttachedServerID != "" || item.Status != "available" {
		t.Fatalf("unexpected volume: %#v", item)
	}
	if len(publisher.events) != 1 || publisher.events[0].EventType != "volume.detached" {
		t.Fatalf("expected detached event, got %#v", publisher.events)
	}

	store.volumes["vol-2"] = volumeWith(func(v *volumekit.Volume) { v.ID = "vol-2" })
	if _, err := service.DetachVolume(context.Background(), "vol-2"); !errors.Is(err, ErrVolumeNotAttached) {
		t.Fatalf("expected not attached, got %v", err)
	}

	store.saveErr = errors.New("db down")
	attached := store.volumes["vol-1"]
	attached.AttachedServerID = "srv-1"
	store.volumes["vol-1"] = attached
	if _, err := service.DetachVolume(context.Background(), "vol-1"); err == nil {
		t.Fatal("expected save error")
	}
}

func TestSnapshotLifecycle(t *testing.T) {
	store := newFakeStore()
	store.volumes["vol-1"] = volumeWith()
	agent := &fakeAgent{}
	service := NewService(store, agent, &fakeHosts{}, nil, "cell-a")

	snapshot, err := service.CreateSnapshot(context.Background(), volumekit.CreateVolumeSnapshotRequest{VolumeID: "vol-1", ProjectID: "proj-1", Name: "snap"})
	if err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}
	if snapshot.Status != "available" || snapshot.SizeGB != 10 || snapshot.VolumeID != "vol-1" {
		t.Fatalf("unexpected snapshot: %#v", snapshot)
	}

	items, err := service.ListSnapshots(context.Background(), "proj-1", "vol-1")
	if err != nil || len(items) != 1 {
		t.Fatalf("ListSnapshots: %v %#v", err, items)
	}

	got, err := service.GetSnapshot(context.Background(), snapshot.ID)
	if err != nil || got.ID != snapshot.ID {
		t.Fatalf("GetSnapshot: %v %#v", err, got)
	}

	volume, err := service.RestoreSnapshot(context.Background(), snapshot.ID)
	if err != nil || volume.ID != "vol-1" {
		t.Fatalf("RestoreSnapshot: %v %#v", err, volume)
	}
	if len(agent.restored) != 1 {
		t.Fatalf("expected host restore call, got %v", agent.restored)
	}

	if err := service.DeleteSnapshot(context.Background(), snapshot.ID); err != nil {
		t.Fatalf("DeleteSnapshot: %v", err)
	}
	if _, err := service.GetSnapshot(context.Background(), snapshot.ID); !errors.Is(err, ErrSnapshotNotFound) {
		t.Fatalf("expected snapshot not found, got %v", err)
	}
}

func TestSnapshotErrors(t *testing.T) {
	store := newFakeStore()
	store.volumes["vol-1"] = volumeWith()
	agent := &fakeAgent{}
	service := NewService(store, agent, &fakeHosts{}, nil, "cell-a")

	if _, err := service.CreateSnapshot(context.Background(), volumekit.CreateVolumeSnapshotRequest{VolumeID: "vol-1", ProjectID: "other", Name: "snap"}); !errors.Is(err, ErrSnapshotInUse) {
		t.Fatalf("expected project mismatch, got %v", err)
	}
	if _, err := service.CreateSnapshot(context.Background(), volumekit.CreateVolumeSnapshotRequest{VolumeID: "vol-1", ProjectID: "proj-1"}); err == nil {
		t.Fatal("expected missing name error")
	}
	if _, err := service.CreateSnapshot(context.Background(), volumekit.CreateVolumeSnapshotRequest{VolumeID: "missing", ProjectID: "proj-1", Name: "snap"}); !errors.Is(err, ErrVolumeNotFound) {
		t.Fatalf("expected volume not found, got %v", err)
	}

	agent.snapCreate = ports.ErrBackendUnavailable
	if _, err := service.CreateSnapshot(context.Background(), volumekit.CreateVolumeSnapshotRequest{VolumeID: "vol-1", ProjectID: "proj-1", Name: "snap"}); !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("expected backend unavailable, got %v", err)
	}

	store.snapshotSave = errors.New("db down")
	agent.snapCreate = nil
	if _, err := service.CreateSnapshot(context.Background(), volumekit.CreateVolumeSnapshotRequest{VolumeID: "vol-1", ProjectID: "proj-1", Name: "snap"}); err == nil {
		t.Fatal("expected save error")
	}

	snapshot := volumekit.VolumeSnapshot{ID: "snap-1", VolumeID: "vol-1", ProjectID: "proj-1", Status: "available"}
	store.snapshots["snap-1"] = snapshot

	store.volumes["vol-1"] = volumeWith(func(v *volumekit.Volume) { v.AttachedServerID = "srv-1" })
	if _, err := service.RestoreSnapshot(context.Background(), "snap-1"); !errors.Is(err, ErrVolumeInUse) {
		t.Fatalf("expected in use, got %v", err)
	}
	store.volumes["vol-1"] = volumeWith()
	agent.snapRestore = ports.ErrBackendUnavailable
	if _, err := service.RestoreSnapshot(context.Background(), "snap-1"); !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("expected backend unavailable, got %v", err)
	}
	agent.snapRestore = nil
	store.saveErr = errors.New("db down")
	if _, err := service.RestoreSnapshot(context.Background(), "snap-1"); err == nil {
		t.Fatal("expected save error")
	}
	store.saveErr = nil

	agent.snapDelete = ports.ErrBackendUnavailable
	if err := service.DeleteSnapshot(context.Background(), "snap-1"); !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("expected backend unavailable, got %v", err)
	}
	agent.snapDelete = nil
	store.snapshotDel = errors.New("db down")
	if err := service.DeleteSnapshot(context.Background(), "snap-1"); err == nil {
		t.Fatal("expected delete error")
	}
	store.snapshotDel = nil

	if _, err := service.GetSnapshot(context.Background(), "missing"); !errors.Is(err, ErrSnapshotNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
	store.snapshotList = errors.New("db down")
	if _, err := service.ListSnapshots(context.Background(), "", ""); err == nil {
		t.Fatal("expected list error")
	}
}

func TestSnapshotOperationsRequireSnapshotStore(t *testing.T) {
	store := &volumeOnlyStore{volumes: map[string]volumekit.Volume{"vol-1": volumeWith()}}
	service := NewService(store, &fakeAgent{}, &fakeHosts{}, nil, "cell-a")

	if _, err := service.ListSnapshots(context.Background(), "", ""); !errors.Is(err, ErrSnapshotUnsupported) {
		t.Fatalf("expected unsupported, got %v", err)
	}
	if _, err := service.CreateSnapshot(context.Background(), volumekit.CreateVolumeSnapshotRequest{VolumeID: "vol-1", ProjectID: "proj-1", Name: "snap"}); !errors.Is(err, ErrSnapshotUnsupported) {
		t.Fatalf("expected unsupported, got %v", err)
	}
	if _, err := service.GetSnapshot(context.Background(), "snap-1"); !errors.Is(err, ErrSnapshotUnsupported) {
		t.Fatalf("expected unsupported, got %v", err)
	}
	if err := service.DeleteSnapshot(context.Background(), "snap-1"); !errors.Is(err, ErrSnapshotUnsupported) {
		t.Fatalf("expected unsupported, got %v", err)
	}
	if _, err := service.RestoreSnapshot(context.Background(), "snap-1"); !errors.Is(err, ErrSnapshotUnsupported) {
		t.Fatalf("expected unsupported, got %v", err)
	}
}

func TestRestoreSnapshotMissingVolume(t *testing.T) {
	store := newFakeStore()
	store.snapshots["snap-1"] = volumekit.VolumeSnapshot{ID: "snap-1", VolumeID: "missing"}
	service := NewService(store, &fakeAgent{}, &fakeHosts{}, nil, "cell-a")
	if _, err := service.RestoreSnapshot(context.Background(), "snap-1"); !errors.Is(err, ErrVolumeNotFound) {
		t.Fatalf("expected volume not found, got %v", err)
	}
}

func TestDeleteSnapshotMissingVolume(t *testing.T) {
	store := newFakeStore()
	store.snapshots["snap-1"] = volumekit.VolumeSnapshot{ID: "snap-1", VolumeID: "missing"}
	service := NewService(store, &fakeAgent{}, &fakeHosts{}, nil, "cell-a")
	if err := service.DeleteSnapshot(context.Background(), "snap-1"); !errors.Is(err, ErrVolumeNotFound) {
		t.Fatalf("expected volume not found, got %v", err)
	}
}
