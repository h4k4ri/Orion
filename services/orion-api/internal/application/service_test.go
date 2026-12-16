package application

import (
	"context"
	"errors"
	"testing"

	"github.com/horizon/orion/libs/go/kit/authn"
	"github.com/horizon/orion/libs/go/kit/compute"
	"github.com/horizon/orion/libs/go/kit/task"
	volumekit "github.com/horizon/orion/libs/go/kit/volume"
	"github.com/horizon/orion/services/orion-api/internal/domain"
	"github.com/horizon/orion/services/orion-api/internal/ports"
)

const testProjectID = "proj-1"

type fakeCompute struct {
	createServerAsync func(ctx context.Context, actor authn.Actor, req compute.CreateServerRequest) (compute.CreateServerResponseAsync, error)
	createServer      func(ctx context.Context, actor authn.Actor, req compute.CreateServerRequest) (compute.Server, task.Task, error)
	listServers       func(ctx context.Context, actor authn.Actor) ([]compute.Server, error)
	getServer         func(ctx context.Context, actor authn.Actor, serverID string) (compute.Server, error)
	deleteServer      func(ctx context.Context, actor authn.Actor, serverID string) (task.Task, error)
	attachVolume      func(ctx context.Context, actor authn.Actor, serverID, volumeID string) (compute.Server, task.Task, error)
	detachVolume      func(ctx context.Context, actor authn.Actor, serverID, volumeID string) (compute.Server, task.Task, error)
	getTask           func(ctx context.Context, actor authn.Actor, taskID string) (task.Task, error)
}

func (f *fakeCompute) CreateServerAsync(ctx context.Context, actor authn.Actor, req compute.CreateServerRequest) (compute.CreateServerResponseAsync, error) {
	return f.createServerAsync(ctx, actor, req)
}

func (f *fakeCompute) CreateServer(ctx context.Context, actor authn.Actor, req compute.CreateServerRequest) (compute.Server, task.Task, error) {
	return f.createServer(ctx, actor, req)
}

func (f *fakeCompute) ListServers(ctx context.Context, actor authn.Actor) ([]compute.Server, error) {
	return f.listServers(ctx, actor)
}

func (f *fakeCompute) GetServer(ctx context.Context, actor authn.Actor, serverID string) (compute.Server, error) {
	return f.getServer(ctx, actor, serverID)
}

func (f *fakeCompute) DeleteServer(ctx context.Context, actor authn.Actor, serverID string) (task.Task, error) {
	return f.deleteServer(ctx, actor, serverID)
}

func (f *fakeCompute) AttachVolume(ctx context.Context, actor authn.Actor, serverID, volumeID string) (compute.Server, task.Task, error) {
	return f.attachVolume(ctx, actor, serverID, volumeID)
}

func (f *fakeCompute) DetachVolume(ctx context.Context, actor authn.Actor, serverID, volumeID string) (compute.Server, task.Task, error) {
	return f.detachVolume(ctx, actor, serverID, volumeID)
}

func (f *fakeCompute) GetTask(ctx context.Context, actor authn.Actor, taskID string) (task.Task, error) {
	return f.getTask(ctx, actor, taskID)
}

type fakeVolume struct {
	createVolume func(ctx context.Context, actor authn.Actor, req volumekit.CreateVolumeRequest) (volumekit.Volume, error)
	listVolumes  func(ctx context.Context, actor authn.Actor) ([]volumekit.Volume, error)
	getVolume    func(ctx context.Context, actor authn.Actor, volumeID string) (volumekit.Volume, error)
	deleteVolume func(ctx context.Context, actor authn.Actor, volumeID string) error
}

func (f *fakeVolume) CreateVolume(ctx context.Context, actor authn.Actor, req volumekit.CreateVolumeRequest) (volumekit.Volume, error) {
	return f.createVolume(ctx, actor, req)
}

func (f *fakeVolume) ListVolumes(ctx context.Context, actor authn.Actor) ([]volumekit.Volume, error) {
	return f.listVolumes(ctx, actor)
}

func (f *fakeVolume) GetVolume(ctx context.Context, actor authn.Actor, volumeID string) (volumekit.Volume, error) {
	return f.getVolume(ctx, actor, volumeID)
}

func (f *fakeVolume) DeleteVolume(ctx context.Context, actor authn.Actor, volumeID string) error {
	return f.deleteVolume(ctx, actor, volumeID)
}

