package httpadapter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/horizon/orion/libs/go/kit/authn"
	"github.com/horizon/orion/libs/go/kit/compute"
	"github.com/horizon/orion/libs/go/kit/task"
	volumekit "github.com/horizon/orion/libs/go/kit/volume"
	"github.com/horizon/orion/services/orion-api/internal/application"
	apidomain "github.com/horizon/orion/services/orion-api/internal/domain"
	"github.com/horizon/orion/services/orion-api/internal/ports"
)

type legacyCompute struct {
	createServerAsync func(ctx context.Context, actor authn.Actor, req compute.CreateServerRequest) (compute.CreateServerResponseAsync, error)
	createServer      func(ctx context.Context, actor authn.Actor, req compute.CreateServerRequest) (compute.Server, task.Task, error)
	listServers       func(ctx context.Context, actor authn.Actor) ([]compute.Server, error)
	getServer         func(ctx context.Context, actor authn.Actor, serverID string) (compute.Server, error)
	deleteServer      func(ctx context.Context, actor authn.Actor, serverID string) (task.Task, error)
	attachVolume      func(ctx context.Context, actor authn.Actor, serverID, volumeID string) (compute.Server, task.Task, error)
	detachVolume      func(ctx context.Context, actor authn.Actor, serverID, volumeID string) (compute.Server, task.Task, error)
	getTask           func(ctx context.Context, actor authn.Actor, taskID string) (task.Task, error)
}

func (f *legacyCompute) CreateServerAsync(ctx context.Context, actor authn.Actor, req compute.CreateServerRequest) (compute.CreateServerResponseAsync, error) {
	return f.createServerAsync(ctx, actor, req)
}

func (f *legacyCompute) CreateServer(ctx context.Context, actor authn.Actor, req compute.CreateServerRequest) (compute.Server, task.Task, error) {
	return f.createServer(ctx, actor, req)
}

func (f *legacyCompute) ListServers(ctx context.Context, actor authn.Actor) ([]compute.Server, error) {
	return f.listServers(ctx, actor)
}

func (f *legacyCompute) GetServer(ctx context.Context, actor authn.Actor, serverID string) (compute.Server, error) {
	return f.getServer(ctx, actor, serverID)
}

func (f *legacyCompute) DeleteServer(ctx context.Context, actor authn.Actor, serverID string) (task.Task, error) {
	return f.deleteServer(ctx, actor, serverID)
}

func (f *legacyCompute) AttachVolume(ctx context.Context, actor authn.Actor, serverID, volumeID string) (compute.Server, task.Task, error) {
	return f.attachVolume(ctx, actor, serverID, volumeID)
}

func (f *legacyCompute) DetachVolume(ctx context.Context, actor authn.Actor, serverID, volumeID string) (compute.Server, task.Task, error) {
	return f.detachVolume(ctx, actor, serverID, volumeID)
}

func (f *legacyCompute) GetTask(ctx context.Context, actor authn.Actor, taskID string) (task.Task, error) {
	return f.getTask(ctx, actor, taskID)
}

type legacyVolume struct {
	createVolume func(ctx context.Context, actor authn.Actor, req volumekit.CreateVolumeRequest) (volumekit.Volume, error)
	listVolumes  func(ctx context.Context, actor authn.Actor) ([]volumekit.Volume, error)
	getVolume    func(ctx context.Context, actor authn.Actor, volumeID string) (volumekit.Volume, error)
	deleteVolume func(ctx context.Context, actor authn.Actor, volumeID string) error
}

func (f *legacyVolume) CreateVolume(ctx context.Context, actor authn.Actor, req volumekit.CreateVolumeRequest) (volumekit.Volume, error) {
	return f.createVolume(ctx, actor, req)
}

func (f *legacyVolume) ListVolumes(ctx context.Context, actor authn.Actor) ([]volumekit.Volume, error) {
	return f.listVolumes(ctx, actor)
}

func (f *legacyVolume) GetVolume(ctx context.Context, actor authn.Actor, volumeID string) (volumekit.Volume, error) {
	return f.getVolume(ctx, actor, volumeID)
}

