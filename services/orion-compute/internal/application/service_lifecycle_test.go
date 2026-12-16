package application

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/horizon/orion/libs/go/kit/compute"
	"github.com/horizon/orion/libs/go/kit/events"
	"github.com/horizon/orion/libs/go/kit/task"
	volumekit "github.com/horizon/orion/libs/go/kit/volume"
	"github.com/horizon/orion/services/orion-compute/internal/ports"
)

func activeServer() compute.Server {
	return compute.Server{
		ID:        "srv-1",
		ProjectID: "proj-1",
		Name:      "srv",
		Flavor:    "tiny",
		VCPUs:     1,
		MemoryMB:  512,
		DiskGB:    2,
		CellID:    "cell-1",
		HostID:    "host-1",
		Status:    "active",
		PortIDs:   []string{"port-1"},
		VolumeIDs: []string{"vol-1"},
	}
}

func TestReconcile(t *testing.T) {
	t.Parallel()

	t.Run("list failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.store.(*fakeServerStore).listErr = errors.New("list failed")
		if _, err := deps.service().Reconcile(context.Background()); err == nil {
			t.Fatal("expected list error")
		}
	})

	t.Run("missing instance marks error", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		store := deps.store.(*fakeServerStore)
		store.listServers = []compute.Server{{ID: "srv-1", Status: "active"}, {ID: "srv-2", Status: "error"}}
		deps.executor.observeErrs["srv-1"] = ports.ErrServerInstanceNotFound
		deps.executor.observeErrs["srv-2"] = ports.ErrServerInstanceNotFound

		reconciled, err := deps.service().Reconcile(context.Background())
		if err != nil {
			t.Fatalf("Reconcile returned error: %v", err)
		}
		if reconciled != 1 {
			t.Fatalf("unexpected reconciled count: %d", reconciled)
		}
		if store.servers["srv-1"].Status != "error" {
			t.Fatalf("expected error status: %#v", store.servers["srv-1"])
		}
	})

	t.Run("missing instance save failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.store.(*fakeServerStore).listServers = []compute.Server{{ID: "srv-1", Status: "active"}}
		deps.store.(*fakeServerStore).saveServerErr = []error{errors.New("save failed")}
		deps.executor.observeErrs["srv-1"] = ports.ErrServerInstanceNotFound

		if _, err := deps.service().Reconcile(context.Background()); err == nil {
			t.Fatal("expected save error")
		}
	})

	t.Run("observe failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.store.(*fakeServerStore).listServers = []compute.Server{{ID: "srv-1", Status: "active"}}
		deps.executor.observeErr = errors.New("observe failed")

		if _, err := deps.service().Reconcile(context.Background()); err == nil {
			t.Fatal("expected observe error")
		}
	})

	t.Run("unchanged and changed statuses", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		store := deps.store.(*fakeServerStore)
		store.listServers = []compute.Server{
			{ID: "srv-1", Status: "active"},
			{ID: "srv-2", Status: "active"},
			{ID: "srv-3", Status: "active"},
		}
		deps.executor.observations["srv-1"] = ports.ServerObservation{}
		deps.executor.observations["srv-2"] = ports.ServerObservation{Status: "active"}
		deps.executor.observations["srv-3"] = ports.ServerObservation{Status: "stopped"}

		reconciled, err := deps.service().Reconcile(context.Background())
		if err != nil {
			t.Fatalf("Reconcile returned error: %v", err)
		}
		if reconciled != 1 {
			t.Fatalf("unexpected reconciled count: %d", reconciled)
		}
		if store.servers["srv-3"].Status != "stopped" {
			t.Fatalf("expected updated status: %#v", store.servers["srv-3"])
		}
	})

	t.Run("changed status save failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.store.(*fakeServerStore).listServers = []compute.Server{{ID: "srv-1", Status: "active"}}
		deps.store.(*fakeServerStore).saveServerErr = []error{errors.New("save failed")}
		deps.executor.observations["srv-1"] = ports.ServerObservation{Status: "stopped"}

		if _, err := deps.service().Reconcile(context.Background()); err == nil {
			t.Fatal("expected save error")
		}
	})
}