type fakeOperation struct {
	get func(ctx context.Context, operationID string) (domain.Operation, error)
}

func (f fakeOperation) GetOperation(ctx context.Context, operationID string) (domain.Operation, error) {
	return f.get(ctx, operationID)
}

func projectActor() authn.Actor {
	return authn.Actor{
		UserID: "user-1",
		Roles:  []authn.Role{authn.RoleMember},
		Scope:  authn.Scope{Type: authn.ScopeTypeProject, ProjectID: testProjectID},
	}
}

func systemActor() authn.Actor {
	return authn.Actor{
		UserID: "admin-1",
		Roles:  []authn.Role{authn.RoleAdmin},
		Scope:  authn.Scope{Type: authn.ScopeTypeSystem},
	}
}

func newTestService(computeClient ports.ComputeClient, volumeClient ports.VolumeClient, operationClient ports.OperationClient) *Service {
	return NewService(computeClient, volumeClient, operationClient)
}

func TestCreateServerAsyncAuthorization(t *testing.T) {
	service := newTestService(&fakeCompute{}, &fakeVolume{}, fakeOperation{})

	reader := projectActor()
	reader.Roles = []authn.Role{authn.RoleReader}
	if _, err := service.CreateServerAsync(context.Background(), reader, compute.CreateServerRequest{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("reader role: got %v, want ErrForbidden", err)
	}

	if _, err := service.CreateServerAsync(context.Background(), systemActor(), compute.CreateServerRequest{}); !errors.Is(err, ErrProjectScopeRequired) {
		t.Fatalf("system scope: got %v, want ErrProjectScopeRequired", err)
	}
}

func TestCreateServerAsyncMapsComputeErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want error
	}{
		{"network backend", ports.ErrNetworkBackendUnavailable, ErrNetworkBackendUnavailable},
		{"network missing", ports.ErrNetworkNotFound, ErrNetworkNotFound},
		{"image missing", ports.ErrImageNotFound, ErrImageNotFound},
		{"flavor", ports.ErrUnknownFlavor, ErrUnknownFlavor},
		{"host", ports.ErrNoValidHost, ErrNoValidHost},
		{"quota", ports.ErrQuotaExceeded, ErrQuotaExceeded},
	}
	unexpected := errors.New("compute exploded")
	cases = append(cases, struct {
		name string
		err  error
		want error
	}{"passthrough", unexpected, unexpected})

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			service := newTestService(&fakeCompute{
				createServerAsync: func(context.Context, authn.Actor, compute.CreateServerRequest) (compute.CreateServerResponseAsync, error) {
					return compute.CreateServerResponseAsync{}, tc.err
				},
			}, &fakeVolume{}, fakeOperation{})
			if _, err := service.CreateServerAsync(context.Background(), projectActor(), compute.CreateServerRequest{}); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestCreateServerAsyncAcceptsProjectAdmin(t *testing.T) {
	var gotActor authn.Actor
	service := newTestService(&fakeCompute{
		createServerAsync: func(_ context.Context, actor authn.Actor, _ compute.CreateServerRequest) (compute.CreateServerResponseAsync, error) {
			gotActor = actor
			return compute.CreateServerResponseAsync{ServerID: "srv-1", OperationID: "op-1", Status: "BUILD"}, nil
		},
	}, &fakeVolume{}, fakeOperation{})

	actor := projectActor()
	actor.Roles = []authn.Role{authn.RoleAdmin}
	response, err := service.CreateServerAsync(context.Background(), actor, compute.CreateServerRequest{Name: "web"})
	if err != nil {
		t.Fatalf("CreateServerAsync: %v", err)
	}
	if response.ServerID != "srv-1" || response.OperationID != "op-1" || response.Status != "BUILD" {
		t.Fatalf("unexpected response: %+v", response)
	}
	if gotActor.UserID != actor.UserID {
		t.Fatalf("actor not forwarded: %+v", gotActor)
	}
}

