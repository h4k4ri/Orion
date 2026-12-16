package computeclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/horizon/orion/libs/go/kit/authn"
	"github.com/horizon/orion/libs/go/kit/compute"
	"github.com/horizon/orion/libs/go/kit/httpx"
	"github.com/horizon/orion/libs/go/kit/task"
	"github.com/horizon/orion/services/orion-api/internal/ports"
)

const testProjectID = "proj-1"

func testActor() authn.Actor {
	return authn.Actor{
		UserID: "user-1",
		Roles:  []authn.Role{authn.RoleMember},
		Scope:  authn.Scope{Type: authn.ScopeTypeProject, ProjectID: testProjectID},
	}
}

func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return New(srv.URL + "/")
}

func writeEnvelope(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": code}})
}

func TestCreateServerAsyncStatusMapping(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"unknown flavor", http.StatusBadRequest, `{}`, ports.ErrUnknownFlavor},
		{"network missing", http.StatusNotFound, `{"error":{"code":"network_not_found"}}`, ports.ErrNetworkNotFound},
		{"image missing", http.StatusNotFound, `{"error":{"code":"image_not_found"}}`, ports.ErrImageNotFound},
		{"backend down", http.StatusServiceUnavailable, `{"error":{"code":"backend_unavailable"}}`, ports.ErrNetworkBackendUnavailable},
		{"no host", http.StatusConflict, `{}`, ports.ErrNoValidHost},
		{"quota", http.StatusTooManyRequests, `{}`, ports.ErrQuotaExceeded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotMethod, gotPath, gotRequestID string
			client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				gotMethod = r.Method
				gotPath = r.URL.Path
				gotRequestID = r.Header.Get("X-Request-Id")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			ctx := httpx.WithRequestID(context.Background(), "req-test")
			_, err := client.CreateServerAsync(ctx, testActor(), compute.CreateServerRequest{Name: "web"})
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if gotMethod != http.MethodPost || gotPath != "/v1/servers" {
				t.Fatalf("unexpected request %s %s", gotMethod, gotPath)
			}
			if gotRequestID != "req-test" {
				t.Fatalf("request id header: got %q, want req-test", gotRequestID)
			}
		})
	}
}

func TestCreateServerAsyncSuccess(t *testing.T) {
	var payload struct {
		Actor   authn.Actor                 `json:"actor"`
		Request compute.CreateServerRequest `json:"request"`
	}
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"server_id":"srv-1","operation_id":"op-1","status":"BUILD"}`))
	})

	response, err := client.CreateServerAsync(context.Background(), testActor(), compute.CreateServerRequest{Name: "web", Flavor: "small"})
	if err != nil {
		t.Fatalf("CreateServerAsync: %v", err)
	}
	if response.ServerID != "srv-1" || response.OperationID != "op-1" || response.Status != "BUILD" {
		t.Fatalf("unexpected response: %+v", response)
	}
	if payload.Actor.UserID != "user-1" || payload.Request.Name != "web" || payload.Request.Flavor != "small" {
		t.Fatalf("unexpected payload: %+v", payload)
	}
}

func TestCreateServerAsyncUnexpectedResponses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"backend without envelope", http.StatusServiceUnavailable, `not-json`},
		{"internal error", http.StatusInternalServerError, `{}`},
		{"accepted with invalid body", http.StatusAccepted, `not-json`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			if _, err := client.CreateServerAsync(context.Background(), testActor(), compute.CreateServerRequest{}); err == nil {
				t.Fatal("got nil error")
			}
		})
	}
}

func TestCreateServerWrapsAsyncResponse(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"server_id":"srv-1","operation_id":"op-1","status":"BUILD"}`))
	})
	server, resourceTask, err := client.CreateServer(context.Background(), testActor(), compute.CreateServerRequest{})
	if err != nil {
		t.Fatalf("CreateServer: %v", err)
	}
	if server.ID != "srv-1" || server.ProjectID != testProjectID || server.Status != "BUILD" {
		t.Fatalf("unexpected server: %+v", server)
	}
	if resourceTask.ID != "op-1" || resourceTask.Kind != "server.create" || resourceTask.Status != task.StatusRunning {
		t.Fatalf("unexpected task: %+v", resourceTask)
	}
}