func TestGetServerAndTask(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	store := deps.store.(*fakeServerStore)
	_ = store.SaveServer(context.Background(), activeServer())
	store.tasks["tsk-1"] = task.Task{ID: "tsk-1"}

	service := deps.service()
	server, err := service.GetServer(context.Background(), "srv-1")
	if err != nil || server.ID != "srv-1" {
		t.Fatalf("GetServer returned %#v, %v", server, err)
	}
	if _, err := service.GetServer(context.Background(), "missing"); !errors.Is(err, ErrServerNotFound) {
		t.Fatalf("expected ErrServerNotFound, got %v", err)
	}

	gotTask, err := service.GetTask(context.Background(), "tsk-1")
	if err != nil || gotTask.ID != "tsk-1" {
		t.Fatalf("GetTask returned %#v, %v", gotTask, err)
	}
	if _, err := service.GetTask(context.Background(), "missing"); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("expected ErrTaskNotFound, got %v", err)
	}

	store.getServerErr = errors.New("lookup failed")
	if _, err := service.GetServer(context.Background(), "srv-1"); err == nil || err.Error() != "lookup failed" {
		t.Fatalf("unexpected error: %v", err)
	}
	store.getTaskErr = errors.New("lookup failed")
	if _, err := service.GetTask(context.Background(), "tsk-1"); err == nil || err.Error() != "lookup failed" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestListServersIgnoresStoreError(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	deps.store.(*fakeServerStore).listErr = errors.New("list failed")
	if items := deps.service().ListServers(context.Background()); items != nil {
		t.Fatalf("expected nil servers, got %#v", items)
	}
}

func TestDeleteServerErrors(t *testing.T) {
	t.Parallel()

	t.Run("claim failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.store.(*fakeServerStore).createTaskErr = errors.New("claim failed")
		if _, err := deps.service().DeleteServer(context.Background(), "usr-1", "srv-1"); err == nil {
			t.Fatal("expected claim error")
		}
	})

	t.Run("duplicate task", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		store := deps.store.(*fakeServerStore)
		store.createTaskExists = true
		store.existingTask = task.Task{ID: "tsk-1", TargetRef: "srv-1", Status: task.StatusRunning}

		resourceTask, err := deps.service().DeleteServer(context.Background(), "usr-1", "srv-1")
		if err != nil || resourceTask.ID != "tsk-1" {
			t.Fatalf("unexpected result: %#v %v", resourceTask, err)
		}
	})

	t.Run("server not found", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		resourceTask, err := deps.service().DeleteServer(context.Background(), "usr-1", "srv-1")
		if !errors.Is(err, ErrServerNotFound) {
			t.Fatalf("expected ErrServerNotFound, got %v", err)
		}
		if resourceTask.ErrorCode != "server_not_found" || resourceTask.Status != task.StatusFailed {
			t.Fatalf("unexpected task: %#v", resourceTask)
		}
	})

	t.Run("server lookup failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.store.(*fakeServerStore).getServerErr = errors.New("lookup failed")
		if _, err := deps.service().DeleteServer(context.Background(), "usr-1", "srv-1"); err == nil {
			t.Fatal("expected lookup error")
		}
	})

	t.Run("finalizer setup failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		store := &finalizerServerStore{fakeServerStore: newFakeServerStore(), finalizerCapability: &finalizerCapability{ensureErr: errors.New("ensure failed")}}
		_ = store.SaveServer(context.Background(), activeServer())
		deps.store = store

		if _, err := deps.service().DeleteServer(context.Background(), "usr-1", "srv-1"); err == nil {
			t.Fatal("expected finalizer error")
		}
	})
}