func TestGetOperationAuthorization(t *testing.T) {
	service := newTestService(&fakeCompute{}, &fakeVolume{}, fakeOperation{
		get: func(context.Context, string) (domain.Operation, error) {
			return domain.Operation{ID: "op-1", ProjectID: testProjectID}, nil
		},
	})

	anonymous := authn.Actor{UserID: "u", Roles: []authn.Role{authn.RoleAdmin}}
	if _, err := service.GetOperation(context.Background(), anonymous, "op-1"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unscoped actor: got %v, want ErrForbidden", err)
	}

	foreign := projectActor()
	foreign.Scope.ProjectID = "proj-2"
	if _, err := service.GetOperation(context.Background(), foreign, "op-1"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("foreign project: got %v, want ErrForbidden", err)
	}

	operation, err := service.GetOperation(context.Background(), systemActor(), "op-1")
	if err != nil {
		t.Fatalf("system scope: %v", err)
	}
	if operation.ID != "op-1" {
		t.Fatalf("unexpected operation: %+v", operation)
	}
}

func TestGetOperationPropagatesClientError(t *testing.T) {
	backend := errors.New("operation store down")
	service := newTestService(&fakeCompute{}, &fakeVolume{}, fakeOperation{
		get: func(context.Context, string) (domain.Operation, error) { return domain.Operation{}, backend },
	})
	if _, err := service.GetOperation(context.Background(), projectActor(), "op-1"); !errors.Is(err, backend) {
		t.Fatalf("got %v, want backend error", err)
	}
}