func TestCreateServerPropagatesAsyncError(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	})
	if _, _, err := client.CreateServer(context.Background(), testActor(), compute.CreateServerRequest{}); !errors.Is(err, ports.ErrQuotaExceeded) {
		t.Fatalf("got %v, want ErrQuotaExceeded", err)
	}
}

func TestListServers(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/servers" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"servers":[{"id":"srv-1","project_id":"proj-1"}]}`))
	})
	servers, err := client.ListServers(context.Background(), testActor())
	if err != nil {
		t.Fatalf("ListServers: %v", err)
	}
	if len(servers) != 1 || servers[0].ID != "srv-1" {
		t.Fatalf("unexpected servers: %+v", servers)
	}
}

func TestListServersErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"status", http.StatusInternalServerError, `{}`},
		{"body", http.StatusOK, `not-json`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			if _, err := client.ListServers(context.Background(), testActor()); err == nil {
				t.Fatal("got nil error")
			}
		})
	}
}

func TestGetServer(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/servers/srv-1" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"server":{"id":"srv-1","project_id":"proj-1"}}`))
	})
	server, err := client.GetServer(context.Background(), testActor(), "srv-1")
	if err != nil {
		t.Fatalf("GetServer: %v", err)
	}
	if server.ID != "srv-1" || server.ProjectID != testProjectID {
		t.Fatalf("unexpected server: %+v", server)
	}
}

func TestGetServerErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"missing", http.StatusNotFound, `{}`, ports.ErrServerNotFound},
		{"status", http.StatusInternalServerError, `{}`, nil},
		{"body", http.StatusOK, `not-json`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := client.GetServer(context.Background(), testActor(), "srv-1")
			if err == nil {
				t.Fatal("got nil error")
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestDeleteServer(t *testing.T) {
	var body map[string]any
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/v1/servers/srv-1" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"task":{"id":"task-1","status":"running"}}`))
	})
	resourceTask, err := client.DeleteServer(context.Background(), testActor(), "srv-1")
	if err != nil {
		t.Fatalf("DeleteServer: %v", err)
	}
	if resourceTask.ID != "task-1" {
		t.Fatalf("unexpected task: %+v", resourceTask)
	}
	if _, ok := body["actor"]; !ok {
		t.Fatalf("actor not sent: %+v", body)
	}
}

func TestDeleteServerErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"missing", http.StatusNotFound, `{}`, ports.ErrServerNotFound},
		{"status", http.StatusInternalServerError, `{}`, nil},
		{"body", http.StatusAccepted, `not-json`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := client.DeleteServer(context.Background(), testActor(), "srv-1")
			if err == nil {
				t.Fatal("got nil error")
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestGetTask(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/tasks/task-1" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"task":{"id":"task-1","status":"succeeded"}}`))
	})
	resourceTask, err := client.GetTask(context.Background(), testActor(), "task-1")
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if resourceTask.ID != "task-1" || resourceTask.Status != task.StatusSucceeded {
		t.Fatalf("unexpected task: %+v", resourceTask)
	}
}

func TestGetTaskErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"missing", http.StatusNotFound, `{}`, ports.ErrTaskNotFound},
		{"status", http.StatusInternalServerError, `{}`, nil},
		{"body", http.StatusOK, `not-json`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := client.GetTask(context.Background(), testActor(), "task-1")
			if err == nil {
				t.Fatal("got nil error")
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestVolumeActions(t *testing.T) {
	var paths []string
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		var payload struct {
			Request compute.AttachVolumeRequest `json:"request"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if payload.Request.VolumeID != "vol-1" {
			t.Errorf("unexpected volume id %q", payload.Request.VolumeID)
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"server":{"id":"srv-1","volume_ids":["vol-1"]},"task":{"id":"task-1"}}`))
	})

	server, resourceTask, err := client.AttachVolume(context.Background(), testActor(), "srv-1", "vol-1")
	if err != nil {
		t.Fatalf("AttachVolume: %v", err)
	}
	if server.ID != "srv-1" || resourceTask.ID != "task-1" {
		t.Fatalf("unexpected attach result: %+v %+v", server, resourceTask)
	}
	if _, _, err := client.DetachVolume(context.Background(), testActor(), "srv-1", "vol-1"); err != nil {
		t.Fatalf("DetachVolume: %v", err)
	}
	if len(paths) != 2 || paths[0] != "/v1/servers/srv-1/attach-volume" || paths[1] != "/v1/servers/srv-1/detach-volume" {
		t.Fatalf("unexpected action paths: %v", paths)
	}
}

func TestVolumeActionStatusMapping(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"volume missing", http.StatusNotFound, `{"error":{"code":"volume_not_found"}}`, ports.ErrVolumeNotFound},
		{"server missing", http.StatusNotFound, `{"error":{"code":"server_not_found"}}`, ports.ErrServerNotFound},
		{"volume in use", http.StatusConflict, `{"error":{"code":"volume_in_use"}}`, ports.ErrVolumeInUse},
		{"not attached", http.StatusConflict, `{"error":{"code":"volume_not_attached"}}`, ports.ErrVolumeNotAttached},
		{"backend down", http.StatusServiceUnavailable, `{}`, ports.ErrVolumeBackendUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			if _, _, err := client.AttachVolume(context.Background(), testActor(), "srv-1", "vol-1"); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestVolumeActionUnexpectedResponses(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"conflict without code", http.StatusConflict, `{"error":{"code":"unknown"}}`},
		{"internal error", http.StatusInternalServerError, `{}`},
		{"accepted invalid body", http.StatusAccepted, `not-json`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			if _, _, err := client.AttachVolume(context.Background(), testActor(), "srv-1", "vol-1"); err == nil {
				t.Fatal("got nil error")
			}
		})
	}
}

func TestTransportFailureIsReported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()

	client := New(url)
	if _, err := client.ListServers(context.Background(), testActor()); err == nil {
		t.Fatal("ListServers against a closed server: got nil error")
	}
	if _, err := client.GetServer(context.Background(), testActor(), "srv-1"); err == nil {
		t.Fatal("GetServer against a closed server: got nil error")
	}
}

func TestInvalidBaseURLErrors(t *testing.T) {
	client := New("http://invalid host:8080")
	if _, err := client.CreateServerAsync(context.Background(), testActor(), compute.CreateServerRequest{}); err == nil {
		t.Fatal("CreateServerAsync: got nil error")
	}
	if _, err := client.ListServers(context.Background(), testActor()); err == nil {
		t.Fatal("ListServers: got nil error")
	}
	if _, err := client.GetServer(context.Background(), testActor(), "srv-1"); err == nil {
		t.Fatal("GetServer: got nil error")
	}
	if _, err := client.DeleteServer(context.Background(), testActor(), "srv-1"); err == nil {
		t.Fatal("DeleteServer: got nil error")
	}
	if _, err := client.GetTask(context.Background(), testActor(), "task-1"); err == nil {
		t.Fatal("GetTask: got nil error")
	}
	if _, _, err := client.AttachVolume(context.Background(), testActor(), "srv-1", "vol-1"); err == nil {
		t.Fatal("AttachVolume: got nil error")
	}
}

func TestNewTrimsTrailingSlash(t *testing.T) {
	client := New("http://example.test/")
	if client.baseURL != "http://example.test" {
		t.Fatalf("unexpected base URL %q", client.baseURL)
	}
}