func TestDeleteServerSuccess(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	store := deps.store.(*fakeServerStore)
	_ = store.SaveServer(context.Background(), activeServer())
	deps.volumes.volume = volumekit.Volume{ID: "vol-1"}

	resourceTask, err := deps.service().DeleteServer(context.Background(), "usr-1", "srv-1")
	if err != nil {
		t.Fatalf("DeleteServer returned error: %v", err)
	}
	if resourceTask.Status != task.StatusSucceeded {
		t.Fatalf("unexpected task: %#v", resourceTask)
	}
	if deps.volumes.detachCalls != 1 || len(deps.executor.detaches) != 1 {
		t.Fatalf("expected volume detach: %#v %#v", deps.volumes.detachCalls, deps.executor.detaches)
	}
	if len(deps.executor.deletes) != 1 || len(deps.networks.deleted) != 1 {
		t.Fatalf("expected server and port cleanup: %#v %#v", deps.executor.deletes, deps.networks.deleted)
	}
	if len(deps.selector.releases) != 1 || deps.selector.releases[0].HostID != "host-1" {
		t.Fatalf("expected host release: %#v", deps.selector.releases)
	}
	if deps.cmd.desireds != 1 || deps.cmd.lastDeleted != "srv-1" || deps.cmd.lastDesired != nil {
		t.Fatalf("unexpected desired state delete: %#v", deps.cmd.lastDesired)
	}
	if len(store.deletedServers) != 1 || len(deps.publisher.events) == 0 {
		t.Fatalf("expected server deletion and events: %#v", store.deletedServers)
	}
}

func TestDeleteServerFinalizersAndQuota(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	store := &fullServerStore{
		fakeServerStore:     newFakeServerStore(),
		quotaCapability:     &quotaCapability{},
		finalizerCapability: &finalizerCapability{},
	}
	_ = store.SaveServer(context.Background(), activeServer())
	deps.store = store
	deps.volumes.volume = volumekit.Volume{ID: "vol-1"}

	resourceTask, err := deps.service().DeleteServer(context.Background(), "usr-1", "srv-1")
	if err != nil {
		t.Fatalf("DeleteServer returned error: %v", err)
	}
	if resourceTask.Status != task.StatusSucceeded {
		t.Fatalf("unexpected task: %#v", resourceTask)
	}
	if len(store.finalizerCapability.ensured) != 4 {
		t.Fatalf("expected finalizers: %#v", store.finalizerCapability.ensured)
	}
	if len(store.finalizerCapability.removed) == 0 {
		t.Fatal("expected finalizer removals")
	}
	if len(store.releases) != 1 || store.releases[0].instances != 1 {
		t.Fatalf("expected quota release: %#v", store.releases)
	}
	if len(store.deletedServers) != 1 {
		t.Fatalf("expected server deletion: %#v", store.deletedServers)
	}
}

func TestDeleteServerFinalizerRemainingBlocksDeletion(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	store := &finalizerServerStore{
		fakeServerStore:     newFakeServerStore(),
		finalizerCapability: &finalizerCapability{finalizers: []string{"volume.detach"}},
	}
	_ = store.SaveServer(context.Background(), activeServer())
	deps.store = store
	deps.volumes.volume = volumekit.Volume{ID: "vol-1"}

	if _, err := deps.service().DeleteServer(context.Background(), "usr-1", "srv-1"); err != nil {
		t.Fatalf("DeleteServer returned error: %v", err)
	}
	if len(store.deletedServers) != 0 {
		t.Fatalf("expected server to be retained: %#v", store.deletedServers)
	}
}

func TestDeleteServerFinalizerListErrorBlocksDeletion(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	store := &finalizerServerStore{
		fakeServerStore:     newFakeServerStore(),
		finalizerCapability: &finalizerCapability{listErr: errors.New("list failed")},
	}
	_ = store.SaveServer(context.Background(), activeServer())
	deps.store = store
	deps.volumes.volume = volumekit.Volume{ID: "vol-1"}

	if _, err := deps.service().DeleteServer(context.Background(), "usr-1", "srv-1"); err != nil {
		t.Fatalf("DeleteServer returned error: %v", err)
	}
	if len(store.deletedServers) != 0 {
		t.Fatalf("expected server to be retained: %#v", store.deletedServers)
	}
}

func TestDeleteServerVolumeErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		getErr    error
		detachErr error
		stateErr  error
		code      string
		wantErr   error
	}{
		{name: "lookup not found", getErr: ports.ErrVolumeNotFound, code: "volume_lookup_failed", wantErr: ErrVolumeNotFound},
		{name: "lookup unavailable", getErr: ports.ErrVolumeBackendUnavailable, code: "volume_lookup_failed", wantErr: ErrVolumeBackendUnavailable},
		{name: "lookup generic", getErr: errors.New("lookup failed"), code: "volume_lookup_failed"},
		{name: "executor detach", detachErr: errors.New("detach failed"), code: "volume_detach_failed"},
		{name: "state detach", stateErr: ports.ErrVolumeNotAttached, code: "volume_state_detach_failed", wantErr: ErrVolumeNotAttached},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			deps := newDeps()
			store := deps.store.(*fakeServerStore)
			_ = store.SaveServer(context.Background(), activeServer())
			deps.volumes.volume = volumekit.Volume{ID: "vol-1"}
			deps.volumes.getErr = tt.getErr
			deps.executor.detachErr = tt.detachErr
			deps.volumes.stateDetachErr = tt.stateErr

			resourceTask, err := deps.service().DeleteServer(context.Background(), "usr-1", "srv-1")
			if err == nil {
				t.Fatal("expected error")
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Fatalf("expected %v, got %v", tt.wantErr, err)
			}
			if resourceTask.ErrorCode != tt.code {
				t.Fatalf("unexpected task: %#v", resourceTask)
			}
		})
	}
}

func TestDeleteServerExecutorDeleteFailure(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	_ = deps.store.(*fakeServerStore).SaveServer(context.Background(), activeServer())
	deps.volumes.volume = volumekit.Volume{ID: "vol-1"}
	deps.executor.deleteErr = errors.New("destroy failed")

	resourceTask, err := deps.service().DeleteServer(context.Background(), "usr-1", "srv-1")
	if err == nil || err.Error() != "destroy failed" {
		t.Fatalf("unexpected error: %v", err)
	}
	if resourceTask.ErrorCode != "delete_failed" {
		t.Fatalf("unexpected task: %#v", resourceTask)
	}
}

func TestDeleteServerCleanupFailures(t *testing.T) {
	t.Parallel()

	t.Run("port cleanup failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		_ = deps.store.(*fakeServerStore).SaveServer(context.Background(), activeServer())
		deps.volumes.volume = volumekit.Volume{ID: "vol-1"}
		deps.networks.deleteErr = []error{errors.New("port delete failed")}

		resourceTask, err := deps.service().DeleteServer(context.Background(), "usr-1", "srv-1")
		if err == nil || err.Error() != "port delete failed" {
			t.Fatalf("unexpected error: %v", err)
		}
		if resourceTask.ErrorCode != "port_cleanup_failed" {
			t.Fatalf("unexpected task: %#v", resourceTask)
		}
	})

	t.Run("port not found is ignored", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		_ = deps.store.(*fakeServerStore).SaveServer(context.Background(), activeServer())
		deps.volumes.volume = volumekit.Volume{ID: "vol-1"}
		deps.networks.deleteErr = []error{ports.ErrNetworkNotFound}

		resourceTask, err := deps.service().DeleteServer(context.Background(), "usr-1", "srv-1")
		if err != nil {
			t.Fatalf("DeleteServer returned error: %v", err)
		}
		if resourceTask.Status != task.StatusSucceeded {
			t.Fatalf("unexpected task: %#v", resourceTask)
		}
	})

	t.Run("release failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		_ = deps.store.(*fakeServerStore).SaveServer(context.Background(), activeServer())
		deps.volumes.volume = volumekit.Volume{ID: "vol-1"}
		deps.selector.releaseErr = errors.New("release failed")

		resourceTask, err := deps.service().DeleteServer(context.Background(), "usr-1", "srv-1")
		if err == nil || err.Error() != "release failed" {
			t.Fatalf("unexpected error: %v", err)
		}
		if resourceTask.ErrorCode != "placement_release_failed" {
			t.Fatalf("unexpected task: %#v", resourceTask)
		}
	})

	t.Run("cleanup and release failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		_ = deps.store.(*fakeServerStore).SaveServer(context.Background(), activeServer())
		deps.volumes.volume = volumekit.Volume{ID: "vol-1"}
		deps.networks.deleteErr = []error{errors.New("port delete failed")}
		deps.selector.releaseErr = errors.New("release failed")

		resourceTask, err := deps.service().DeleteServer(context.Background(), "usr-1", "srv-1")
		if err == nil || !strings.Contains(err.Error(), "port delete failed") || !strings.Contains(err.Error(), "release failed") {
			t.Fatalf("unexpected error: %v", err)
		}
		if resourceTask.ErrorCode != "delete_cleanup_failed" {
			t.Fatalf("unexpected task: %#v", resourceTask)
		}
	})

	t.Run("desired state failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		_ = deps.store.(*fakeServerStore).SaveServer(context.Background(), activeServer())
		deps.volumes.volume = volumekit.Volume{ID: "vol-1"}
		deps.cmd.desiredErr = errors.New("publish failed")

		resourceTask, err := deps.service().DeleteServer(context.Background(), "usr-1", "srv-1")
		if err == nil || err.Error() != "publish failed" {
			t.Fatalf("unexpected error: %v", err)
		}
		if resourceTask.ErrorCode != "port_cleanup_failed" {
			t.Fatalf("unexpected task: %#v", resourceTask)
		}
	})
}