func TestCreateServerErrorMapping(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want error
	}{
		{"network backend", ports.ErrNetworkBackendUnavailable, ErrNetworkBackendUnavailable},
		{"network missing", ports.ErrNetworkNotFound, ErrNetworkNotFound},
		{"image missing", ports.ErrImageNotFound, ErrImageNotFound},
		{"flavor", ports.ErrUnknownFlavor, ErrUnknownFlavor},
		{"host", ports.ErrNoValidHost, ErrNoValidHost},
	}
	passthrough := errors.New("compute failed")
	cases = append(cases, struct {
		name string
		err  error
		want error
	}{"passthrough", passthrough, passthrough})

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			service := newTestService(&fakeCompute{
				createServer: func(context.Context, authn.Actor, compute.CreateServerRequest) (compute.Server, task.Task, error) {
					return compute.Server{}, task.Task{}, tc.err
				},
			}, &fakeVolume{}, fakeOperation{})
			if _, _, err := service.CreateServer(context.Background(), projectActor(), compute.CreateServerRequest{}); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestCreateServerAuthorizationAndSuccess(t *testing.T) {
	service := newTestService(&fakeCompute{
		createServer: func(context.Context, authn.Actor, compute.CreateServerRequest) (compute.Server, task.Task, error) {
			return compute.Server{ID: "srv-1", ProjectID: testProjectID}, task.Task{ID: "task-1"}, nil
		},
	}, &fakeVolume{}, fakeOperation{})

	if _, _, err := service.CreateServer(context.Background(), systemActor(), compute.CreateServerRequest{}); !errors.Is(err, ErrProjectScopeRequired) {
		t.Fatalf("system scope: got %v, want ErrProjectScopeRequired", err)
	}
	reader := projectActor()
	reader.Roles = []authn.Role{authn.RoleReader}
	if _, _, err := service.CreateServer(context.Background(), reader, compute.CreateServerRequest{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("reader role: got %v, want ErrForbidden", err)
	}

	server, resourceTask, err := service.CreateServer(context.Background(), projectActor(), compute.CreateServerRequest{Name: "web"})
	if err != nil {
		t.Fatalf("CreateServer: %v", err)
	}
	if server.ID != "srv-1" || resourceTask.ID != "task-1" {
		t.Fatalf("unexpected result: %+v %+v", server, resourceTask)
	}
}

func TestListServersScopeFiltering(t *testing.T) {
	servers := []compute.Server{
		{ID: "srv-1", ProjectID: testProjectID},
		{ID: "srv-2", ProjectID: "proj-2"},
	}
	service := newTestService(&fakeCompute{
		listServers: func(context.Context, authn.Actor) ([]compute.Server, error) { return servers, nil },
	}, &fakeVolume{}, fakeOperation{})

	filtered, err := service.ListServers(context.Background(), projectActor())
	if err != nil {
		t.Fatalf("ListServers project: %v", err)
	}
	if len(filtered) != 1 || filtered[0].ID != "srv-1" {
		t.Fatalf("project filter: got %+v", filtered)
	}

	all, err := service.ListServers(context.Background(), systemActor())
	if err != nil {
		t.Fatalf("ListServers system: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("system listing: got %d entries, want 2", len(all))
	}

	anonymous := authn.Actor{UserID: "u", Roles: []authn.Role{authn.RoleAdmin}}
	if _, err := service.ListServers(context.Background(), anonymous); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unscoped actor: got %v, want ErrForbidden", err)
	}

	backend := errors.New("compute down")
	failing := newTestService(&fakeCompute{
		listServers: func(context.Context, authn.Actor) ([]compute.Server, error) { return nil, backend },
	}, &fakeVolume{}, fakeOperation{})
	if _, err := failing.ListServers(context.Background(), projectActor()); !errors.Is(err, backend) {
		t.Fatalf("compute error: got %v, want backend error", err)
	}
}

func TestGetServerAuthorizationAndMapping(t *testing.T) {
	service := newTestService(&fakeCompute{
		getServer: func(_ context.Context, _ authn.Actor, serverID string) (compute.Server, error) {
			switch serverID {
			case "missing":
				return compute.Server{}, ports.ErrServerNotFound
			case "boom":
				return compute.Server{}, errors.New("dial failed")
			case "foreign":
				return compute.Server{ID: serverID, ProjectID: "proj-2"}, nil
			default:
				return compute.Server{ID: serverID, ProjectID: testProjectID}, nil
			}
		},
	}, &fakeVolume{}, fakeOperation{})

	if _, err := service.GetServer(context.Background(), projectActor(), "missing"); !errors.Is(err, ErrServerNotFound) {
		t.Fatalf("missing server: got %v, want ErrServerNotFound", err)
	}
	if _, err := service.GetServer(context.Background(), projectActor(), "boom"); err == nil || errors.Is(err, ErrServerNotFound) {
		t.Fatalf("backend error: got %v, want raw error", err)
	}
	if _, err := service.GetServer(context.Background(), projectActor(), "foreign"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("foreign server: got %v, want ErrForbidden", err)
	}
	server, err := service.GetServer(context.Background(), projectActor(), "srv-1")
	if err != nil {
		t.Fatalf("GetServer: %v", err)
	}
	if server.ID != "srv-1" {
		t.Fatalf("unexpected server: %+v", server)
	}
	if _, err := service.GetServer(context.Background(), systemActor(), "foreign"); err != nil {
		t.Fatalf("system scope must not filter: %v", err)
	}
	anonymous := authn.Actor{UserID: "u", Roles: []authn.Role{authn.RoleAdmin}}
	if _, err := service.GetServer(context.Background(), anonymous, "srv-1"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unscoped actor: got %v, want ErrForbidden", err)
	}
}

func TestGetTaskMapping(t *testing.T) {
	service := newTestService(&fakeCompute{
		getTask: func(_ context.Context, _ authn.Actor, taskID string) (task.Task, error) {
			switch taskID {
			case "missing":
				return task.Task{}, ports.ErrTaskNotFound
			case "boom":
				return task.Task{}, errors.New("dial failed")
			default:
				return task.Task{ID: taskID, Status: task.StatusRunning}, nil
			}
		},
	}, &fakeVolume{}, fakeOperation{})

	if _, err := service.GetTask(context.Background(), projectActor(), "missing"); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("missing task: got %v, want ErrTaskNotFound", err)
	}
	if _, err := service.GetTask(context.Background(), projectActor(), "boom"); err == nil || errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("backend error: got %v, want raw error", err)
	}
	resourceTask, err := service.GetTask(context.Background(), projectActor(), "task-1")
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if resourceTask.ID != "task-1" || resourceTask.Status != task.StatusRunning {
		t.Fatalf("unexpected task: %+v", resourceTask)
	}
	anonymous := authn.Actor{UserID: "u", Roles: []authn.Role{authn.RoleAdmin}}
	if _, err := service.GetTask(context.Background(), anonymous, "task-1"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unscoped actor: got %v, want ErrForbidden", err)
	}
}