func (f *legacyVolume) DeleteVolume(ctx context.Context, actor authn.Actor, volumeID string) error {
	return f.deleteVolume(ctx, actor, volumeID)
}

type legacyEnv struct {
	handler *Handler
	srv     http.Handler
}

func newLegacyEnv(t *testing.T, computeClient *legacyCompute, volumeClient *legacyVolume, operations ports.OperationClient) *legacyEnv {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	service := application.NewService(computeClient, volumeClient, operations)
	handler := NewHandler(logger, service, fakeValidator{token: testTokenValue()})
	return &legacyEnv{handler: handler, srv: handler.Routes()}
}

func (e *legacyEnv) request(t *testing.T, method, target string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = strings.NewReader(string(raw))
	}
	req := httptest.NewRequest(method, target, reader)
	req.Header.Set("Authorization", "Bearer "+testToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	return rec
}

func (e *legacyEnv) rawRequest(t *testing.T, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	return rec
}

func healthyCompute() *legacyCompute {
	return &legacyCompute{
		createServerAsync: func(_ context.Context, _ authn.Actor, req compute.CreateServerRequest) (compute.CreateServerResponseAsync, error) {
			return compute.CreateServerResponseAsync{ServerID: "srv-1", OperationID: "op-1", Status: "BUILD"}, nil
		},
		listServers: func(context.Context, authn.Actor) ([]compute.Server, error) {
			return []compute.Server{{ID: "srv-1", ProjectID: testProjectID, Name: "web"}}, nil
		},
		getServer: func(_ context.Context, _ authn.Actor, serverID string) (compute.Server, error) {
			if serverID == "missing" {
				return compute.Server{}, errors.New("server not found")
			}
			return compute.Server{ID: serverID, ProjectID: testProjectID, CellID: "cell-a", VolumeIDs: []string{"vol-1"}}, nil
		},
		deleteServer: func(_ context.Context, _ authn.Actor, _ string) (task.Task, error) {
			return task.Task{ID: "task-del", Status: task.StatusRunning}, nil
		},
		attachVolume: func(_ context.Context, _ authn.Actor, serverID, volumeID string) (compute.Server, task.Task, error) {
			return compute.Server{ID: serverID, VolumeIDs: []string{volumeID}}, task.Task{ID: "task-attach"}, nil
		},
		detachVolume: func(_ context.Context, _ authn.Actor, serverID, _ string) (compute.Server, task.Task, error) {
			return compute.Server{ID: serverID}, task.Task{ID: "task-detach"}, nil
		},
		getTask: func(_ context.Context, _ authn.Actor, taskID string) (task.Task, error) {
			if taskID == "missing" {
				return task.Task{}, ports.ErrTaskNotFound
			}
			return task.Task{ID: taskID, Status: task.StatusSucceeded}, nil
		},
	}
}

func healthyVolumes() *legacyVolume {
	return &legacyVolume{
		createVolume: func(_ context.Context, _ authn.Actor, req volumekit.CreateVolumeRequest) (volumekit.Volume, error) {
			return volumekit.Volume{ID: "vol-1", ProjectID: req.ProjectID, Name: req.Name}, nil
		},
		listVolumes: func(context.Context, authn.Actor) ([]volumekit.Volume, error) {
			return []volumekit.Volume{{ID: "vol-1", ProjectID: testProjectID}}, nil
		},
		getVolume: func(_ context.Context, _ authn.Actor, volumeID string) (volumekit.Volume, error) {
			if volumeID == "missing" {
				return volumekit.Volume{}, ports.ErrVolumeNotFound
			}
			return volumekit.Volume{ID: volumeID, ProjectID: testProjectID, CellID: "cell-a"}, nil
		},
		deleteVolume: func(context.Context, authn.Actor, string) error { return nil },
	}
}

