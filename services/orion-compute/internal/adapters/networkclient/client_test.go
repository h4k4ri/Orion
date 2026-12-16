package networkclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	networkkit "github.com/horizon/orion/libs/go/kit/network"
	"github.com/horizon/orion/services/orion-compute/internal/ports"
)

func TestCreatePortSuccess(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/ports" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected content type: %s", r.Header.Get("Content-Type"))
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"port":{"id":"port-1","mac_address":"fa:16:3e:00:00:01"}}`))
	}))
	defer server.Close()

	port, err := New(server.URL+"/").CreatePort(context.Background(), networkkit.CreatePortRequest{
		ProjectID: "proj-1",
		NetworkID: "net-1",
	})
	if err != nil {
		t.Fatalf("CreatePort returned error: %v", err)
	}
	if port.ID != "port-1" || port.MACAddress != "fa:16:3e:00:00:01" {
		t.Fatalf("unexpected port: %#v", port)
	}
}

func TestCreatePortStatusMapping(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		status     int
		body       string
		wantErr    error
		wantErrMsg string
	}{
		{name: "network not found", status: http.StatusNotFound, body: `{"error":{"code":"network_not_found"}}`, wantErr: ports.ErrNetworkNotFound},
		{name: "not found other code", status: http.StatusNotFound, body: `{"error":{"code":"other"}}`, wantErrMsg: "network create port failed with status 404"},
		{name: "not found invalid envelope", status: http.StatusNotFound, body: `{`, wantErrMsg: "network create port failed with status 404"},
		{name: "backend unavailable", status: http.StatusServiceUnavailable, body: `{"error":{"code":"backend_unavailable"}}`, wantErr: ports.ErrNetworkBackendUnavailable},
		{name: "service unavailable other code", status: http.StatusServiceUnavailable, body: `{"error":{"code":"other"}}`, wantErrMsg: "network create port failed with status 503"},
		{name: "service unavailable invalid envelope", status: http.StatusServiceUnavailable, body: `{`, wantErrMsg: "network create port failed with status 503"},
		{name: "bad request", status: http.StatusBadRequest, wantErrMsg: "network create port failed with status 400"},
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

			_, err := New(server.URL).CreatePort(context.Background(), networkkit.CreatePortRequest{})
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("expected %v, got %v", tt.wantErr, err)
				}
				return
			}
			if err == nil || err.Error() != tt.wantErrMsg {
				t.Fatalf("expected %q, got %v", tt.wantErrMsg, err)
			}
		})
	}
}

func TestCreatePortRejectsInvalidResponseBody(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("{"))
	}))
	defer server.Close()

	_, err := New(server.URL).CreatePort(context.Background(), networkkit.CreatePortRequest{})
	if err == nil {
		t.Fatal("expected decode error")
	}
}

func TestCreatePortReportsTransportFailure(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()

	_, err := New(url).CreatePort(context.Background(), networkkit.CreatePortRequest{})
	if err == nil {
		t.Fatal("expected transport error")
	}
}

func TestCreatePortRejectsInvalidBaseURL(t *testing.T) {
	t.Parallel()

	client := &Client{baseURL: "http://%zz", client: http.DefaultClient}
	_, err := client.CreatePort(context.Background(), networkkit.CreatePortRequest{})
	if err == nil {
		t.Fatal("expected request construction error")
	}
}

func TestDeletePortSuccess(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/v1/ports/port-1" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	if err := New(server.URL).DeletePort(context.Background(), "port-1"); err != nil {
		t.Fatalf("DeletePort returned error: %v", err)
	}
}

func TestDeletePortStatusMapping(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		status     int
		body       string
		wantErr    error
		wantErrMsg string
	}{
		{name: "not found", status: http.StatusNotFound, wantErr: ports.ErrNetworkNotFound},
		{name: "backend unavailable", status: http.StatusServiceUnavailable, body: `{"error":{"code":"backend_unavailable"}}`, wantErr: ports.ErrNetworkBackendUnavailable},
		{name: "service unavailable other code", status: http.StatusServiceUnavailable, body: `{"error":{"code":"other"}}`, wantErrMsg: "network delete port failed with status 503"},
		{name: "service unavailable invalid envelope", status: http.StatusServiceUnavailable, body: `{`, wantErrMsg: "network delete port failed with status 503"},
		{name: "bad request", status: http.StatusBadRequest, wantErrMsg: "network delete port failed with status 400"},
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

			err := New(server.URL).DeletePort(context.Background(), "port-1")
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("expected %v, got %v", tt.wantErr, err)
				}
				return
			}
			if err == nil || err.Error() != tt.wantErrMsg {
				t.Fatalf("expected %q, got %v", tt.wantErrMsg, err)
			}
		})
	}
}

func TestDeletePortReportsTransportFailure(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()

	if err := New(url).DeletePort(context.Background(), "port-1"); err == nil {
		t.Fatal("expected transport error")
	}
}

func TestDeletePortRejectsInvalidBaseURL(t *testing.T) {
	t.Parallel()

	client := &Client{baseURL: "http://%zz", client: http.DefaultClient}
	if err := client.DeletePort(context.Background(), "port-1"); err == nil {
		t.Fatal("expected request construction error")
	}
}