func TestDeleteServerReleaseFallback(t *testing.T) {
	t.Parallel()

	t.Run("flavor resources", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		server := activeServer()
		server.VCPUs, server.MemoryMB, server.DiskGB = 0, 0, 0
		_ = deps.store.(*fakeServerStore).SaveServer(context.Background(), server)
		deps.volumes.volume = volumekit.Volume{ID: "vol-1"}

		if _, err := deps.service().DeleteServer(context.Background(), "usr-1", "srv-1"); err != nil {
			t.Fatalf("DeleteServer returned error: %v", err)
		}
		if len(deps.selector.releases) != 1 || deps.selector.releases[0].VCPUs != 1 || deps.selector.releases[0].MemoryMB != 512 {
			t.Fatalf("unexpected release: %#v", deps.selector.releases)
		}
	})

	t.Run("unknown flavor leaves zero resources", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		server := activeServer()
		server.VCPUs, server.MemoryMB, server.DiskGB = 0, 0, 0
		server.Flavor = "unknown"
		_ = deps.store.(*fakeServerStore).SaveServer(context.Background(), server)
		deps.volumes.volume = volumekit.Volume{ID: "vol-1"}

		if _, err := deps.service().DeleteServer(context.Background(), "usr-1", "srv-1"); err != nil {
			t.Fatalf("DeleteServer returned error: %v", err)
		}
		if len(deps.selector.releases) != 1 || deps.selector.releases[0].VCPUs != 0 {
			t.Fatalf("unexpected release: %#v", deps.selector.releases)
		}
	})
}