func TestServerRoutesLifecycle(t *testing.T) {
	env := newLegacyEnv(t, healthyCompute(), healthyVolumes(), stubOperationClient{})

	rec := env.request(t, http.MethodGet, "/v1/servers", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/servers: got %d (%s)", rec.Code, rec.Body.String())
	}
	var list struct {
		Servers []apidomain.Server `json:"servers"`
	}
	decodeBody(t, rec, &list)
	if len(list.Servers) != 1 || list.Servers[0].ID != "srv-1" {
		t.Fatalf("unexpected server list: %+v", list.Servers)
	}

	rec = env.request(t, http.MethodPost, "/v1/servers", map[string]any{"name": "web"}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/servers: got %d (%s)", rec.Code, rec.Body.String())
	}
	var created compute.CreateServerResponseAsync
	decodeBody(t, rec, &created)
	if created.ServerID != "srv-1" || created.OperationID != "op-1" {
		t.Fatalf("unexpected create response: %+v", created)
	}

	rec = env.request(t, http.MethodPost, "/v1/servers", map[string]any{"name": "web"}, map[string]string{"Idempotency-Key": "idem-server-1"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST with idempotency key: got %d (%s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Idempotency-Key"); got != "idem-server-1" {
		t.Fatalf("idempotency key not echoed: %q", got)
	}

	rec = env.request(t, http.MethodPost, "/v1/servers", map[string]any{"name": "web"}, map[string]string{
		"Idempotency-Key": strings.Repeat("k", 129),
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("oversized idempotency key: got %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_idempotency_key" {
		t.Fatalf("oversized key code: %q", code)
	}

	rec = env.rawRequest(t, http.MethodPost, "/v1/servers", `{"name":`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid JSON body: got %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_request" {
		t.Fatalf("invalid body code: %q", code)
	}

	rec = env.request(t, http.MethodGet, "/v1/servers/srv-1", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/servers/{id}: got %d (%s)", rec.Code, rec.Body.String())
	}
	var detail struct {
		Server apidomain.Server `json:"server"`
	}
	decodeBody(t, rec, &detail)
	if detail.Server.ID != "srv-1" {
		t.Fatalf("unexpected server detail: %+v", detail.Server)
	}

	rec = env.request(t, http.MethodPost, "/v1/servers/srv-1/attach-volume", map[string]any{"volume_id": "vol-1"}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST attach-volume: got %d (%s)", rec.Code, rec.Body.String())
	}
	var attached apidomain.CreateServerResponse
	decodeBody(t, rec, &attached)
	if attached.Task.ID != "task-attach" || len(attached.Server.VolumeIDs) != 1 {
		t.Fatalf("unexpected attach response: %+v", attached)
	}

	rec = env.request(t, http.MethodPost, "/v1/servers/srv-1/detach-volume", map[string]any{"volume_id": "vol-1"}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST detach-volume: got %d (%s)", rec.Code, rec.Body.String())
	}
	decodeBody(t, rec, &attached)
	if attached.Task.ID != "task-detach" {
		t.Fatalf("unexpected detach response: %+v", attached)
	}

	rec = env.rawRequest(t, http.MethodPost, "/v1/servers/srv-1/attach-volume", `nope`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("attach invalid body: got %d, want 400", rec.Code)
	}
	rec = env.rawRequest(t, http.MethodPost, "/v1/servers/srv-1/detach-volume", `nope`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("detach invalid body: got %d, want 400", rec.Code)
	}

	rec = env.request(t, http.MethodDelete, "/v1/servers/srv-1", nil, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("DELETE /v1/servers/{id}: got %d (%s)", rec.Code, rec.Body.String())
	}
	var deleted struct {
		Task task.Task `json:"task"`
	}
	decodeBody(t, rec, &deleted)
	if deleted.Task.ID != "task-del" {
		t.Fatalf("unexpected delete response: %+v", deleted)
	}

	rec = env.request(t, http.MethodGet, "/v1/tasks/task-1", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/tasks/{id}: got %d (%s)", rec.Code, rec.Body.String())
	}
	var taskBody struct {
		Task task.Task `json:"task"`
	}
	decodeBody(t, rec, &taskBody)
	if taskBody.Task.ID != "task-1" || taskBody.Task.Status != task.StatusSucceeded {
		t.Fatalf("unexpected task: %+v", taskBody.Task)
	}

	rec = env.request(t, http.MethodGet, "/v1/tasks/missing", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET missing task: got %d, want 404", rec.Code)
	}
	if code := errorCode(t, rec); code != "task_not_found" {
		t.Fatalf("missing task code: %q", code)
	}
}

func TestServerRouteErrors(t *testing.T) {
	computeClient := healthyCompute()
	computeClient.createServerAsync = func(context.Context, authn.Actor, compute.CreateServerRequest) (compute.CreateServerResponseAsync, error) {
		return compute.CreateServerResponseAsync{}, ports.ErrQuotaExceeded
	}
	computeClient.listServers = func(context.Context, authn.Actor) ([]compute.Server, error) {
		return nil, ports.ErrNetworkBackendUnavailable
	}
	computeClient.getServer = func(_ context.Context, _ authn.Actor, serverID string) (compute.Server, error) {
		switch serverID {
		case "missing":
			return compute.Server{}, ports.ErrServerNotFound
		case "boom":
			return compute.Server{}, errors.New("compute dial failed")
		default:
			return compute.Server{ID: serverID, ProjectID: testProjectID, CellID: "cell-a", VolumeIDs: []string{"vol-1"}}, nil
		}
	}
	computeClient.deleteServer = func(context.Context, authn.Actor, string) (task.Task, error) {
		return task.Task{}, ports.ErrServerNotFound
	}
	computeClient.attachVolume = func(context.Context, authn.Actor, string, string) (compute.Server, task.Task, error) {
		return compute.Server{}, task.Task{}, ports.ErrVolumeInUse
	}
	computeClient.detachVolume = func(context.Context, authn.Actor, string, string) (compute.Server, task.Task, error) {
		return compute.Server{}, task.Task{}, ports.ErrVolumeNotAttached
	}
	env := newLegacyEnv(t, computeClient, healthyVolumes(), stubOperationClient{})

	cases := []struct {
		name   string
		method string
		target string
		body   any
		status int
		code   string
	}{
		{"create quota", http.MethodPost, "/v1/servers", map[string]any{"name": "web"}, http.StatusTooManyRequests, "quota_exceeded"},
		{"list internal", http.MethodGet, "/v1/servers", nil, http.StatusInternalServerError, "internal_error"},
		{"get missing", http.MethodGet, "/v1/servers/missing", nil, http.StatusNotFound, "server_not_found"},
		{"get internal", http.MethodGet, "/v1/servers/boom", nil, http.StatusInternalServerError, "internal_error"},
		{"attach in use", http.MethodPost, "/v1/servers/srv-1/attach-volume", map[string]any{"volume_id": "vol-1"}, http.StatusConflict, "volume_in_use"},
		{"detach not attached", http.MethodPost, "/v1/servers/srv-1/detach-volume", map[string]any{"volume_id": "vol-1"}, http.StatusConflict, "volume_not_attached"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := env.request(t, tc.method, tc.target, tc.body, nil)
			if rec.Code != tc.status {
				t.Fatalf("got %d, want %d (%s)", rec.Code, tc.status, rec.Body.String())
			}
			if code := errorCode(t, rec); code != tc.code {
				t.Fatalf("got code %q, want %q", code, tc.code)
			}
		})
	}

	rec := env.request(t, http.MethodDelete, "/v1/servers/missing", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delete missing server: got %d, want 404", rec.Code)
	}
}

func TestVolumeRoutesLifecycle(t *testing.T) {
	env := newLegacyEnv(t, healthyCompute(), healthyVolumes(), stubOperationClient{})

	rec := env.request(t, http.MethodGet, "/v1/volumes", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/volumes: got %d (%s)", rec.Code, rec.Body.String())
	}
	var list struct {
		Volumes []apidomain.Volume `json:"volumes"`
	}
	decodeBody(t, rec, &list)
	if len(list.Volumes) != 1 || list.Volumes[0].ID != "vol-1" {
		t.Fatalf("unexpected volume list: %+v", list.Volumes)
	}

	rec = env.request(t, http.MethodPost, "/v1/volumes", map[string]any{"name": "data", "size_gb": 10}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/volumes: got %d (%s)", rec.Code, rec.Body.String())
	}
	var created struct {
		Volume apidomain.Volume `json:"volume"`
	}
	decodeBody(t, rec, &created)
	if created.Volume.ID != "vol-1" || created.Volume.ProjectID != testProjectID {
		t.Fatalf("unexpected created volume: %+v", created.Volume)
	}

	rec = env.rawRequest(t, http.MethodPost, "/v1/volumes", `{`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid volume body: got %d, want 400", rec.Code)
	}

	rec = env.request(t, http.MethodGet, "/v1/volumes/vol-1", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/volumes/{id}: got %d (%s)", rec.Code, rec.Body.String())
	}
	var detail struct {
		Volume apidomain.Volume `json:"volume"`
	}
	decodeBody(t, rec, &detail)
	if detail.Volume.ID != "vol-1" {
		t.Fatalf("unexpected volume detail: %+v", detail.Volume)
	}

	rec = env.request(t, http.MethodGet, "/v1/volumes/missing", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET missing volume: got %d, want 404", rec.Code)
	}
	if code := errorCode(t, rec); code != "volume_not_found" {
		t.Fatalf("missing volume code: %q", code)
	}

	rec = env.request(t, http.MethodDelete, "/v1/volumes/vol-1", nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /v1/volumes/{id}: got %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestVolumeRouteErrors(t *testing.T) {
	volumeClient := healthyVolumes()
	volumeClient.createVolume = func(context.Context, authn.Actor, volumekit.CreateVolumeRequest) (volumekit.Volume, error) {
		return volumekit.Volume{}, ports.ErrVolumeBackendUnavailable
	}
	volumeClient.listVolumes = func(context.Context, authn.Actor) ([]volumekit.Volume, error) {
		return nil, errors.New("volume dial failed")
	}
	volumeClient.getVolume = func(_ context.Context, _ authn.Actor, volumeID string) (volumekit.Volume, error) {
		if volumeID == "missing" {
			return volumekit.Volume{}, ports.ErrVolumeNotFound
		}
		return volumekit.Volume{ID: volumeID, ProjectID: testProjectID}, nil
	}
	volumeClient.deleteVolume = func(context.Context, authn.Actor, string) error {
		return ports.ErrVolumeInUse
	}
	env := newLegacyEnv(t, healthyCompute(), volumeClient, stubOperationClient{})

	cases := []struct {
		name   string
		method string
		target string
		body   any
		status int
		code   string
	}{
		{"create backend", http.MethodPost, "/v1/volumes", map[string]any{"name": "data"}, http.StatusServiceUnavailable, "volume_backend_unavailable"},
		{"list internal", http.MethodGet, "/v1/volumes", nil, http.StatusInternalServerError, "internal_error"},
		{"get missing", http.MethodGet, "/v1/volumes/missing", nil, http.StatusNotFound, "volume_not_found"},
		{"delete in use", http.MethodDelete, "/v1/volumes/vol-1", nil, http.StatusConflict, "volume_in_use"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := env.request(t, tc.method, tc.target, tc.body, nil)
			if rec.Code != tc.status {
				t.Fatalf("got %d, want %d (%s)", rec.Code, tc.status, rec.Body.String())
			}
			if code := errorCode(t, rec); code != tc.code {
				t.Fatalf("got code %q, want %q", code, tc.code)
			}
		})
	}
}

func TestOperationRouteWithoutKernel(t *testing.T) {
	operations := fakeOperationClient{operation: apidomain.Operation{ID: "op-1", ProjectID: testProjectID}}
	env := newLegacyEnv(t, healthyCompute(), healthyVolumes(), operations)

	rec := env.request(t, http.MethodGet, "/v1/operations/op-1", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/operations/{id}: got %d (%s)", rec.Code, rec.Body.String())
	}
	var operation apidomain.Operation
	decodeBody(t, rec, &operation)
	if operation.ID != "op-1" {
		t.Fatalf("unexpected operation: %+v", operation)
	}

	env = newLegacyEnv(t, healthyCompute(), healthyVolumes(), stubOperationClient{})
	rec = env.request(t, http.MethodGet, "/v1/operations/op-1", nil, nil)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("legacy operation failure: got %d, want 500 (%s)", rec.Code, rec.Body.String())
	}
}

type fakeOperationClient struct{ operation apidomain.Operation }

func (f fakeOperationClient) GetOperation(context.Context, string) (apidomain.Operation, error) {
	return f.operation, nil
}

func TestWriteServiceErrorMapping(t *testing.T) {
	h := &Handler{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	failing := errors.New("unexpected failure")
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"project scope", application.ErrProjectScopeRequired, http.StatusForbidden, "project_scope_required"},
		{"forbidden", application.ErrForbidden, http.StatusForbidden, "forbidden"},
		{"network backend", application.ErrNetworkBackendUnavailable, http.StatusServiceUnavailable, "backend_unavailable"},
		{"network missing", application.ErrNetworkNotFound, http.StatusNotFound, "network_not_found"},
		{"image missing", application.ErrImageNotFound, http.StatusNotFound, "image_not_found"},
		{"flavor", application.ErrUnknownFlavor, http.StatusBadRequest, "unknown_flavor"},
		{"host", application.ErrNoValidHost, http.StatusConflict, "no_valid_host"},
		{"quota", application.ErrQuotaExceeded, http.StatusTooManyRequests, "quota_exceeded"},
		{"server missing", application.ErrServerNotFound, http.StatusNotFound, "server_not_found"},
		{"task missing", application.ErrTaskNotFound, http.StatusNotFound, "task_not_found"},
		{"volume backend", application.ErrVolumeBackendUnavailable, http.StatusServiceUnavailable, "volume_backend_unavailable"},
		{"volume missing", application.ErrVolumeNotFound, http.StatusNotFound, "volume_not_found"},
		{"volume in use", application.ErrVolumeInUse, http.StatusConflict, "volume_in_use"},
		{"volume not attached", application.ErrVolumeNotAttached, http.StatusConflict, "volume_not_attached"},
		{"wrapped forbidden", errors.Join(errors.New("ctx"), application.ErrForbidden), http.StatusForbidden, "forbidden"},
		{"unknown", failing, http.StatusInternalServerError, "internal_error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.writeServiceError(rec, tc.err)
			if rec.Code != tc.status {
				t.Fatalf("got %d, want %d (%s)", rec.Code, tc.status, rec.Body.String())
			}
			if code := errorCode(t, rec); code != tc.code {
				t.Fatalf("got code %q, want %q", code, tc.code)
			}
		})
	}
}

func TestHandlersRejectMissingActor(t *testing.T) {
	h := &Handler{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	handlers := map[string]http.HandlerFunc{
		"list servers":  h.handleListServers,
		"create server": h.handleCreateServer,
		"get server":    h.handleGetServer,
		"delete server": h.handleDeleteServer,
		"attach volume": h.handleAttachVolume,
		"detach volume": h.handleDetachVolume,
		"get task":      h.handleGetTask,
		"get operation": h.handleGetOperation,
		"list volumes":  h.handleListVolumes,
		"create volume": h.handleCreateVolume,
		"get volume":    h.handleGetVolume,
		"delete volume": h.handleDeleteVolume,
	}
	for name, handler := range handlers {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handler(rec, httptest.NewRequest(http.MethodGet, "/", nil))
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("got %d, want 401 (%s)", rec.Code, rec.Body.String())
			}
			if code := errorCode(t, rec); code != "missing_actor" {
				t.Fatalf("got code %q, want missing_actor", code)
			}
		})
	}
}

