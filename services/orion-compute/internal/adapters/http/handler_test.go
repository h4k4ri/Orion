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

	"github.com/horizon/orion/libs/go/kit/apierror"
	"github.com/horizon/orion/libs/go/kit/compute"
	"github.com/horizon/orion/libs/go/kit/task"
	"github.com/horizon/orion/services/orion-compute/internal/application"
	"github.com/horizon/orion/services/orion-compute/internal/ports"
)

type fakeService struct {
	servers []compute.Server

	createServer  compute.Server
	createOpID    string
	createErr     error
	lastActor     string
	lastProjectID string
	lastRequest   compute.CreateServerRequest

	getServer compute.Server
	getErr    error

	deleteTask task.Task
	deleteErr  error

	attachServer compute.Server
	attachTask   task.Task
	attachErr    error

	detachServer compute.Server
	detachTask   task.Task
	detachErr    error

	taskResult task.Task
	taskErr    error
}

func (f *fakeService) ListServers(context.Context) []compute.Server { return f.servers }

func (f *fakeService) CreateServerAsync(_ context.Context, actorUserID, projectID string, req compute.CreateServerRequest) (compute.Server, string, error) {
	f.lastActor = actorUserID
	f.lastProjectID = projectID
	f.lastRequest = req
	return f.createServer, f.createOpID, f.createErr
}

func (f *fakeService) GetServer(context.Context, string) (compute.Server, error) {
	return f.getServer, f.getErr
}

func (f *fakeService) DeleteServer(context.Context, string, string) (task.Task, error) {
	return f.deleteTask, f.deleteErr
}

func (f *fakeService) AttachVolume(context.Context, string, string, string) (compute.Server, task.Task, error) {
	return f.attachServer, f.attachTask, f.attachErr
}

func (f *fakeService) DetachVolume(context.Context, string, string, string) (compute.Server, task.Task, error) {
	return f.detachServer, f.detachTask, f.detachErr
}

func (f *fakeService) GetTask(context.Context, string) (task.Task, error) {
	return f.taskResult, f.taskErr
}

func newTestHandler(service ComputeService) http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewHandler(logger, service).Routes()
}

func serve(t *testing.T, handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()

	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestHealthAndReady(t *testing.T) {
	t.Parallel()

	handler := newTestHandler(&fakeService{})

	for _, path := range []string{"/healthz", "/readyz"} {
		rec := serve(t, handler, http.MethodGet, path, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s returned status %d", path, rec.Code)
		}
		var payload map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("%s decode: %v", path, err)
		}
		if payload["status"] == "" {
			t.Fatalf("%s missing status: %s", path, rec.Body.String())
		}
	}
}

func TestListServers(t *testing.T) {
	t.Parallel()

	handler := newTestHandler(&fakeService{servers: []compute.Server{{ID: "srv-1", ProjectID: "proj-1"}}})
	rec := serve(t, handler, http.MethodGet, "/v1/servers/", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d", rec.Code)
	}
	var payload struct {
		Servers []compute.Server `json:"servers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(payload.Servers) != 1 || payload.Servers[0].ID != "srv-1" {
		t.Fatalf("unexpected servers: %#v", payload.Servers)
	}
}

func TestCreateServer(t *testing.T) {
	t.Parallel()

	service := &fakeService{
		createServer: compute.Server{ID: "srv-1", Status: "building"},
		createOpID:   "op-1",
	}
	handler := newTestHandler(service)

	rec := serve(t, handler, http.MethodPost, "/v1/servers/", `{"actor":{"user_id":"usr-1"},"request":{"name":"srv","image_id":"img-1","flavor":"tiny","networks":["net-1"]}}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("unexpected status: %d body=%s", rec.Code, rec.Body.String())
	}
	var payload compute.CreateServerResponseAsync
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload.ServerID != "srv-1" || payload.OperationID != "op-1" || payload.Status != "building" {
		t.Fatalf("unexpected response: %#v", payload)
	}
	if service.lastActor != "usr-1" {
		t.Fatalf("unexpected actor: %q", service.lastActor)
	}
	if service.lastRequest.Flavor != "tiny" || len(service.lastRequest.Networks) != 1 {
		t.Fatalf("unexpected request: %#v", service.lastRequest)
	}
}