func TestAttachVolumeErrors(t *testing.T) {
	t.Parallel()

	t.Run("claim failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.store.(*fakeServerStore).createTaskErr = errors.New("claim failed")
		if _, _, err := deps.service().AttachVolume(context.Background(), "usr-1", "srv-1", "vol-1"); err == nil {
			t.Fatal("expected claim error")
		}
	})

	t.Run("duplicate task server found", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		store := deps.store.(*fakeServerStore)
		store.createTaskExists = true
		store.existingTask = task.Task{ID: "tsk-1", TargetRef: "srv-1"}
		_ = store.SaveServer(context.Background(), activeServer())

		server, resourceTask, err := deps.service().AttachVolume(context.Background(), "usr-1", "srv-1", "vol-1")
		if err != nil || server.ID != "srv-1" || resourceTask.ID != "tsk-1" {
			t.Fatalf("unexpected result: %#v %#v %v", server, resourceTask, err)
		}
	})

	t.Run("duplicate task server missing", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		store := deps.store.(*fakeServerStore)
		store.createTaskExists = true
		store.existingTask = task.Task{ID: "tsk-1", TargetRef: "srv-1"}

		_, _, err := deps.service().AttachVolume(context.Background(), "usr-1", "srv-1", "vol-1")
		if !errors.Is(err, ErrServerNotFound) {
			t.Fatalf("expected ErrServerNotFound, got %v", err)
		}
	})

	t.Run("duplicate task lookup failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		store := deps.store.(*fakeServerStore)
		store.createTaskExists = true
		store.existingTask = task.Task{ID: "tsk-1", TargetRef: "srv-1"}
		store.getServerErr = errors.New("lookup failed")

		if _, _, err := deps.service().AttachVolume(context.Background(), "usr-1", "srv-1", "vol-1"); err == nil {
			t.Fatal("expected lookup error")
		}
	})

	t.Run("server missing", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		_, resourceTask, err := deps.service().AttachVolume(context.Background(), "usr-1", "srv-1", "vol-1")
		if !errors.Is(err, ErrServerNotFound) || resourceTask.ErrorCode != "server_not_found" {
			t.Fatalf("unexpected result: %#v %v", resourceTask, err)
		}
	})

	t.Run("server lookup failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.store.(*fakeServerStore).getServerErr = errors.New("lookup failed")
		if _, _, err := deps.service().AttachVolume(context.Background(), "usr-1", "srv-1", "vol-1"); err == nil {
			t.Fatal("expected lookup error")
		}
	})
}

func TestAttachVolumeManagerErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		err     error
		wantErr error
	}{
		{name: "not found", err: ports.ErrVolumeNotFound, wantErr: ErrVolumeNotFound},
		{name: "backend unavailable", err: ports.ErrVolumeBackendUnavailable, wantErr: ErrVolumeBackendUnavailable},
		{name: "in use", err: ports.ErrVolumeInUse, wantErr: ErrVolumeInUse},
		{name: "not attached", err: ports.ErrVolumeNotAttached, wantErr: ErrVolumeNotAttached},
		{name: "generic", err: errors.New("attach failed")},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			deps := newDeps()
			_ = deps.store.(*fakeServerStore).SaveServer(context.Background(), activeServer())
			deps.volumes.attachErr = tt.err

			_, resourceTask, err := deps.service().AttachVolume(context.Background(), "usr-1", "srv-1", "vol-1")
			if err == nil {
				t.Fatal("expected error")
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Fatalf("expected %v, got %v", tt.wantErr, err)
			}
			if resourceTask.ErrorCode != "volume_attach_failed" {
				t.Fatalf("unexpected task: %#v", resourceTask)
			}
		})
	}
}

func TestAttachVolumeExecutorFailure(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	_ = deps.store.(*fakeServerStore).SaveServer(context.Background(), activeServer())
	deps.volumes.volume = volumekit.Volume{ID: "vol-1"}
	deps.executor.attachErr = errors.New("libvirt failed")

	_, resourceTask, err := deps.service().AttachVolume(context.Background(), "usr-1", "srv-1", "vol-1")
	if err == nil || err.Error() != "libvirt failed" {
		t.Fatalf("unexpected error: %v", err)
	}
	if resourceTask.ErrorCode != "libvirt_attach_failed" || deps.volumes.detachCalls != 1 {
		t.Fatalf("unexpected result: %#v detach=%d", resourceTask, deps.volumes.detachCalls)
	}
}

func TestAttachVolumeSuccess(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	_ = deps.store.(*fakeServerStore).SaveServer(context.Background(), activeServer())
	deps.volumes.volume = volumekit.Volume{ID: "vol-2"}

	server, resourceTask, err := deps.service().AttachVolume(context.Background(), "usr-1", "srv-1", "vol-2")
	if err != nil {
		t.Fatalf("AttachVolume returned error: %v", err)
	}
	if len(server.VolumeIDs) != 2 || server.VolumeIDs[1] != "vol-2" {
		t.Fatalf("unexpected volumes: %#v", server.VolumeIDs)
	}
	if resourceTask.Status != task.StatusSucceeded || len(deps.executor.attaches) != 1 {
		t.Fatalf("unexpected task: %#v", resourceTask)
	}
}