type rejectingValidator struct{ err error }

func (v rejectingValidator) Validate(context.Context, string) (authn.Token, error) {
	return authn.Token{}, v.err
}

func TestInvalidTokenIsRejected(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	service := application.NewService(healthyCompute(), healthyVolumes(), stubOperationClient{})
	handler := NewHandler(logger, service, rejectingValidator{err: errors.New("token expired")})

	req := httptest.NewRequest(http.MethodGet, "/v1/servers", nil)
	req.Header.Set("Authorization", "Bearer stale-token")
	rec := httptest.NewRecorder()
	handler.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("got %d, want 401 (%s)", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec); code != "invalid_token" {
		t.Fatalf("got code %q, want invalid_token", code)
	}
}

func TestHealthAndReady(t *testing.T) {
	env := newLegacyEnv(t, healthyCompute(), healthyVolumes(), stubOperationClient{})
	for _, path := range []string{"/healthz", "/readyz"} {
		rec := httptest.NewRecorder()
		env.srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: got %d, want 200", path, rec.Code)
		}
		var body map[string]string
		decodeBody(t, rec, &body)
		if body["status"] == "" {
			t.Fatalf("GET %s: empty status body", path)
		}
	}
}

func TestRateLimitRejectsAfterBurst(t *testing.T) {
	t.Setenv("ORION_API_RATE_LIMIT_PER_SECOND", "0.0001")
	t.Setenv("ORION_API_RATE_LIMIT_BURST", "1")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	service := application.NewService(healthyCompute(), healthyVolumes(), stubOperationClient{})
	handler := NewHandler(logger, service, fakeValidator{token: testTokenValue()})
	srv := handler.Routes()

	first := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/servers", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	srv.ServeHTTP(first, req)
	if first.Code != http.StatusOK {
		t.Fatalf("first request: got %d, want 200 (%s)", first.Code, first.Body.String())
	}

	second := httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/v1/servers", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	srv.ServeHTTP(second, req)
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("second request: got %d, want 429 (%s)", second.Code, second.Body.String())
	}
	if second.Header().Get("Retry-After") != "1" {
		t.Fatalf("missing Retry-After header: %q", second.Header().Get("Retry-After"))
	}
	if code := errorCode(t, second); code != "rate_limited" {
		t.Fatalf("got code %q, want rate_limited", code)
	}
}

