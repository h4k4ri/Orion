package imageclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/horizon/orion/libs/go/kit/httpx"
	"github.com/horizon/orion/services/orion-compute/internal/ports"
)

func TestGetImageSuccessPropagatesRequestID(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/images/img-1" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.Header.Get("X-Request-Id") != "req-1" {
			t.Errorf("missing request id header: %q", r.Header.Get("X-Request-Id"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"image":{"id":"img-1","min_disk_gb":2,"path":"/images/img-1.qcow2"}}`))
	}))
	defer server.Close()

	client := New(server.URL + "/")
	img, err := client.GetImage(httpx.WithRequestID(context.Background(), "req-1"), "img-1")
	if err != nil {
		t.Fatalf("GetImage returned error: %v", err)
	}
	if img.ID != "img-1" || img.MinDiskGB != 2 || img.Path != "/images/img-1.qcow2" {
		t.Fatalf("unexpected image: %#v", img)
	}
}

func TestGetImageMapsNotFound(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "missing", http.StatusNotFound)
	}))
	defer server.Close()

	_, err := New(server.URL).GetImage(context.Background(), "missing")
	if !errors.Is(err, ports.ErrImageNotFound) {
		t.Fatalf("expected ErrImageNotFound, got %v", err)
	}
}

func TestGetImageRejectsUnexpectedStatus(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()

	_, err := New(server.URL).GetImage(context.Background(), "img-1")
	if err == nil || err.Error() != "image lookup failed with status 502" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestGetImageRejectsInvalidJSON(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{"))
	}))
	defer server.Close()

	_, err := New(server.URL).GetImage(context.Background(), "img-1")
	if err == nil {
		t.Fatal("expected decode error")
	}
}

func TestGetImageReportsTransportFailure(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()

	_, err := New(url).GetImage(context.Background(), "img-1")
	if err == nil {
		t.Fatal("expected transport error")
	}
}

func TestGetImageRejectsInvalidBaseURL(t *testing.T) {
	t.Parallel()

	client := &Client{baseURL: "http://%zz", client: http.DefaultClient}
	_, err := client.GetImage(context.Background(), "img-1")
	if err == nil {
		t.Fatal("expected request construction error")
	}
}
