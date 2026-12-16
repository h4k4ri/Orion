package application

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/horizon/orion/libs/go/kit/compute"
	"github.com/horizon/orion/libs/go/kit/httpx"
	"github.com/horizon/orion/libs/go/kit/image"
	networkkit "github.com/horizon/orion/libs/go/kit/network"
	"github.com/horizon/orion/libs/go/kit/task"
	placementclient "github.com/horizon/orion/services/orion-compute/internal/adapters/placementclient"
	"github.com/horizon/orion/services/orion-compute/internal/ports"
)

func TestCreateServerSuccess(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	deps.images = configurableImageResolver{img: image.Image{ID: "img-1", MinDiskGB: 4, Path: "/images/img-1.qcow2"}}
	deps.networks.results = []networkkit.Port{{ID: "port-1", MACAddress: "fa:16:3e:00:00:01", FixedIPs: []networkkit.FixedIP{{IPAddress: "10.0.0.5"}}}}

	service := deps.service()
	server, resourceTask, err := service.CreateServer(context.Background(), "usr-1", "proj-1", baseRequest())
	if err != nil {
		t.Fatalf("CreateServer returned error: %v", err)
	}
	if server.Status != "active" || server.ProjectID != "proj-1" || server.HostID != "host-local" || server.CellID != "cell-local" {
		t.Fatalf("unexpected server: %#v", server)
	}
	if server.VCPUs != 1 || server.MemoryMB != 512 || server.DiskGB != 4 {
		t.Fatalf("unexpected resources: %#v", server)
	}
	if len(server.PortIDs) != 1 || server.PortIDs[0] != "port-1" {
		t.Fatalf("unexpected ports: %#v", server.PortIDs)
	}
	if resourceTask.Status != task.StatusSucceeded || resourceTask.ID != server.TaskID {
		t.Fatalf("unexpected task: %#v", resourceTask)
	}
	if len(deps.selector.requests) != 1 || !deps.selector.requests[0].RequireNodeAgent || deps.selector.requests[0].DiskGB != 4 {
		t.Fatalf("unexpected selection request: %#v", deps.selector.requests)
	}
	if len(deps.networks.requests) != 1 || deps.networks.requests[0].BindingHostID != "host-local" || deps.networks.requests[0].DeviceOwner != "compute:orion" {
		t.Fatalf("unexpected port request: %#v", deps.networks.requests)
	}
	if deps.executor.builds != 1 {
		t.Fatalf("unexpected build count: %d", deps.executor.builds)
	}
	if len(deps.publisher.events) != 2 || deps.publisher.events[0].EventType != "task.started" || deps.publisher.events[1].EventType != "task.succeeded" {
		t.Fatalf("unexpected events: %#v", deps.publisher.events)
	}
}