func TestRateLimitKeyedBySystemActor(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := &Handler{
		logger:        logger,
		ratePerSecond: 1,
		rateBurst:     1,
		buckets:       map[string]*projectBucket{},
	}
	wrapped := handler.rateLimit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	actor := authn.Actor{UserID: "system-user", Roles: []authn.Role{authn.RoleAdmin}, Scope: authn.Scope{Type: authn.ScopeTypeSystem}}
	call := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req = req.WithContext(context.WithValue(req.Context(), actorKey, actor))
		rec := httptest.NewRecorder()
		wrapped.ServeHTTP(rec, req)
		return rec
	}
	if rec := call(); rec.Code != http.StatusNoContent {
		t.Fatalf("first request: got %d, want 204", rec.Code)
	}
	if rec := call(); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second request: got %d, want 429", rec.Code)
	}
	if _, ok := handler.buckets["system:system-user"]; !ok {
		t.Fatalf("system actor bucket missing: %+v", handler.buckets)
	}
}

func TestEnvFloatFallsBackOnInvalidValue(t *testing.T) {
	t.Setenv("ORION_API_RATE_LIMIT_PER_SECOND", "not-a-number")
	t.Setenv("ORION_API_RATE_LIMIT_BURST", "-5")
	if got := envFloat("ORION_API_RATE_LIMIT_PER_SECOND", 10); got != 10 {
		t.Fatalf("invalid value: got %v, want fallback 10", got)
	}
	if got := envFloat("ORION_API_RATE_LIMIT_BURST", 20); got != 20 {
		t.Fatalf("non-positive value: got %v, want fallback 20", got)
	}
	t.Setenv("ORION_API_RATE_LIMIT_PER_SECOND", "2.5")
	if got := envFloat("ORION_API_RATE_LIMIT_PER_SECOND", 10); got != 2.5 {
		t.Fatalf("valid value: got %v, want 2.5", got)
	}
}
