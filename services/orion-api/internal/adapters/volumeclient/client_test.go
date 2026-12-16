package volumeclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/horizon/orion/libs/go/kit/authn"
	volumekit "github.com/horizon/orion/libs/go/kit/volume"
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

func TestCreateVolume(t *testing.T) {
	var gotRequest volumekit.CreateVolumeRequest
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/volumes" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&gotRequest); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"volume":{"id":"vol-1","project_id":"proj-1","size_gb":10}}`))
	})

	volume, err := client.CreateVolume(context.Background(), testActor(), volumekit.CreateVolumeRequest{Name: "data", SizeGB: 10})
	if err != nil {
		t.Fatalf("CreateVolume: %v", err)
	}
	if volume.ID != "vol-1" || volume.ProjectID != testProjectID || volume.SizeGB != 10 {
		t.Fatalf("unexpected volume: %+v", volume)
	}
	if gotRequest.Name != "data" || gotRequest.SizeGB != 10 {
		t.Fatalf("unexpected request: %+v", gotRequest)
	}
}

func TestCreateVolumeErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"backend down", http.StatusServiceUnavailable, `{}`, ports.ErrVolumeBackendUnavailable},
		{"status", http.StatusBadRequest, `{}`, nil},
		{"body", http.StatusCreated, `not-json`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := client.CreateVolume(context.Background(), testActor(), volumekit.CreateVolumeRequest{})
			if err == nil {
				t.Fatal("got nil error")
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestListVolumes(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/volumes" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"volumes":[{"id":"vol-1"},{"id":"vol-2"}]}`))
	})
	volumes, err := client.ListVolumes(context.Background(), testActor())
	if err != nil {
		t.Fatalf("ListVolumes: %v", err)
	}
	if len(volumes) != 2 || volumes[0].ID != "vol-1" {
		t.Fatalf("unexpected volumes: %+v", volumes)
	}
}

func TestListVolumesErrors(t *testing.T) {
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
			if _, err := client.ListVolumes(context.Background(), testActor()); err == nil {
				t.Fatal("got nil error")
			}
		})
	}
}

func TestGetVolume(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/volumes/vol-1" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"volume":{"id":"vol-1","attached_server_id":"srv-1"}}`))
	})
	volume, err := client.GetVolume(context.Background(), testActor(), "vol-1")
	if err != nil {
		t.Fatalf("GetVolume: %v", err)
	}
	if volume.ID != "vol-1" || volume.AttachedServerID != "srv-1" {
		t.Fatalf("unexpected volume: %+v", volume)
	}
}

func TestGetVolumeErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"missing", http.StatusNotFound, `{}`, ports.ErrVolumeNotFound},
		{"status", http.StatusInternalServerError, `{}`, nil},
		{"body", http.StatusOK, `not-json`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := client.GetVolume(context.Background(), testActor(), "vol-1")
			if err == nil {
				t.Fatal("got nil error")
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestDeleteVolume(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/v1/volumes/vol-1" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	if err := client.DeleteVolume(context.Background(), testActor(), "vol-1"); err != nil {
		t.Fatalf("DeleteVolume: %v", err)
	}
}

func TestDeleteVolumeErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		want   error
	}{
		{"missing", http.StatusNotFound, ports.ErrVolumeNotFound},
		{"in use", http.StatusConflict, ports.ErrVolumeInUse},
		{"backend down", http.StatusServiceUnavailable, ports.ErrVolumeBackendUnavailable},
		{"status", http.StatusBadRequest, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
			})
			err := client.DeleteVolume(context.Background(), testActor(), "vol-1")
			if err == nil {
				t.Fatal("got nil error")
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestTransportAndBaseURLErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()
	client := New(url)
	if _, err := client.ListVolumes(context.Background(), testActor()); err == nil {
		t.Fatal("ListVolumes against a closed server: got nil error")
	}

	invalid := New("http://invalid host:8080")
	if _, err := invalid.CreateVolume(context.Background(), testActor(), volumekit.CreateVolumeRequest{}); err == nil {
		t.Fatal("CreateVolume: got nil error")
	}
	if _, err := invalid.ListVolumes(context.Background(), testActor()); err == nil {
		t.Fatal("ListVolumes: got nil error")
	}
	if _, err := invalid.GetVolume(context.Background(), testActor(), "vol-1"); err == nil {
		t.Fatal("GetVolume: got nil error")
	}
	if err := invalid.DeleteVolume(context.Background(), testActor(), "vol-1"); err == nil {
		t.Fatal("DeleteVolume: got nil error")
	}
}

func TestNewTrimsTrailingSlash(t *testing.T) {
	client := New("http://example.test/")
	if client.baseURL != "http://example.test" {
		t.Fatalf("unexpected base URL %q", client.baseURL)
	}
}
