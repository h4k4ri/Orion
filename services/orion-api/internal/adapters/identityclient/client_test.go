package identityclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/horizon/orion/libs/go/kit/httpx"
)

func TestValidate(t *testing.T) {
	var gotPath, gotToken, gotRequestID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotToken = r.Header.Get("X-Subject-Token")
		gotRequestID = r.Header.Get("X-Request-Id")
		_, _ = w.Write([]byte(`{"token":{"value":"tok-1","actor":{"user_id":"user-1","scope":{"type":"project","project_id":"proj-1"}}}}`))
	}))
	defer srv.Close()

	client := New(srv.URL + "/")
	ctx := httpx.WithRequestID(context.Background(), "req-test")
	token, err := client.Validate(ctx, "tok-1")
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if token.Value != "tok-1" || token.Actor.UserID != "user-1" || token.Actor.Scope.ProjectID != "proj-1" {
		t.Fatalf("unexpected token: %+v", token)
	}
	if gotPath != "/v1/auth/tokens" {
		t.Fatalf("unexpected path %q", gotPath)
	}
	if gotToken != "tok-1" {
		t.Fatalf("subject token not forwarded: %q", gotToken)
	}
	if gotRequestID != "req-test" {
		t.Fatalf("request id header: got %q, want req-test", gotRequestID)
	}
}

func TestValidateRejectsNonOKStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	if _, err := New(srv.URL).Validate(context.Background(), "stale"); err == nil {
		t.Fatal("got nil error for a 401 response")
	}
}

func TestValidateRejectsMalformedBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`not-json`))
	}))
	defer srv.Close()

	if _, err := New(srv.URL).Validate(context.Background(), "tok-1"); err == nil {
		t.Fatal("got nil error for a malformed body")
	}
}

func TestValidateTransportFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()

	if _, err := New(url).Validate(context.Background(), "tok-1"); err == nil {
		t.Fatal("got nil error against a closed server")
	}
	if _, err := New("http://invalid host:8080").Validate(context.Background(), "tok-1"); err == nil {
		t.Fatal("got nil error for an invalid base URL")
	}
}

func TestNewTrimsTrailingSlash(t *testing.T) {
	client := New("http://example.test/")
	if client.baseURL != "http://example.test" {
		t.Fatalf("unexpected base URL %q", client.baseURL)
	}
}
