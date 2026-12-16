package placementclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/horizon/orion/services/orion-volume/internal/ports"
)

func TestGetHost(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/hosts/host-a" {
			t.Fatalf("unexpected path %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"host":{"host_id":"host-a","cell_id":"cell-a","enabled":true,"drained":false,"volume_host_agent_url":"grpc://host-a:50055"}}`))
	}))
	defer server.Close()

	client := New(server.URL + "/")
	host, err := client.GetHost(context.Background(), "host-a")
	if err != nil {
		t.Fatalf("GetHost: %v", err)
	}
	if host.HostID != "host-a" || host.CellID != "cell-a" || !host.Enabled || host.Drained || host.VolumeHostAgentURL != "grpc://host-a:50055" {
		t.Fatalf("unexpected host: %#v", host)
	}
}

func TestGetHostErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"not found", http.StatusNotFound, `{}`},
		{"server error", http.StatusInternalServerError, "boom"},
		{"invalid json", http.StatusOK, `{`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			_, err := New(server.URL).GetHost(context.Background(), "host-a")
			if err == nil {
				t.Fatal("expected error")
			}
			if tc.status == http.StatusNotFound && !errors.Is(err, ErrHostNotFound) {
				t.Fatalf("expected ErrHostNotFound, got %v", err)
			}
		})
	}
}

func TestListHosts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"hosts":[{"host_id":"host-a","cell_id":"cell-a","enabled":true},{"host_id":"host-b","drained":true}]}`))
	}))
	defer server.Close()

	hosts, err := New(server.URL).ListHosts(context.Background())
	if err != nil {
		t.Fatalf("ListHosts: %v", err)
	}
	if len(hosts) != 2 || hosts[0].HostID != "host-a" || !hosts[1].Drained {
		t.Fatalf("unexpected hosts: %#v", hosts)
	}
}

func TestListHostsErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer server.Close()
	if _, err := New(server.URL).ListHosts(context.Background()); err == nil {
		t.Fatal("expected status error")
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{`))
	}))
	defer bad.Close()
	if _, err := New(bad.URL).ListHosts(context.Background()); err == nil {
		t.Fatal("expected decode error")
	}
}

func TestSelectHost(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/selections/hosts" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"selection":{"cell_id":"cell-a","host_id":"host-a"}}`))
	}))
	defer server.Close()

	selection, err := New(server.URL).SelectHost(context.Background(), ports.SelectHostRequest{ServerID: "srv-1", DiskGB: 10, RequireVolumeHostAgent: true})
	if err != nil {
		t.Fatalf("SelectHost: %v", err)
	}
	if selection.HostID != "host-a" || selection.CellID != "cell-a" {
		t.Fatalf("unexpected selection: %#v", selection)
	}
}

func TestSelectHostErrors(t *testing.T) {
	conflict := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
	}))
	defer conflict.Close()
	if _, err := New(conflict.URL).SelectHost(context.Background(), ports.SelectHostRequest{}); !errors.Is(err, ErrNoValidHost) {
		t.Fatalf("expected ErrNoValidHost, got %v", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer server.Close()
	if _, err := New(server.URL).SelectHost(context.Background(), ports.SelectHostRequest{}); err == nil {
		t.Fatal("expected status error")
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{`))
	}))
	defer bad.Close()
	if _, err := New(bad.URL).SelectHost(context.Background(), ports.SelectHostRequest{}); err == nil {
		t.Fatal("expected decode error")
	}
}

func TestReleaseHost(t *testing.T) {
	released := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/allocations/release" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		released = true
		_, _ = w.Write([]byte(`{"status":"released"}`))
	}))
	defer server.Close()

	if err := New(server.URL).ReleaseHost(context.Background(), ports.ReleaseHostRequest{ServerID: "srv-1", HostID: "host-a", DiskGB: 10}); err != nil {
		t.Fatalf("ReleaseHost: %v", err)
	}
	if !released {
		t.Fatal("expected release call")
	}
}

func TestReleaseHostError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer server.Close()
	if err := New(server.URL).ReleaseHost(context.Background(), ports.ReleaseHostRequest{}); err == nil {
		t.Fatal("expected status error")
	}
}

func TestClientFailureToBuildRequest(t *testing.T) {
	client := New("http://bad host")
	if _, err := client.GetHost(context.Background(), "host-a"); err == nil {
		t.Fatal("expected request construction error")
	}
	if _, err := client.ListHosts(context.Background()); err == nil {
		t.Fatal("expected request construction error")
	}
	if _, err := client.SelectHost(context.Background(), ports.SelectHostRequest{}); err == nil {
		t.Fatal("expected request construction error")
	}
	if err := client.ReleaseHost(context.Background(), ports.ReleaseHostRequest{}); err == nil {
		t.Fatal("expected request construction error")
	}
}