func TestDetachVolumeErrors(t *testing.T) {
	t.Parallel()

	t.Run("claim failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.store.(*fakeServerStore).createTaskErr = errors.New("claim failed")
		if _, _, err := deps.service().DetachVolume(context.Background(), "usr-1", "srv-1", "vol-1"); err == nil {
			t.Fatal("expected claim error")
		}
	})

	t.Run("server missing", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		_, resourceTask, err := deps.service().DetachVolume(context.Background(), "usr-1", "srv-1", "vol-1")
		if !errors.Is(err, ErrServerNotFound) || resourceTask.ErrorCode != "server_not_found" {
			t.Fatalf("unexpected result: %#v %v", resourceTask, err)
		}
	})

	t.Run("server lookup failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.store.(*fakeServerStore).getServerErr = errors.New("lookup failed")
		if _, _, err := deps.service().DetachVolume(context.Background(), "usr-1", "srv-1", "vol-1"); err == nil {
			t.Fatal("expected lookup error")
		}
	})

	t.Run("volume not attached", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		_ = deps.store.(*fakeServerStore).SaveServer(context.Background(), activeServer())

		server, resourceTask, err := deps.service().DetachVolume(context.Background(), "usr-1", "srv-1", "vol-2")
		if !errors.Is(err, ErrVolumeNotAttached) || resourceTask.ErrorCode != "volume_not_attached" {
			t.Fatalf("unexpected result: %#v %v", resourceTask, err)
		}
		if server.Status != "error" {
			t.Fatalf("unexpected server: %#v", server)
		}
	})

	t.Run("duplicate task", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		store := deps.store.(*fakeServerStore)
		store.createTaskExists = true
		store.existingTask = task.Task{ID: "tsk-1", TargetRef: "srv-1"}
		_ = store.SaveServer(context.Background(), activeServer())

		server, resourceTask, err := deps.service().DetachVolume(context.Background(), "usr-1", "srv-1", "vol-1")
		if err != nil || server.ID != "srv-1" || resourceTask.ID != "tsk-1" {
			t.Fatalf("unexpected result: %#v %#v %v", server, resourceTask, err)
		}
	})
}

func TestDetachVolumeFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		getErr   error
		execErr  error
		stateErr error
		code     string
		wantErr  error
	}{
		{name: "lookup not found", getErr: ports.ErrVolumeNotFound, code: "volume_lookup_failed", wantErr: ErrVolumeNotFound},
		{name: "lookup generic", getErr: errors.New("lookup failed"), code: "volume_lookup_failed"},
		{name: "executor detach", execErr: errors.New("detach failed"), code: "libvirt_detach_failed"},
		{name: "state detach", stateErr: ports.ErrVolumeNotAttached, code: "volume_state_detach_failed", wantErr: ErrVolumeNotAttached},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			deps := newDeps()
			_ = deps.store.(*fakeServerStore).SaveServer(context.Background(), activeServer())
			deps.volumes.volume = volumekit.Volume{ID: "vol-1"}
			deps.volumes.getErr = tt.getErr
			deps.executor.detachErr = tt.execErr
			deps.volumes.stateDetachErr = tt.stateErr

			_, resourceTask, err := deps.service().DetachVolume(context.Background(), "usr-1", "srv-1", "vol-1")
			if err == nil {
				t.Fatal("expected error")
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Fatalf("expected %v, got %v", tt.wantErr, err)
			}
			if resourceTask.ErrorCode != tt.code {
				t.Fatalf("unexpected task: %#v", resourceTask)
			}
		})
	}
}

