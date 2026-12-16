package volumeclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	volumekit "github.com/horizon/orion/libs/go/kit/volume"
	"github.com/horizon/orion/services/orion-compute/internal/ports"
)

func TestGetVolumeSuccess(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/volumes/vol-1" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"volume":{"id":"vol-1","size_gb":10}}`))
	}))
	defer server.Close()

	volume, err := New(server.URL+"/").GetVolume(context.Background(), "vol-1")
	if err != nil {
		t.Fatalf("GetVolume returned error: %v", err)
	}
	if volume.ID != "vol-1" || volume.SizeGB != 10 {
		t.Fatalf("unexpected volume: %#v", volume)
	}
}

func TestGetVolumeErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		status  int
		body    string
		wantErr error
		wantMsg string
	}{
		{name: "not found", status: http.StatusNotFound, wantErr: ports.ErrVolumeNotFound},
		{name: "unexpected status", status: http.StatusInternalServerError, wantMsg: "volume get failed with status 500"},
		{name: "invalid body", status: http.StatusOK, body: "{"},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()

			_, err := New(server.URL).GetVolume(context.Background(), "vol-1")
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("expected %v, got %v", tt.wantErr, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			if tt.wantMsg != "" && err.Error() != tt.wantMsg {
				t.Fatalf("expected %q, got %v", tt.wantMsg, err)
			}
		})
	}
}

func TestGetVolumeRejectsInvalidBaseURL(t *testing.T) {
	t.Parallel()

	client := &Client{baseURL: "http://%zz", client: http.DefaultClient}
	if _, err := client.GetVolume(context.Background(), "vol-1"); err == nil {
		t.Fatal("expected request construction error")
	}
}

func TestGetVolumeReportsTransportFailure(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()

	if _, err := New(url).GetVolume(context.Background(), "vol-1"); err == nil {
		t.Fatal("expected transport error")
	}
}

func TestCreateVolumeSuccess(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/volumes" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"volume":{"id":"vol-1","size_gb":5}}`))
	}))
	defer server.Close()

	volume, err := New(server.URL).CreateVolume(context.Background(), volumekit.CreateVolumeRequest{
		ProjectID: "proj-1",
		Name:      "vol",
		SizeGB:    5,
	})
	if err != nil {
		t.Fatalf("CreateVolume returned error: %v", err)
	}
	if volume.ID != "vol-1" {
		t.Fatalf("unexpected volume: %#v", volume)
	}
}

func TestCreateVolumeErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		status  int
		body    string
		wantErr error
		wantMsg string
	}{
		{name: "backend unavailable", status: http.StatusServiceUnavailable, wantErr: ports.ErrVolumeBackendUnavailable},
		{name: "unexpected status", status: http.StatusBadRequest, wantMsg: "volume create failed with status 400"},
		{name: "invalid body", status: http.StatusCreated, body: "{"},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()

			_, err := New(server.URL).CreateVolume(context.Background(), volumekit.CreateVolumeRequest{})
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("expected %v, got %v", tt.wantErr, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			if tt.wantMsg != "" && err.Error() != tt.wantMsg {
				t.Fatalf("expected %q, got %v", tt.wantMsg, err)
			}
		})
	}
}

func TestCreateVolumeRejectsInvalidBaseURL(t *testing.T) {
	t.Parallel()

	client := &Client{baseURL: "http://%zz", client: http.DefaultClient}
	if _, err := client.CreateVolume(context.Background(), volumekit.CreateVolumeRequest{}); err == nil {
		t.Fatal("expected request construction error")
	}
}

func TestCreateVolumeReportsTransportFailure(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()

	if _, err := New(url).CreateVolume(context.Background(), volumekit.CreateVolumeRequest{}); err == nil {
		t.Fatal("expected transport error")
	}
}

func TestDeleteVolumeSuccess(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/v1/volumes/vol-1" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	if err := New(server.URL).DeleteVolume(context.Background(), "vol-1"); err != nil {
		t.Fatalf("DeleteVolume returned error: %v", err)
	}
}

func TestDeleteVolumeErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		status  int
		wantErr error
		wantMsg string
	}{
		{name: "not found", status: http.StatusNotFound, wantErr: ports.ErrVolumeNotFound},
		{name: "in use", status: http.StatusConflict, wantErr: ports.ErrVolumeInUse},
		{name: "backend unavailable", status: http.StatusServiceUnavailable, wantErr: ports.ErrVolumeBackendUnavailable},
		{name: "unexpected status", status: http.StatusBadRequest, wantMsg: "volume delete failed with status 400"},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
			}))
			defer server.Close()

			err := New(server.URL).DeleteVolume(context.Background(), "vol-1")
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("expected %v, got %v", tt.wantErr, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			if tt.wantMsg != "" && err.Error() != tt.wantMsg {
				t.Fatalf("expected %q, got %v", tt.wantMsg, err)
			}
		})
	}
}