func TestDeleteServer(t *testing.T) {
	backend := errors.New("delete failed")
	service := newTestService(&fakeCompute{
		getServer: func(_ context.Context, _ authn.Actor, serverID string) (compute.Server, error) {
			if serverID == "missing" {
				return compute.Server{}, ports.ErrServerNotFound
			}
			return compute.Server{ID: serverID, ProjectID: testProjectID}, nil
		},
		deleteServer: func(_ context.Context, _ authn.Actor, serverID string) (task.Task, error) {
			switch serverID {
			case "gone":
				return task.Task{}, ports.ErrServerNotFound
			case "boom":
				return task.Task{}, backend
			default:
				return task.Task{ID: "task-del"}, nil
			}
		},
	}, &fakeVolume{}, fakeOperation{})

	if _, err := service.DeleteServer(context.Background(), projectActor(), "missing"); !errors.Is(err, ErrServerNotFound) {
		t.Fatalf("missing server: got %v, want ErrServerNotFound", err)
	}
	if _, err := service.DeleteServer(context.Background(), projectActor(), "gone"); !errors.Is(err, ErrServerNotFound) {
		t.Fatalf("delete race: got %v, want ErrServerNotFound", err)
	}
	if _, err := service.DeleteServer(context.Background(), projectActor(), "boom"); !errors.Is(err, backend) {
		t.Fatalf("delete failure: got %v, want backend error", err)
	}
	resourceTask, err := service.DeleteServer(context.Background(), projectActor(), "srv-1")
	if err != nil {
		t.Fatalf("DeleteServer: %v", err)
	}
	if resourceTask.ID != "task-del" {
		t.Fatalf("unexpected task: %+v", resourceTask)
	}
}

func attachFixture() (*Service, *fakeCompute, *fakeVolume) {
	computeClient := &fakeCompute{
		getServer: func(_ context.Context, _ authn.Actor, serverID string) (compute.Server, error) {
			switch serverID {
			case "missing":
				return compute.Server{}, ports.ErrServerNotFound
			case "cell-b":
				return compute.Server{ID: serverID, ProjectID: testProjectID, CellID: "cell-b"}, nil
			case "attached":
				return compute.Server{ID: serverID, ProjectID: testProjectID, CellID: "cell-a", VolumeIDs: []string{"vol-1", "vol-boom"}}, nil
			default:
				return compute.Server{ID: serverID, ProjectID: testProjectID, CellID: "cell-a"}, nil
			}
		},
		attachVolume: func(_ context.Context, _ authn.Actor, serverID, volumeID string) (compute.Server, task.Task, error) {
			if volumeID == "vol-in-use" {
				return compute.Server{}, task.Task{}, ports.ErrVolumeInUse
			}
			if volumeID == "vol-boom" {
				return compute.Server{}, task.Task{}, errors.New("attach failed")
			}
			return compute.Server{ID: serverID, VolumeIDs: []string{volumeID}}, task.Task{ID: "task-attach"}, nil
		},
		detachVolume: func(_ context.Context, _ authn.Actor, serverID, volumeID string) (compute.Server, task.Task, error) {
			if volumeID == "vol-not-attached" {
				return compute.Server{}, task.Task{}, ports.ErrVolumeNotAttached
			}
			if volumeID == "vol-boom" {
				return compute.Server{}, task.Task{}, errors.New("detach failed")
			}
			return compute.Server{ID: serverID}, task.Task{ID: "task-detach"}, nil
		},
	}
	volumeClient := &fakeVolume{
		getVolume: func(_ context.Context, _ authn.Actor, volumeID string) (volumekit.Volume, error) {
			switch volumeID {
			case "missing":
				return volumekit.Volume{}, ports.ErrVolumeNotFound
			case "vol-cell-b":
				return volumekit.Volume{ID: volumeID, ProjectID: testProjectID, CellID: "cell-b"}, nil
			default:
				return volumekit.Volume{ID: volumeID, ProjectID: testProjectID, CellID: "cell-a"}, nil
			}
		},
	}
	return newTestService(computeClient, volumeClient, fakeOperation{}), computeClient, volumeClient
}

