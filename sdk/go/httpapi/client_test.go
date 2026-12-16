package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

func TestClientGetDecodesJSONAndSendsToken(t *testing.T) {
	var (
		method, path, accept, token string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		path = r.URL.Path
		accept = r.Header.Get("Accept")
		token = r.Header.Get("X-Auth-Token")
		WriteJSON(w, http.StatusOK, map[string]string{"id": "vol-1"})
	}))
	defer srv.Close()

	c := New(srv.URL+"/api/", "secret")
	var out map[string]string
	if err := c.Get(context.Background(), "volumes/vol-1", &out); err != nil {
		t.Fatalf("get: %v", err)
	}
	if method != http.MethodGet || path != "/volumes/vol-1" {
		t.Fatalf("unexpected request %s %s", method, path)
	}
	if accept != "application/json" {
		t.Fatalf("unexpected accept header %q", accept)
	}
	if token != "secret" {
		t.Fatalf("unexpected auth token %q", token)
	}
	if out["id"] != "vol-1" {
		t.Fatalf("unexpected body %#v", out)
	}
}

func TestClientWritesJSONBodyAndStatus(t *testing.T) {
	var (
		method      string
		contentType string
		body        map[string]interface{}
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		contentType = r.Header.Get("Content-Type")
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "")
	var out map[string]interface{}
	if err := c.Post(context.Background(), "/volumes", map[string]string{"name": "data"}, &out); err != nil {
		t.Fatalf("post: %v", err)
	}
	if method != http.MethodPost || contentType != "application/json" {
		t.Fatalf("unexpected request %s content-type %q", method, contentType)
	}
	if body["name"] != "data" {
		t.Fatalf("unexpected request body %#v", body)
	}
	if out["ok"] != true {
		t.Fatalf("unexpected response body %#v", out)
	}
}

func TestClientPutPatchDeleteMethods(t *testing.T) {
	seen := make(map[string]int)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen[r.Method]++
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := New(srv.URL, "")
	ctx := context.Background()
	if err := c.Put(ctx, "/volumes/1", map[string]string{"size": "1"}, nil); err != nil {
		t.Fatalf("put: %v", err)
	}
	if err := c.Patch(ctx, "/volumes/1", map[string]string{"size": "2"}, nil); err != nil {
		t.Fatalf("patch: %v", err)
	}
	if err := c.Delete(ctx, "/volumes/1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete} {
		if seen[method] != 1 {
			t.Fatalf("expected one %s request, got %d", method, seen[method])
		}
	}
}

func TestClientReturnsStatusErrorWithBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "quota exceeded", http.StatusTooManyRequests)
	}))
	defer srv.Close()

	err := New(srv.URL, "").Get(context.Background(), "/volumes", nil)
	if err == nil || !strings.Contains(err.Error(), "429") || !strings.Contains(err.Error(), "quota exceeded") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestClientRejectsMissingEndpoint(t *testing.T) {
	var nilClient *Client
	if err := nilClient.Get(context.Background(), "/x", nil); err == nil {
		t.Fatal("expected error for nil client")
	}
	if err := (&Client{}).Get(context.Background(), "/x", nil); err == nil {
		t.Fatal("expected error for empty base URL")
	}
	if err := New("http://[::1]:namedport", "").Get(context.Background(), "/x", nil); err == nil {
		t.Fatal("expected error for invalid base URL")
	}
	if err := New("http://example.com", "").Get(context.Background(), "%zz", nil); err == nil {
		t.Fatal("expected error for invalid path")
	}
	if err := New("http://example.com", "").Do(context.Background(), "BAD METHOD", "/x", nil, nil); err == nil {
		t.Fatal("expected error for invalid method")
	}
}

func TestClientEncodeAndDecodeErrors(t *testing.T) {
	if err := New("http://example.com", "").Post(context.Background(), "/x", make(chan int), nil); err == nil {
		t.Fatal("expected encode error")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not-json"))
	}))
	defer srv.Close()

	var out map[string]interface{}
	if err := New(srv.URL, "").Get(context.Background(), "/x", &out); err == nil {
		t.Fatal("expected decode error")
	}
}

func TestClientRoundTripFailureAndReadFailure(t *testing.T) {
	transportErr := errors.New("connection reset")
	c := &Client{
		BaseURL:    "http://example.com",
		HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, transportErr })},
	}
	if err := c.Get(context.Background(), "/x", nil); err == nil || !errors.Is(err, transportErr) {
		t.Fatalf("expected transport error, got %v", err)
	}

	readErrClient := &Client{
		BaseURL: "http://example.com",
		HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     "200 OK",
				Body:       io.NopCloser(failingReader{}),
				Header:     make(http.Header),
			}, nil
		})},
	}
	if err := readErrClient.Get(context.Background(), "/x", nil); err == nil || !strings.Contains(err.Error(), "read backend API response") {
		t.Fatalf("expected read error, got %v", err)
	}
}

func TestClientUsesDefaultHTTPClientWhenUnset(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL}
	var out map[string]interface{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Get(ctx, "/x", &out); err != nil {
		t.Fatalf("get: %v", err)
	}
	if out["ok"] != true {
		t.Fatalf("unexpected body %#v", out)
	}
}