func TestDeleteVolumeRejectsInvalidBaseURL(t *testing.T) {
	t.Parallel()

	client := &Client{baseURL: "http://%zz", client: http.DefaultClient}
	if err := client.DeleteVolume(context.Background(), "vol-1"); err == nil {
		t.Fatal("expected request construction error")
	}
}

func TestDeleteVolumeReportsTransportFailure(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()

	if err := New(url).DeleteVolume(context.Background(), "vol-1"); err == nil {
		t.Fatal("expected transport error")
	}
}

func TestAttachVolumeSuccess(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/volumes/vol-1/attach" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"volume":{"id":"vol-1","attached_server_id":"srv-1"}}`))
	}))
	defer server.Close()

	volume, err := New(server.URL).AttachVolume(context.Background(), "vol-1", "srv-1", "host-1")
	if err != nil {
		t.Fatalf("AttachVolume returned error: %v", err)
	}
	if volume.AttachedServerID != "srv-1" {
		t.Fatalf("unexpected volume: %#v", volume)
	}
}

func TestAttachVolumeErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		status  int
		body    string
		wantErr error
		wantMsg string
	}{
		{name: "not found", status: http.StatusNotFound, wantErr: ports.ErrVolumeNotFound},
		{name: "in use", status: http.StatusConflict, body: `{"error":{"code":"volume_in_use"}}`, wantErr: ports.ErrVolumeInUse},
		{name: "conflict other code", status: http.StatusConflict, body: `{"error":{"code":"other"}}`, wantMsg: "volume attach failed with status 409"},
		{name: "conflict invalid envelope", status: http.StatusConflict, body: `{`, wantMsg: "volume attach failed with status 409"},
		{name: "unexpected status", status: http.StatusInternalServerError, wantMsg: "volume attach failed with status 500"},
		{name: "invalid body", status: http.StatusOK, body: `{`},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()

			_, err := New(server.URL).AttachVolume(context.Background(), "vol-1", "srv-1", "host-1")
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("expected %v, got %v", tt.wantErr, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			if tt.wantMsg != "" && err.Error() != tt.wantMsg {
				t.Fatalf("expected %q, got %v", tt.wantMsg, err)
			}
		})
	}
}

func TestAttachVolumeRejectsInvalidBaseURL(t *testing.T) {
	t.Parallel()

	client := &Client{baseURL: "http://%zz", client: http.DefaultClient}
	if _, err := client.AttachVolume(context.Background(), "vol-1", "srv-1", "host-1"); err == nil {
		t.Fatal("expected request construction error")
	}
}

func TestAttachVolumeReportsTransportFailure(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()

	if _, err := New(url).AttachVolume(context.Background(), "vol-1", "srv-1", "host-1"); err == nil {
		t.Fatal("expected transport error")
	}
}

func TestDetachVolumeSuccess(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/volumes/vol-1/detach" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"volume":{"id":"vol-1","status":"available"}}`))
	}))
	defer server.Close()

	volume, err := New(server.URL).DetachVolume(context.Background(), "vol-1")
	if err != nil {
		t.Fatalf("DetachVolume returned error: %v", err)
	}
	if volume.Status != "available" {
		t.Fatalf("unexpected volume: %#v", volume)
	}
}

func TestDetachVolumeErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		status  int
		body    string
		wantErr error
		wantMsg string
	}{
		{name: "not found", status: http.StatusNotFound, wantErr: ports.ErrVolumeNotFound},
		{name: "not attached", status: http.StatusConflict, body: `{"error":{"code":"volume_not_attached"}}`, wantErr: ports.ErrVolumeNotAttached},
		{name: "conflict other code", status: http.StatusConflict, body: `{"error":{"code":"other"}}`, wantMsg: "volume detach failed with status 409"},
		{name: "conflict invalid envelope", status: http.StatusConflict, body: `{`, wantMsg: "volume detach failed with status 409"},
		{name: "unexpected status", status: http.StatusInternalServerError, wantMsg: "volume detach failed with status 500"},
		{name: "invalid body", status: http.StatusOK, body: `{`},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()

			_, err := New(server.URL).DetachVolume(context.Background(), "vol-1")
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("expected %v, got %v", tt.wantErr, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			if tt.wantMsg != "" && err.Error() != tt.wantMsg {
				t.Fatalf("expected %q, got %v", tt.wantMsg, err)
			}
		})
	}
}

func TestDetachVolumeRejectsInvalidBaseURL(t *testing.T) {
	t.Parallel()

	client := &Client{baseURL: "http://%zz", client: http.DefaultClient}
	if _, err := client.DetachVolume(context.Background(), "vol-1"); err == nil {
		t.Fatal("expected request construction error")
	}
}

func TestDetachVolumeReportsTransportFailure(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()

	if _, err := New(url).DetachVolume(context.Background(), "vol-1"); err == nil {
		t.Fatal("expected transport error")
	}
}