func TestDetachVolumeSuccess(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	server := activeServer()
	server.VolumeIDs = []string{"vol-1", "vol-2"}
	_ = deps.store.(*fakeServerStore).SaveServer(context.Background(), server)
	deps.volumes.volume = volumekit.Volume{ID: "vol-1"}

	updated, resourceTask, err := deps.service().DetachVolume(context.Background(), "usr-1", "srv-1", "vol-1")
	if err != nil {
		t.Fatalf("DetachVolume returned error: %v", err)
	}
	if len(updated.VolumeIDs) != 1 || updated.VolumeIDs[0] != "vol-2" {
		t.Fatalf("unexpected volumes: %#v", updated.VolumeIDs)
	}
	if resourceTask.Status != task.StatusSucceeded || len(deps.executor.detaches) != 1 {
		t.Fatalf("unexpected task: %#v", resourceTask)
	}
}

func TestMapVolumeError(t *testing.T) {
	t.Parallel()

	cases := []struct {
		err  error
		want error
	}{
		{ports.ErrVolumeNotFound, ErrVolumeNotFound},
		{ports.ErrVolumeBackendUnavailable, ErrVolumeBackendUnavailable},
		{ports.ErrVolumeInUse, ErrVolumeInUse},
		{ports.ErrVolumeNotAttached, ErrVolumeNotAttached},
	}
	for _, tc := range cases {
		if got := mapVolumeError(tc.err); !errors.Is(got, tc.want) {
			t.Fatalf("mapVolumeError(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
	generic := errors.New("generic")
	if got := mapVolumeError(generic); got != generic {
		t.Fatalf("expected passthrough, got %v", got)
	}
}

func TestServerStatusFromTask(t *testing.T) {
	t.Parallel()

	cases := map[task.Status]string{
		task.StatusFailed:    "error",
		task.StatusSucceeded: "active",
		task.StatusRunning:   "building",
		task.StatusPending:   "building",
	}
	for status, want := range cases {
		if got := serverStatusFromTask(status); got != want {
			t.Fatalf("serverStatusFromTask(%s) = %s, want %s", status, got, want)
		}
	}
}

func TestResourcesForFlavor(t *testing.T) {
	t.Parallel()

	cases := map[string]flavorResources{
		"tiny":   {VCPUs: 1, MemoryMB: 512, DiskGB: 1},
		"small":  {VCPUs: 1, MemoryMB: 1024, DiskGB: 2},
		"medium": {VCPUs: 2, MemoryMB: 2048, DiskGB: 4},
		"large":  {VCPUs: 4, MemoryMB: 4096, DiskGB: 8},
	}
	for flavor, want := range cases {
		got, err := resourcesForFlavor(flavor)
		if err != nil {
			t.Fatalf("resourcesForFlavor(%s): %v", flavor, err)
		}
		if got != want {
			t.Fatalf("resourcesForFlavor(%s) = %#v, want %#v", flavor, got, want)
		}
	}
	if _, err := resourcesForFlavor("unknown"); !errors.Is(err, ErrUnknownFlavor) {
		t.Fatalf("expected ErrUnknownFlavor, got %v", err)
	}
}

func TestPublishTaskEventTypes(t *testing.T) {
	t.Parallel()

	cases := map[task.Status]string{
		task.StatusFailed:    events.TaskFailed,
		task.StatusRunning:   events.TaskStarted,
		task.StatusPending:   events.TaskCreated,
		task.StatusSucceeded: events.TaskSucceeded,
		task.StatusCancelled: events.TaskSucceeded,
	}
	for status, want := range cases {
		deps := newDeps()
		deps.service().publishTask(context.Background(), task.Task{ID: "tsk-1", Status: status})
		if len(deps.publisher.events) != 1 || deps.publisher.events[0].EventType != want {
			t.Fatalf("status %s: unexpected events %#v", status, deps.publisher.events)
		}
	}
}

func TestRemoveStringAndOperationID(t *testing.T) {
	t.Parallel()

	items := removeString([]string{"a", "b", "a"}, "a")
	if len(items) != 1 || items[0] != "b" {
		t.Fatalf("unexpected items: %#v", items)
	}
	if got := operationIDForTask("tsk_123"); got != "op_123" {
		t.Fatalf("unexpected operation id: %s", got)
	}
	if got := operationIDForTask("other"); got != "op_other" {
		t.Fatalf("unexpected operation id: %s", got)
	}
}
