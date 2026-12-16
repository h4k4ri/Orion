package placementclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/horizon/orion/services/orion-compute/internal/ports"
)

func TestSelectHostSuccess(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/selections/hosts" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		if payload["server_id"] != "srv-1" || payload["cell_id"] != "cell-1" {
			t.Errorf("unexpected payload: %#v", payload)
		}
		_, _ = w.Write([]byte(`{"selection":{"cell_id":"cell-1","host_id":"host-1"}}`))
	}))
	defer server.Close()

	selection, err := New(server.URL+"/").SelectHost(context.Background(), ports.SelectHostRequest{
		ServerID: "srv-1",
		CellID:   "cell-1",
		VCPUs:    2,
	})
	if err != nil {
		t.Fatalf("SelectHost returned error: %v", err)
	}
	if selection.CellID != "cell-1" || selection.HostID != "host-1" {
		t.Fatalf("unexpected selection: %#v", selection)
	}
}

func TestSelectHostMapsConflict(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
	}))
	defer server.Close()

	_, err := New(server.URL).SelectHost(context.Background(), ports.SelectHostRequest{})
	if err != ErrNoValidHost {
		t.Fatalf("expected ErrNoValidHost, got %v", err)
	}
}

func TestSelectHostRejectsUnexpectedStatus(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()

	_, err := New(server.URL).SelectHost(context.Background(), ports.SelectHostRequest{})
	if err == nil || err.Error() != "placement select failed with status 502" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestSelectHostRejectsInvalidJSON(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("{"))
	}))
	defer server.Close()

	_, err := New(server.URL).SelectHost(context.Background(), ports.SelectHostRequest{})
	if err == nil {
		t.Fatal("expected decode error")
	}
}

func TestSelectHostReportsTransportFailure(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()

	_, err := New(url).SelectHost(context.Background(), ports.SelectHostRequest{})
	if err == nil {
		t.Fatal("expected transport error")
	}
}

func TestSelectHostRejectsInvalidBaseURL(t *testing.T) {
	t.Parallel()

	client := &Client{baseURL: "http://%zz", client: http.DefaultClient}
	_, err := client.SelectHost(context.Background(), ports.SelectHostRequest{})
	if err == nil {
		t.Fatal("expected request construction error")
	}
}

func TestReleaseHostSuccess(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/allocations/release" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		if payload["host_id"] != "host-1" {
			t.Errorf("unexpected payload: %#v", payload)
		}
	}))
	defer server.Close()

	err := New(server.URL).ReleaseHost(context.Background(), ports.ReleaseHostRequest{
		ServerID: "srv-1",
		HostID:   "host-1",
		VCPUs:    1,
	})
	if err != nil {
		t.Fatalf("ReleaseHost returned error: %v", err)
	}
}

func TestReleaseHostRejectsUnexpectedStatus(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
	}))
	defer server.Close()

	err := New(server.URL).ReleaseHost(context.Background(), ports.ReleaseHostRequest{})
	if err == nil || err.Error() != "placement release failed with status 409" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestReleaseHostReportsTransportFailure(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()

	if err := New(url).ReleaseHost(context.Background(), ports.ReleaseHostRequest{}); err == nil {
		t.Fatal("expected transport error")
	}
}

func TestReleaseHostRejectsInvalidBaseURL(t *testing.T) {
	t.Parallel()

	client := &Client{baseURL: "http://%zz", client: http.DefaultClient}
	if err := client.ReleaseHost(context.Background(), ports.ReleaseHostRequest{}); err == nil {
		t.Fatal("expected request construction error")
	}
}

func TestGetHostSuccess(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/hosts/host-1" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"host":{"host_id":"host-1","node_agent_url":"http://agent","node_agent_grpc_url":"agent:50051","volume_host_agent_url":"http://volume","network_host_agent_url":"http://network"}}`))
	}))
	defer server.Close()

	host, err := New(server.URL).GetHost(context.Background(), "host-1")
	if err != nil {
		t.Fatalf("GetHost returned error: %v", err)
	}
	if host.HostID != "host-1" || host.NodeAgentGRPCURL != "agent:50051" || host.VolumeHostAgentURL != "http://volume" || host.NetworkHostAgentURL != "http://network" {
		t.Fatalf("unexpected host: %#v", host)
	}
}

func TestGetHostMapsNotFound(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "missing", http.StatusNotFound)
	}))
	defer server.Close()

	_, err := New(server.URL).GetHost(context.Background(), "missing")
	if err != ErrHostNotFound {
		t.Fatalf("expected ErrHostNotFound, got %v", err)
	}
}

func TestGetHostReportsUnexpectedStatusBody(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom\n"))
	}))
	defer server.Close()

	_, err := New(server.URL).GetHost(context.Background(), "host-1")
	if err == nil || !strings.Contains(err.Error(), "status 500: boom") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestGetHostRejectsInvalidJSON(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("{"))
	}))
	defer server.Close()

	_, err := New(server.URL).GetHost(context.Background(), "host-1")
	if err == nil {
		t.Fatal("expected decode error")
	}
}

func TestGetHostReportsTransportFailure(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()

	_, err := New(url).GetHost(context.Background(), "host-1")
	if err == nil {
		t.Fatal("expected transport error")
	}
}

func TestGetHostRejectsInvalidBaseURL(t *testing.T) {
	t.Parallel()

	client := &Client{baseURL: "http://%zz", client: http.DefaultClient}
	_, err := client.GetHost(context.Background(), "host-1")
	if err == nil {
		t.Fatal("expected request construction error")
	}
}