func TestAttachVolume(t *testing.T) {
	service, _, _ := attachFixture()

	if _, _, err := service.AttachVolume(context.Background(), systemActor(), "srv-1", "vol-1"); !errors.Is(err, ErrProjectScopeRequired) {
		t.Fatalf("system scope: got %v, want ErrProjectScopeRequired", err)
	}
	reader := projectActor()
	reader.Roles = []authn.Role{authn.RoleReader}
	if _, _, err := service.AttachVolume(context.Background(), reader, "srv-1", "vol-1"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("reader role: got %v, want ErrForbidden", err)
	}
	if _, _, err := service.AttachVolume(context.Background(), projectActor(), "missing", "vol-1"); !errors.Is(err, ErrServerNotFound) {
		t.Fatalf("missing server: got %v, want ErrServerNotFound", err)
	}
	if _, _, err := service.AttachVolume(context.Background(), projectActor(), "srv-1", "missing"); !errors.Is(err, ErrVolumeNotFound) {
		t.Fatalf("missing volume: got %v, want ErrVolumeNotFound", err)
	}
	if _, _, err := service.AttachVolume(context.Background(), projectActor(), "srv-1", "vol-cell-b"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("cross-cell attach: got %v, want ErrForbidden", err)
	}
	if _, _, err := service.AttachVolume(context.Background(), projectActor(), "srv-1", "vol-in-use"); !errors.Is(err, ErrVolumeInUse) {
		t.Fatalf("volume in use: got %v, want ErrVolumeInUse", err)
	}
	if _, _, err := service.AttachVolume(context.Background(), projectActor(), "srv-1", "vol-boom"); err == nil || errors.Is(err, ErrVolumeInUse) {
		t.Fatalf("attach failure: got %v, want raw error", err)
	}

	server, resourceTask, err := service.AttachVolume(context.Background(), projectActor(), "srv-1", "vol-1")
	if err != nil {
		t.Fatalf("AttachVolume: %v", err)
	}
	if resourceTask.ID != "task-attach" || len(server.VolumeIDs) != 1 || server.VolumeIDs[0] != "vol-1" {
		t.Fatalf("unexpected attach result: %+v %+v", server, resourceTask)
	}
}

func TestDetachVolume(t *testing.T) {
	service, _, _ := attachFixture()

	if _, _, err := service.DetachVolume(context.Background(), systemActor(), "srv-1", "vol-1"); !errors.Is(err, ErrProjectScopeRequired) {
		t.Fatalf("system scope: got %v, want ErrProjectScopeRequired", err)
	}
	reader := projectActor()
	reader.Roles = []authn.Role{authn.RoleReader}
	if _, _, err := service.DetachVolume(context.Background(), reader, "srv-1", "vol-1"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("reader role: got %v, want ErrForbidden", err)
	}
	if _, _, err := service.DetachVolume(context.Background(), projectActor(), "missing", "vol-1"); !errors.Is(err, ErrServerNotFound) {
		t.Fatalf("missing server: got %v, want ErrServerNotFound", err)
	}
	if _, _, err := service.DetachVolume(context.Background(), projectActor(), "srv-1", "vol-1"); !errors.Is(err, ports.ErrVolumeNotAttached) {
		t.Fatalf("volume not attached: got %v, want ErrVolumeNotAttached", err)
	}
	if _, _, err := service.DetachVolume(context.Background(), projectActor(), "attached", "vol-not-attached"); !errors.Is(err, ports.ErrVolumeNotAttached) {
		t.Fatalf("detach unlisted volume: got %v, want ErrVolumeNotAttached", err)
	}
	if _, _, err := service.DetachVolume(context.Background(), projectActor(), "attached", "vol-boom"); err == nil || errors.Is(err, ports.ErrVolumeNotAttached) {
		t.Fatalf("detach failure: got %v, want raw error", err)
	}

	_, resourceTask, err := service.DetachVolume(context.Background(), projectActor(), "attached", "vol-1")
	if err != nil {
		t.Fatalf("DetachVolume: %v", err)
	}
	if resourceTask.ID != "task-detach" {
		t.Fatalf("unexpected task: %+v", resourceTask)
	}
}