func TestCreateServerRejectsInvalidJSON(t *testing.T) {
	t.Parallel()

	handler := newTestHandler(&fakeService{})
	rec := serve(t, handler, http.MethodPost, "/v1/servers/", "{")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unexpected status: %d", rec.Code)
	}
	assertAPIErrorCode(t, rec, "invalid_request")
}

func TestGetServer(t *testing.T) {
	t.Parallel()

	handler := newTestHandler(&fakeService{getServer: compute.Server{ID: "srv-1"}})
	rec := serve(t, handler, http.MethodGet, "/v1/servers/srv-1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d", rec.Code)
	}
	var payload struct {
		Server compute.Server `json:"server"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload.Server.ID != "srv-1" {
		t.Fatalf("unexpected server: %#v", payload.Server)
	}
}

func TestGetServerNotFound(t *testing.T) {
	t.Parallel()

	handler := newTestHandler(&fakeService{getErr: application.ErrServerNotFound})
	rec := serve(t, handler, http.MethodGet, "/v1/servers/missing", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unexpected status: %d", rec.Code)
	}
	assertAPIErrorCode(t, rec, "server_not_found")
}

func TestDeleteServer(t *testing.T) {
	t.Parallel()

	service := &fakeService{deleteTask: task.Task{ID: "tsk-1", Status: task.StatusSucceeded}}
	handler := newTestHandler(service)

	rec := serve(t, handler, http.MethodDelete, "/v1/servers/srv-1", `{"actor":{"user_id":"usr-1"}}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("unexpected status: %d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Task task.Task `json:"task"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload.Task.ID != "tsk-1" {
		t.Fatalf("unexpected task: %#v", payload.Task)
	}
}

func TestDeleteServerRejectsInvalidJSON(t *testing.T) {
	t.Parallel()

	handler := newTestHandler(&fakeService{})
	rec := serve(t, handler, http.MethodDelete, "/v1/servers/srv-1", "{")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unexpected status: %d", rec.Code)
	}
}

func TestDeleteServerServiceError(t *testing.T) {
	t.Parallel()

	handler := newTestHandler(&fakeService{deleteErr: application.ErrServerNotFound})
	rec := serve(t, handler, http.MethodDelete, "/v1/servers/missing", `{"actor":{"user_id":"usr-1"}}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unexpected status: %d", rec.Code)
	}
}

func TestAttachVolume(t *testing.T) {
	t.Parallel()

	handler := newTestHandler(&fakeService{
		attachServer: compute.Server{ID: "srv-1", VolumeIDs: []string{"vol-1"}},
		attachTask:   task.Task{ID: "tsk-1", Status: task.StatusSucceeded},
	})
	rec := serve(t, handler, http.MethodPost, "/v1/servers/srv-1/attach-volume", `{"actor":{"user_id":"usr-1"},"request":{"volume_id":"vol-1"}}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("unexpected status: %d body=%s", rec.Code, rec.Body.String())
	}
	var payload compute.CreateServerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(payload.Server.VolumeIDs) != 1 || payload.Task.ID != "tsk-1" {
		t.Fatalf("unexpected response: %#v", payload)
	}
}

func TestAttachVolumeRejectsInvalidJSON(t *testing.T) {
	t.Parallel()

	handler := newTestHandler(&fakeService{})
	rec := serve(t, handler, http.MethodPost, "/v1/servers/srv-1/attach-volume", "{")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unexpected status: %d", rec.Code)
	}
}