func TestCreateServerImageErrors(t *testing.T) {
	t.Parallel()

	t.Run("image not found", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.images = configurableImageResolver{err: ports.ErrImageNotFound}
		_, _, err := deps.service().CreateServer(context.Background(), "usr-1", "proj-1", baseRequest())
		if !errors.Is(err, ErrImageNotFound) {
			t.Fatalf("expected ErrImageNotFound, got %v", err)
		}
	})

	t.Run("image lookup failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.images = configurableImageResolver{err: errors.New("registry down")}
		_, _, err := deps.service().CreateServer(context.Background(), "usr-1", "proj-1", baseRequest())
		if err == nil || err.Error() != "registry down" {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestCreateServerUnknownFlavor(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	req := baseRequest()
	req.Flavor = "gigantic"
	_, _, err := deps.service().CreateServer(context.Background(), "usr-1", "proj-1", req)
	if !errors.Is(err, ErrUnknownFlavor) {
		t.Fatalf("expected ErrUnknownFlavor, got %v", err)
	}
}

func TestCreateServerClaimError(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	deps.store.(*fakeServerStore).createTaskErr = errors.New("claim failed")
	_, _, err := deps.service().CreateServer(context.Background(), "usr-1", "proj-1", baseRequest())
	if err == nil || err.Error() != "claim failed" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCreateServerDuplicateReturnsExistingResult(t *testing.T) {
	t.Parallel()

	t.Run("stored server", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		store := deps.store.(*fakeServerStore)
		store.createTaskExists = true
		store.existingTask = task.Task{ID: "tsk-1", TargetRef: "srv-1", Status: task.StatusSucceeded}
		_ = store.SaveServer(context.Background(), compute.Server{ID: "srv-1", Status: "active"})

		server, resourceTask, err := deps.service().CreateServer(context.Background(), "usr-1", "proj-1", baseRequest())
		if err != nil {
			t.Fatalf("CreateServer returned error: %v", err)
		}
		if server.ID != "srv-1" || server.Status != "active" || resourceTask.ID != "tsk-1" {
			t.Fatalf("unexpected result: %#v %#v", server, resourceTask)
		}
	})

	t.Run("synthesized server statuses", func(t *testing.T) {
		t.Parallel()
		statuses := map[task.Status]string{
			task.StatusFailed:    "error",
			task.StatusSucceeded: "active",
			task.StatusRunning:   "building",
		}
		for status, want := range statuses {
			deps := newDeps()
			store := deps.store.(*fakeServerStore)
			store.createTaskExists = true
			store.existingTask = task.Task{ID: "tsk-1", TargetRef: "srv-1", Status: status}

			service := deps.service()
			server, resourceTask, err := service.existingCreateResult(context.Background(), store.existingTask)
			if err != nil {
				t.Fatalf("existingCreateResult returned error: %v", err)
			}
			if server.ID != "srv-1" || server.Status != want || server.TaskID != "tsk-1" || resourceTask.ID != "tsk-1" {
				t.Fatalf("unexpected result for %s: %#v", status, server)
			}
		}
	})

	t.Run("store lookup failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		store := deps.store.(*fakeServerStore)
		store.getServerErr = errors.New("lookup failed")
		_, _, err := deps.service().existingCreateResult(context.Background(), task.Task{TargetRef: "srv-1"})
		if err == nil || err.Error() != "lookup failed" {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestCreateServerSaveError(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	deps.store.(*fakeServerStore).saveServerErr = []error{errors.New("save failed")}
	_, _, err := deps.service().CreateServer(context.Background(), "usr-1", "proj-1", baseRequest())
	if err == nil || err.Error() != "save failed" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCreateServerSelectionErrors(t *testing.T) {
	t.Parallel()

	t.Run("no valid host", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.selector.selectErrs = []error{placementclient.ErrNoValidHost}
		server, resourceTask, err := deps.service().CreateServer(context.Background(), "usr-1", "proj-1", baseRequest())
		if !errors.Is(err, ErrNoValidHost) {
			t.Fatalf("expected ErrNoValidHost, got %v", err)
		}
		if resourceTask.ErrorCode != "no_valid_host" || server.Status != "error" {
			t.Fatalf("unexpected result: %#v %#v", server, resourceTask)
		}
		if len(deps.selector.releases) != 0 {
			t.Fatalf("unexpected host release: %#v", deps.selector.releases)
		}
	})

	t.Run("selection failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.selector.selectErrs = []error{errors.New("placement down")}
		_, resourceTask, err := deps.service().CreateServer(context.Background(), "usr-1", "proj-1", baseRequest())
		if err == nil || err.Error() != "placement down" {
			t.Fatalf("unexpected error: %v", err)
		}
		if resourceTask.ErrorCode != "host_selection_failed" {
			t.Fatalf("unexpected task: %#v", resourceTask)
		}
	})
}

func TestCreateServerSaveAfterSelectionFailure(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	deps.store.(*fakeServerStore).saveServerErr = []error{nil, errors.New("save failed")}
	deps.selector.releaseErr = errors.New("release failed")

	_, resourceTask, err := deps.service().CreateServer(context.Background(), "usr-1", "proj-1", baseRequest())
	if err == nil || !strings.Contains(err.Error(), "save failed") || !strings.Contains(err.Error(), "cleanup:") {
		t.Fatalf("unexpected error: %v", err)
	}
	if resourceTask.ErrorCode != "server_persist_failed" {
		t.Fatalf("unexpected task: %#v", resourceTask)
	}
	if len(deps.selector.releases) != 1 || deps.selector.releases[0].HostID != "host-local" {
		t.Fatalf("expected host release: %#v", deps.selector.releases)
	}
}

func TestCreateServerNetworkErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		portErr   error
		deleteErr error
		wantErr   error
		wantCode  string
	}{
		{name: "network not found", portErr: ports.ErrNetworkNotFound, wantErr: ErrNetworkNotFound, wantCode: "network_not_found"},
		{name: "backend unavailable", portErr: ports.ErrNetworkBackendUnavailable, wantErr: ErrNetworkBackendUnavailable, wantCode: "network_backend_unavailable"},
		{name: "port failure", portErr: errors.New("port failed"), wantErr: nil, wantCode: "port_allocation_failed"},
		{name: "cleanup failure", portErr: errors.New("port failed"), deleteErr: errors.New("delete failed"), wantErr: nil, wantCode: "port_allocation_failed"},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			deps := newDeps()
			deps.networks.errs = []error{nil, tt.portErr}
			if tt.deleteErr != nil {
				deps.networks.deleteErr = []error{tt.deleteErr}
			}
			req := baseRequest()
			req.Networks = []string{"net-1", "net-2"}

			server, resourceTask, err := deps.service().CreateServer(context.Background(), "usr-1", "proj-1", req)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("expected %v, got %v", tt.wantErr, err)
				}
			} else if err == nil {
				t.Fatal("expected error")
			}
			if tt.deleteErr != nil && !strings.Contains(err.Error(), "cleanup:") {
				t.Fatalf("expected cleanup error, got %v", err)
			}
			if resourceTask.ErrorCode != tt.wantCode {
				t.Fatalf("unexpected task: %#v", resourceTask)
			}
			if server.Status != "error" {
				t.Fatalf("expected error status, got %s", server.Status)
			}
			if len(deps.networks.deleted) != 1 || deps.networks.deleted[0] != "port-1" {
				t.Fatalf("expected port cleanup: %#v", deps.networks.deleted)
			}
		})
	}
}