func TestCreateVolume(t *testing.T) {
	var gotRequest volumekit.CreateVolumeRequest
	service := newTestService(&fakeCompute{}, &fakeVolume{
		createVolume: func(_ context.Context, _ authn.Actor, req volumekit.CreateVolumeRequest) (volumekit.Volume, error) {
			gotRequest = req
			if req.Name == "in-use" {
				return volumekit.Volume{}, ports.ErrVolumeInUse
			}
			if req.Name == "boom" {
				return volumekit.Volume{}, errors.New("volume backend failed")
			}
			return volumekit.Volume{ID: "vol-1", ProjectID: req.ProjectID}, nil
		},
	}, fakeOperation{})

	if _, err := service.CreateVolume(context.Background(), systemActor(), volumekit.CreateVolumeRequest{}); !errors.Is(err, ErrProjectScopeRequired) {
		t.Fatalf("system scope: got %v, want ErrProjectScopeRequired", err)
	}
	reader := projectActor()
	reader.Roles = []authn.Role{authn.RoleReader}
	if _, err := service.CreateVolume(context.Background(), reader, volumekit.CreateVolumeRequest{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("reader role: got %v, want ErrForbidden", err)
	}
	if _, err := service.CreateVolume(context.Background(), projectActor(), volumekit.CreateVolumeRequest{Name: "in-use"}); !errors.Is(err, ErrVolumeInUse) {
		t.Fatalf("volume in use: got %v, want ErrVolumeInUse", err)
	}
	if _, err := service.CreateVolume(context.Background(), projectActor(), volumekit.CreateVolumeRequest{Name: "boom"}); err == nil || errors.Is(err, ErrVolumeInUse) {
		t.Fatalf("create failure: got %v, want raw error", err)
	}

	volume, err := service.CreateVolume(context.Background(), projectActor(), volumekit.CreateVolumeRequest{Name: "data", SizeGB: 10})
	if err != nil {
		t.Fatalf("CreateVolume: %v", err)
	}
	if volume.ID != "vol-1" {
		t.Fatalf("unexpected volume: %+v", volume)
	}
	if gotRequest.ProjectID != testProjectID {
		t.Fatalf("project not derived from the token: %+v", gotRequest)
	}
}

func TestListVolumes(t *testing.T) {
	volumes := []volumekit.Volume{
		{ID: "vol-1", ProjectID: testProjectID},
		{ID: "vol-2", ProjectID: "proj-2"},
	}
	service := newTestService(&fakeCompute{}, &fakeVolume{
		listVolumes: func(context.Context, authn.Actor) ([]volumekit.Volume, error) { return volumes, nil },
	}, fakeOperation{})

	filtered, err := service.ListVolumes(context.Background(), projectActor())
	if err != nil {
		t.Fatalf("ListVolumes project: %v", err)
	}
	if len(filtered) != 1 || filtered[0].ID != "vol-1" {
		t.Fatalf("project filter: got %+v", filtered)
	}

	all, err := service.ListVolumes(context.Background(), systemActor())
	if err != nil {
		t.Fatalf("ListVolumes system: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("system listing: got %d entries, want 2", len(all))
	}

	anonymous := authn.Actor{UserID: "u", Roles: []authn.Role{authn.RoleAdmin}}
	if _, err := service.ListVolumes(context.Background(), anonymous); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unscoped actor: got %v, want ErrForbidden", err)
	}

	backend := errors.New("volume backend down")
	failing := newTestService(&fakeCompute{}, &fakeVolume{
		listVolumes: func(context.Context, authn.Actor) ([]volumekit.Volume, error) {
			return nil, ports.ErrVolumeBackendUnavailable
		},
	}, fakeOperation{})
	if _, err := failing.ListVolumes(context.Background(), projectActor()); !errors.Is(err, ErrVolumeBackendUnavailable) {
		t.Fatalf("backend error: got %v, want ErrVolumeBackendUnavailable", err)
	}
	raw := newTestService(&fakeCompute{}, &fakeVolume{
		listVolumes: func(context.Context, authn.Actor) ([]volumekit.Volume, error) { return nil, backend },
	}, fakeOperation{})
	if _, err := raw.ListVolumes(context.Background(), projectActor()); !errors.Is(err, backend) {
		t.Fatalf("raw error: got %v, want backend error", err)
	}
}

func TestGetVolume(t *testing.T) {
	service := newTestService(&fakeCompute{}, &fakeVolume{
		getVolume: func(_ context.Context, _ authn.Actor, volumeID string) (volumekit.Volume, error) {
			switch volumeID {
			case "missing":
				return volumekit.Volume{}, ports.ErrVolumeNotFound
			case "boom":
				return volumekit.Volume{}, errors.New("dial failed")
			case "foreign":
				return volumekit.Volume{ID: volumeID, ProjectID: "proj-2"}, nil
			default:
				return volumekit.Volume{ID: volumeID, ProjectID: testProjectID}, nil
			}
		},
	}, fakeOperation{})

	if _, err := service.GetVolume(context.Background(), projectActor(), "missing"); !errors.Is(err, ErrVolumeNotFound) {
		t.Fatalf("missing volume: got %v, want ErrVolumeNotFound", err)
	}
	if _, err := service.GetVolume(context.Background(), projectActor(), "boom"); err == nil || errors.Is(err, ErrVolumeNotFound) {
		t.Fatalf("backend error: got %v, want raw error", err)
	}
	if _, err := service.GetVolume(context.Background(), projectActor(), "foreign"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("foreign volume: got %v, want ErrForbidden", err)
	}
	volume, err := service.GetVolume(context.Background(), projectActor(), "vol-1")
	if err != nil {
		t.Fatalf("GetVolume: %v", err)
	}
	if volume.ID != "vol-1" {
		t.Fatalf("unexpected volume: %+v", volume)
	}
	if _, err := service.GetVolume(context.Background(), systemActor(), "foreign"); err != nil {
		t.Fatalf("system scope must not filter: %v", err)
	}
	anonymous := authn.Actor{UserID: "u", Roles: []authn.Role{authn.RoleAdmin}}
	if _, err := service.GetVolume(context.Background(), anonymous, "vol-1"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unscoped actor: got %v, want ErrForbidden", err)
	}
}

func TestDeleteVolume(t *testing.T) {
	deleted := ""
	service := newTestService(&fakeCompute{}, &fakeVolume{
		getVolume: func(_ context.Context, _ authn.Actor, volumeID string) (volumekit.Volume, error) {
			switch volumeID {
			case "missing":
				return volumekit.Volume{}, ports.ErrVolumeNotFound
			case "attached":
				return volumekit.Volume{ID: volumeID, ProjectID: testProjectID, AttachedServerID: "srv-1"}, nil
			default:
				return volumekit.Volume{ID: volumeID, ProjectID: testProjectID}, nil
			}
		},
		deleteVolume: func(_ context.Context, _ authn.Actor, volumeID string) error {
			if volumeID == "boom" {
				return errors.New("delete failed")
			}
			deleted = volumeID
			return nil
		},
	}, fakeOperation{})

	if err := service.DeleteVolume(context.Background(), projectActor(), "missing"); !errors.Is(err, ErrVolumeNotFound) {
		t.Fatalf("missing volume: got %v, want ErrVolumeNotFound", err)
	}
	if err := service.DeleteVolume(context.Background(), projectActor(), "attached"); !errors.Is(err, ports.ErrVolumeInUse) {
		t.Fatalf("attached volume: got %v, want ErrVolumeInUse", err)
	}
	if err := service.DeleteVolume(context.Background(), projectActor(), "boom"); err == nil {
		t.Fatal("delete failure: got nil error")
	}
	if err := service.DeleteVolume(context.Background(), projectActor(), "vol-1"); err != nil {
		t.Fatalf("DeleteVolume: %v", err)
	}
	if deleted != "vol-1" {
		t.Fatalf("delete not forwarded: %q", deleted)
	}
}

func TestMapComputeVolumeError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want error
	}{
		{"backend", ports.ErrVolumeBackendUnavailable, ErrVolumeBackendUnavailable},
		{"not found", ports.ErrVolumeNotFound, ErrVolumeNotFound},
		{"in use", ports.ErrVolumeInUse, ErrVolumeInUse},
		{"not attached", ports.ErrVolumeNotAttached, ErrVolumeNotAttached},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := mapComputeVolumeError(tc.err); !errors.Is(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
	raw := errors.New("raw")
	if got := mapComputeVolumeError(raw); !errors.Is(got, raw) {
		t.Fatalf("passthrough: got %v", got)
	}
	wrapped := errors.Join(errors.New("context"), ports.ErrVolumeNotFound)
	if got := mapComputeVolumeError(wrapped); !errors.Is(got, ErrVolumeNotFound) {
		t.Fatalf("wrapped: got %v, want ErrVolumeNotFound", got)
	}
}

func TestMapComputeError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want error
	}{
		{"network backend", ports.ErrNetworkBackendUnavailable, ErrNetworkBackendUnavailable},
		{"network", ports.ErrNetworkNotFound, ErrNetworkNotFound},
		{"image", ports.ErrImageNotFound, ErrImageNotFound},
		{"flavor", ports.ErrUnknownFlavor, ErrUnknownFlavor},
		{"host", ports.ErrNoValidHost, ErrNoValidHost},
		{"quota", ports.ErrQuotaExceeded, ErrQuotaExceeded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := mapComputeError(tc.err); !errors.Is(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
	raw := errors.New("raw")
	if got := mapComputeError(raw); !errors.Is(got, raw) {
		t.Fatalf("passthrough: got %v", got)
	}
}