func TestAttachVolumeServiceError(t *testing.T) {
	t.Parallel()

	handler := newTestHandler(&fakeService{attachErr: application.ErrVolumeInUse})
	rec := serve(t, handler, http.MethodPost, "/v1/servers/srv-1/attach-volume", `{"actor":{"user_id":"usr-1"},"request":{"volume_id":"vol-1"}}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("unexpected status: %d", rec.Code)
	}
}

func TestDetachVolume(t *testing.T) {
	t.Parallel()

	handler := newTestHandler(&fakeService{
		detachServer: compute.Server{ID: "srv-1"},
		detachTask:   task.Task{ID: "tsk-1", Status: task.StatusSucceeded},
	})
	rec := serve(t, handler, http.MethodPost, "/v1/servers/srv-1/detach-volume", `{"actor":{"user_id":"usr-1"},"request":{"volume_id":"vol-1"}}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("unexpected status: %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestDetachVolumeRejectsInvalidJSON(t *testing.T) {
	t.Parallel()

	handler := newTestHandler(&fakeService{})
	rec := serve(t, handler, http.MethodPost, "/v1/servers/srv-1/detach-volume", "{")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unexpected status: %d", rec.Code)
	}
}

func TestDetachVolumeServiceError(t *testing.T) {
	t.Parallel()

	handler := newTestHandler(&fakeService{detachErr: application.ErrVolumeNotAttached})
	rec := serve(t, handler, http.MethodPost, "/v1/servers/srv-1/detach-volume", `{"actor":{"user_id":"usr-1"},"request":{"volume_id":"vol-1"}}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("unexpected status: %d", rec.Code)
	}
}

func TestGetTask(t *testing.T) {
	t.Parallel()

	handler := newTestHandler(&fakeService{taskResult: task.Task{ID: "tsk-1", Status: task.StatusRunning}})
	rec := serve(t, handler, http.MethodGet, "/v1/tasks/tsk-1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d", rec.Code)
	}
	var payload struct {
		Task task.Task `json:"task"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload.Task.ID != "tsk-1" {
		t.Fatalf("unexpected task: %#v", payload.Task)
	}
}

func TestGetTaskNotFound(t *testing.T) {
	t.Parallel()

	handler := newTestHandler(&fakeService{taskErr: application.ErrTaskNotFound})
	rec := serve(t, handler, http.MethodGet, "/v1/tasks/missing", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unexpected status: %d", rec.Code)
	}
	assertAPIErrorCode(t, rec, "task_not_found")
}

func TestServiceErrorMapping(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{name: "network backend unavailable", err: application.ErrNetworkBackendUnavailable, wantStatus: http.StatusServiceUnavailable, wantCode: "backend_unavailable"},
		{name: "network not found", err: application.ErrNetworkNotFound, wantStatus: http.StatusNotFound, wantCode: "network_not_found"},
		{name: "image not found", err: application.ErrImageNotFound, wantStatus: http.StatusNotFound, wantCode: "image_not_found"},
		{name: "unknown flavor", err: application.ErrUnknownFlavor, wantStatus: http.StatusBadRequest, wantCode: "unknown_flavor"},
		{name: "no valid host", err: application.ErrNoValidHost, wantStatus: http.StatusConflict, wantCode: "no_valid_host"},
		{name: "quota exceeded", err: ports.ErrQuotaExceeded, wantStatus: http.StatusTooManyRequests, wantCode: "quota_exceeded"},
		{name: "server not found", err: application.ErrServerNotFound, wantStatus: http.StatusNotFound, wantCode: "server_not_found"},
		{name: "task not found", err: application.ErrTaskNotFound, wantStatus: http.StatusNotFound, wantCode: "task_not_found"},
		{name: "volume backend unavailable", err: application.ErrVolumeBackendUnavailable, wantStatus: http.StatusServiceUnavailable, wantCode: "volume_backend_unavailable"},
		{name: "volume not found", err: application.ErrVolumeNotFound, wantStatus: http.StatusNotFound, wantCode: "volume_not_found"},
		{name: "volume in use", err: application.ErrVolumeInUse, wantStatus: http.StatusConflict, wantCode: "volume_in_use"},
		{name: "volume not attached", err: application.ErrVolumeNotAttached, wantStatus: http.StatusConflict, wantCode: "volume_not_attached"},
		{name: "unknown error", err: errors.New("boom"), wantStatus: http.StatusInternalServerError, wantCode: "internal_error"},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			handler := newTestHandler(&fakeService{createErr: tt.err})
			rec := serve(t, handler, http.MethodPost, "/v1/servers/", `{"actor":{"user_id":"usr-1"},"request":{}}`)
			if rec.Code != tt.wantStatus {
				t.Fatalf("unexpected status: %d body=%s", rec.Code, rec.Body.String())
			}
			assertAPIErrorCode(t, rec, tt.wantCode)
		})
	}
}

func assertAPIErrorCode(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()

	var envelope apierror.Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode error envelope: %v", err)
	}
	if envelope.Error.Code != want {
		t.Fatalf("expected error code %q, got %q", want, envelope.Error.Code)
	}
}