func TestCreateServerSaveAfterPortsFailure(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	deps.store.(*fakeServerStore).saveServerErr = []error{nil, nil, errors.New("save ports failed")}
	_, resourceTask, err := deps.service().CreateServer(context.Background(), "usr-1", "proj-1", baseRequest())
	if err == nil || err.Error() != "save ports failed" {
		t.Fatalf("unexpected error: %v", err)
	}
	if resourceTask.ErrorCode != "server_persist_failed" {
		t.Fatalf("unexpected task: %#v", resourceTask)
	}
	if len(deps.networks.deleted) != 1 {
		t.Fatalf("expected port cleanup: %#v", deps.networks.deleted)
	}
}

func TestCreateServerBuildFailureCleansUp(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	deps.executor.buildErr = errors.New("libvirt failed")
	deps.executor.deleteErr = errors.New("delete failed")
	deps.selector.releaseErr = errors.New("release failed")

	_, resourceTask, err := deps.service().CreateServer(context.Background(), "usr-1", "proj-1", baseRequest())
	if err == nil || !strings.Contains(err.Error(), "libvirt failed") || !strings.Contains(err.Error(), "cleanup:") {
		t.Fatalf("unexpected error: %v", err)
	}
	if resourceTask.ErrorCode != "build_failed" || resourceTask.Status != task.StatusFailed {
		t.Fatalf("unexpected task: %#v", resourceTask)
	}
	if len(deps.executor.deletes) != 1 || len(deps.networks.deleted) != 1 || len(deps.selector.releases) != 1 {
		t.Fatalf("expected full cleanup: deletes=%#v ports=%#v releases=%#v", deps.executor.deletes, deps.networks.deleted, deps.selector.releases)
	}
}

func TestCreateServerIgnoresFinalPersistenceFailures(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	deps.store.(*fakeServerStore).saveServerErr = []error{nil, nil, nil, errors.New("final save failed")}
	deps.store.(*fakeServerStore).saveTaskErr = errors.New("final task save failed")

	server, resourceTask, err := deps.service().CreateServer(context.Background(), "usr-1", "proj-1", baseRequest())
	if err != nil {
		t.Fatalf("CreateServer returned error: %v", err)
	}
	if server.Status != "active" || resourceTask.Status != task.StatusSucceeded {
		t.Fatalf("unexpected result: %#v %#v", server, resourceTask)
	}
}

func TestCreateServerAsyncIdempotentLookup(t *testing.T) {
	t.Parallel()

	t.Run("existing task and server", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		store := deps.store.(*fakeServerStore)
		store.byReq["server.create.async|req-1"] = task.Task{ID: "tsk-1", TargetRef: "srv-1"}
		_ = store.SaveServer(context.Background(), compute.Server{ID: "srv-1", Status: "building"})

		ctx := httpx.WithRequestID(context.Background(), "req-1")
		server, operationID, err := deps.service().CreateServerAsync(ctx, "usr-1", "proj-1", baseRequest())
		if err != nil {
			t.Fatalf("CreateServerAsync returned error: %v", err)
		}
		if server.ID != "srv-1" || operationID != "op_tsk-1" {
			t.Fatalf("unexpected result: %#v %s", server, operationID)
		}
	})

	t.Run("existing task without server", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.store.(*fakeServerStore).byReq["server.create.async|req-1"] = task.Task{ID: "tsk-1", TargetRef: "srv-1"}

		ctx := httpx.WithRequestID(context.Background(), "req-1")
		server, operationID, err := deps.service().CreateServerAsync(ctx, "usr-1", "proj-1", baseRequest())
		if err != nil {
			t.Fatalf("CreateServerAsync returned error: %v", err)
		}
		if server.ID != "" || operationID != "op_tsk-1" {
			t.Fatalf("unexpected result: %#v %s", server, operationID)
		}
	})

	t.Run("server lookup failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		store := deps.store.(*fakeServerStore)
		store.byReq["server.create.async|req-1"] = task.Task{ID: "tsk-1", TargetRef: "srv-1"}
		store.getServerErr = errors.New("lookup failed")

		ctx := httpx.WithRequestID(context.Background(), "req-1")
		_, _, err := deps.service().CreateServerAsync(ctx, "usr-1", "proj-1", baseRequest())
		if err == nil || err.Error() != "lookup failed" {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("request lookup failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.store.(*fakeServerStore).getTaskByReqErr = errors.New("lookup failed")

		ctx := httpx.WithRequestID(context.Background(), "req-1")
		_, _, err := deps.service().CreateServerAsync(ctx, "usr-1", "proj-1", baseRequest())
		if err == nil || err.Error() != "lookup failed" {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestCreateServerAsyncImageAndFlavorErrors(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	deps.images = configurableImageResolver{err: ports.ErrImageNotFound}
	if _, _, err := deps.service().CreateServerAsync(context.Background(), "usr-1", "proj-1", baseRequest()); !errors.Is(err, ErrImageNotFound) {
		t.Fatalf("expected ErrImageNotFound, got %v", err)
	}

	deps = newDeps()
	deps.images = configurableImageResolver{err: errors.New("registry down")}
	if _, _, err := deps.service().CreateServerAsync(context.Background(), "usr-1", "proj-1", baseRequest()); err == nil || err.Error() != "registry down" {
		t.Fatalf("unexpected error: %v", err)
	}

	deps = newDeps()
	req := baseRequest()
	req.Flavor = "gigantic"
	if _, _, err := deps.service().CreateServerAsync(context.Background(), "usr-1", "proj-1", req); !errors.Is(err, ErrUnknownFlavor) {
		t.Fatalf("expected ErrUnknownFlavor, got %v", err)
	}
}

func TestCreateServerAsyncQuota(t *testing.T) {
	t.Parallel()

	t.Run("allocation failure", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		store := &quotaServerStore{fakeServerStore: newFakeServerStore(), quotaCapability: &quotaCapability{allocateErr: ports.ErrQuotaExceeded}}
		deps.store = store
		_, _, err := deps.service().CreateServerAsync(context.Background(), "usr-1", "proj-1", baseRequest())
		if !errors.Is(err, ports.ErrQuotaExceeded) {
			t.Fatalf("expected ErrQuotaExceeded, got %v", err)
		}
		if len(store.releases) != 0 {
			t.Fatalf("unexpected quota release: %#v", store.releases)
		}
	})

	t.Run("failure after allocation releases quota", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		store := &quotaServerStore{fakeServerStore: newFakeServerStore(), quotaCapability: &quotaCapability{}}
		deps.store = store
		deps.selector.selectErrs = []error{errors.New("no hosts")}

		_, _, err := deps.service().CreateServerAsync(context.Background(), "usr-1", "proj-1", baseRequest())
		if err == nil || err.Error() != "no hosts" {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(store.allocations) != 1 || store.allocations[0].vcpus != 1 || store.allocations[0].ramMB != 512 {
			t.Fatalf("unexpected allocation: %#v", store.allocations)
		}
		if len(store.releases) != 1 || store.releases[0].projectID != "proj-1" {
			t.Fatalf("unexpected release: %#v", store.releases)
		}
	})

	t.Run("success commits quota", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		store := &quotaServerStore{fakeServerStore: newFakeServerStore(), quotaCapability: &quotaCapability{}}
		deps.store = store

		if _, _, err := deps.service().CreateServerAsync(context.Background(), "usr-1", "proj-1", baseRequest()); err != nil {
			t.Fatalf("CreateServerAsync returned error: %v", err)
		}
		if len(store.allocations) != 1 || len(store.releases) != 0 {
			t.Fatalf("unexpected quota calls: allocations=%#v releases=%#v", store.allocations, store.releases)
		}
	})
}

func TestCreateServerAsyncClaimErrors(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	deps.store.(*fakeServerStore).createTaskErr = errors.New("claim failed")
	if _, _, err := deps.service().CreateServerAsync(context.Background(), "usr-1", "proj-1", baseRequest()); err == nil || err.Error() != "claim failed" {
		t.Fatalf("unexpected error: %v", err)
	}

	deps = newDeps()
	store := deps.store.(*fakeServerStore)
	store.createTaskExists = true
	store.existingTask = task.Task{ID: "tsk-1", TargetRef: "srv-1"}
	if _, operationID, err := deps.service().CreateServerAsync(context.Background(), "usr-1", "proj-1", baseRequest()); err != nil || operationID != "op_tsk-1" {
		t.Fatalf("unexpected result: %s %v", operationID, err)
	}

	deps = newDeps()
	store = deps.store.(*fakeServerStore)
	store.createTaskExists = true
	store.existingTask = task.Task{ID: "tsk-1", TargetRef: "srv-1"}
	store.getServerErr = errors.New("lookup failed")
	if _, _, err := deps.service().CreateServerAsync(context.Background(), "usr-1", "proj-1", baseRequest()); err == nil || err.Error() != "lookup failed" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCreateServerAsyncPersistenceErrors(t *testing.T) {
	t.Parallel()

	t.Run("initial save", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.store.(*fakeServerStore).saveServerErr = []error{errors.New("save failed")}
		if _, _, err := deps.service().CreateServerAsync(context.Background(), "usr-1", "proj-1", baseRequest()); err == nil || err.Error() != "save failed" {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("save after selection", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.store.(*fakeServerStore).saveServerErr = []error{nil, errors.New("save failed")}
		server, _, err := deps.service().CreateServerAsync(context.Background(), "usr-1", "proj-1", baseRequest())
		if err == nil || err.Error() != "save failed" {
			t.Fatalf("unexpected error: %v", err)
		}
		if server.Status != "error" {
			t.Fatalf("unexpected server: %#v", server)
		}
	})

	t.Run("save after ports", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.store.(*fakeServerStore).saveServerErr = []error{nil, nil, errors.New("save failed")}
		_, _, err := deps.service().CreateServerAsync(context.Background(), "usr-1", "proj-1", baseRequest())
		if err == nil || err.Error() != "save failed" {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestCreateServerAsyncSelectionErrors(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	deps.selector.selectErrs = []error{placementclient.ErrNoValidHost}
	server, operationID, err := deps.service().CreateServerAsync(context.Background(), "usr-1", "proj-1", baseRequest())
	if !errors.Is(err, ErrNoValidHost) || operationID != "" {
		t.Fatalf("unexpected result: %v %s", err, operationID)
	}
	if server.Status != "error" {
		t.Fatalf("unexpected server: %#v", server)
	}

	deps = newDeps()
	deps.selector.selectErrs = []error{errors.New("placement down")}
	if _, _, err := deps.service().CreateServerAsync(context.Background(), "usr-1", "proj-1", baseRequest()); err == nil || err.Error() != "placement down" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCreateServerAsyncNetworkErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		portErr error
		wantErr error
	}{
		{name: "not found", portErr: ports.ErrNetworkNotFound, wantErr: ErrNetworkNotFound},
		{name: "backend unavailable", portErr: ports.ErrNetworkBackendUnavailable, wantErr: ErrNetworkBackendUnavailable},
		{name: "port failure", portErr: errors.New("port failed")},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			deps := newDeps()
			deps.networks.errs = []error{nil, tt.portErr}
			req := baseRequest()
			req.Networks = []string{"net-1", "net-2"}

			_, _, err := deps.service().CreateServerAsync(context.Background(), "usr-1", "proj-1", req)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("expected %v, got %v", tt.wantErr, err)
				}
			} else if err == nil || err.Error() != "port failed" {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestCreateServerAsyncOperationErrors(t *testing.T) {
	t.Parallel()

	t.Run("create operation", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.op.createErr = errors.New("operation service down")
		server, _, err := deps.service().CreateServerAsync(context.Background(), "usr-1", "proj-1", baseRequest())
		if err == nil || err.Error() != "operation service down" {
			t.Fatalf("unexpected error: %v", err)
		}
		if server.Status != "error" {
			t.Fatalf("unexpected server: %#v", server)
		}
	})

	t.Run("transition", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.op.transitionErrs = []error{errors.New("transition failed")}
		_, _, err := deps.service().CreateServerAsync(context.Background(), "usr-1", "proj-1", baseRequest())
		if err == nil || err.Error() != "transition failed" {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(deps.op.transitions) != 2 || deps.op.transitions[0] != "VALIDATING" || deps.op.transitions[1] != "FAILED" {
			t.Fatalf("unexpected transitions: %#v", deps.op.transitions)
		}
	})

	t.Run("publish create", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.cmd.createErr = errors.New("publish failed")
		_, _, err := deps.service().CreateServerAsync(context.Background(), "usr-1", "proj-1", baseRequest())
		if err == nil || err.Error() != "publish failed" {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(deps.op.fails) != 1 || deps.op.fails[0] != "publish failed" {
			t.Fatalf("expected failure transition: %#v", deps.op.fails)
		}
	})

	t.Run("publish desired state", func(t *testing.T) {
		t.Parallel()
		deps := newDeps()
		deps.cmd.desiredErr = errors.New("desired state failed")
		_, _, err := deps.service().CreateServerAsync(context.Background(), "usr-1", "proj-1", baseRequest())
		if err == nil || err.Error() != "desired state failed" {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(deps.op.fails) != 1 || deps.op.fails[0] != "desired state failed" {
			t.Fatalf("expected failure transition: %#v", deps.op.fails)
		}
	})
}

func TestCreateServerAsyncSuccess(t *testing.T) {
	t.Parallel()

	deps := newDeps()
	deps.networks.results = []networkkit.Port{{
		ID:         "port-1",
		MACAddress: "fa:16:3e:00:00:01",
		FixedIPs:   []networkkit.FixedIP{{IPAddress: "10.0.0.5"}},
	}}
	deps.images = configurableImageResolver{img: image.Image{
		ID:             "img-1",
		Path:           "/images/img-1.qcow2",
		ChecksumSHA256: "abc",
		SizeBytes:      1024,
		MinDiskGB:      1,
	}}

	server, operationID, err := deps.service().CreateServerAsync(context.Background(), "usr-1", "proj-1", baseRequest())
	if err != nil {
		t.Fatalf("CreateServerAsync returned error: %v", err)
	}
	if operationID != "op-1" || server.Status != "building" || server.TaskID == "" {
		t.Fatalf("unexpected result: %#v %s", server, operationID)
	}
	if len(deps.op.transitions) != 5 || deps.op.transitions[4] != "SPAWNING" {
		t.Fatalf("unexpected transitions: %#v", deps.op.transitions)
	}
	if deps.cmd.creates != 1 {
		t.Fatal("expected instance create command")
	}
	payload := deps.cmd.lastBuild
	if payload.InstanceID != server.ID || payload.Image == nil || payload.Image.ChecksumSHA256 != "abc" || payload.Image.SizeBytes != 1024 {
		t.Fatalf("unexpected build payload: %#v", payload)
	}
	if len(payload.Ports) != 1 || payload.Ports[0].IPAddress != "10.0.0.5" || payload.Ports[0].MACAddress != "fa:16:3e:00:00:01" {
		t.Fatalf("unexpected port payload: %#v", payload.Ports)
	}
	if deps.cmd.desireds != 1 || deps.cmd.lastDesired == nil || deps.cmd.lastDesired.DesiredState != "Running" || deps.cmd.lastDesired.Generation == 0 {
		t.Fatalf("unexpected desired state: %#v", deps.cmd.lastDesired)
	}
}
