package httpx

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type trackingBody struct {
	reader io.Reader
	closed bool
}

func (b *trackingBody) Read(p []byte) (int, error) {
	return b.reader.Read(p)
}

func (b *trackingBody) Close() error {
	b.closed = true
	return nil
}

func TestDecodeJSON(t *testing.T) {
	type payload struct {
		Name string `json:"name"`
	}

	body := &trackingBody{reader: strings.NewReader(`{"name":"orion"}`)}
	req := httptest.NewRequest(http.MethodPost, "/", body)

	var got payload
	if err := DecodeJSON(req, &got); err != nil {
		t.Fatalf("DecodeJSON: %v", err)
	}
	if got.Name != "orion" {
		t.Fatalf("decoded name = %q", got.Name)
	}
	if !body.closed {
		t.Fatal("request body was not closed")
	}
}

func TestDecodeJSONRejectsInvalidPayload(t *testing.T) {
	body := &trackingBody{reader: strings.NewReader(`{"name":`)}
	req := httptest.NewRequest(http.MethodPost, "/", body)

	var got struct {
		Name string `json:"name"`
	}
	if err := DecodeJSON(req, &got); err == nil {
		t.Fatal("expected error for truncated JSON")
	}
	if !body.closed {
		t.Fatal("request body was not closed on decode error")
	}
}

func TestWriteJSON(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteJSON(rec, http.StatusCreated, map[string]string{"id": "abc"})

	res := rec.Result()
	defer res.Body.Close()

	if res.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want %d", res.StatusCode, http.StatusCreated)
	}
	if got := res.Header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("content type = %q", got)
	}
	var decoded map[string]string
	if err := json.NewDecoder(res.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if decoded["id"] != "abc" {
		t.Fatalf("body = %v", decoded)
	}
}

func TestRequestIDMiddlewareUsesIncomingHeader(t *testing.T) {
	var seen string
	handler := RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = RequestIDFromContext(r.Context())
	}))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Request-Id", "req-inbound")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if seen != "req-inbound" {
		t.Fatalf("context request id = %q", seen)
	}
	if got := rec.Header().Get("X-Request-Id"); got != "req-inbound" {
		t.Fatalf("response request id = %q", got)
	}
}

func TestRequestIDMiddlewareGeneratesID(t *testing.T) {
	var seen string
	handler := RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = RequestIDFromContext(r.Context())
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	if !strings.HasPrefix(seen, "req_") || len(seen) <= len("req_") {
		t.Fatalf("generated request id = %q", seen)
	}
	if got := rec.Header().Get("X-Request-Id"); got != seen {
		t.Fatalf("header %q does not match context %q", got, seen)
	}
}

func TestRequestIDFromContextRejectsWrongType(t *testing.T) {
	ctx := context.WithValue(context.Background(), requestIDKey, 42)
	if got := RequestIDFromContext(ctx); got != "" {
		t.Fatalf("RequestIDFromContext = %q, want empty", got)
	}
}

func TestRequestIDFromContextOrNew(t *testing.T) {
	ctx := WithRequestID(context.Background(), "req-known")
	if got := RequestIDFromContextOrNew(ctx); got != "req-known" {
		t.Fatalf("existing id = %q", got)
	}

	generated := RequestIDFromContextOrNew(context.Background())
	if !strings.HasPrefix(generated, "req_") {
		t.Fatalf("generated id = %q", generated)
	}
}

func TestSetRequestIDHeader(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	SetRequestIDHeader(context.Background(), req)
	if got := req.Header.Get("X-Request-Id"); got != "" {
		t.Fatalf("header set without context id: %q", got)
	}

	ctx := WithRequestID(context.Background(), "req-header")
	SetRequestIDHeader(ctx, req)
	if got := req.Header.Get("X-Request-Id"); got != "req-header" {
		t.Fatalf("header = %q", got)
	}
}

func TestMethod(t *testing.T) {
	handler := Method(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}, http.MethodDelete)

	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodDelete, "/", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("allowed method status = %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("rejected method status = %d", rec.Code)
	}
	var envelope struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&envelope); err != nil {
		t.Fatalf("decode error envelope: %v", err)
	}
	if envelope.Error.Code != "method_not_allowed" {
		t.Fatalf("error code = %q", envelope.Error.Code)
	}
}
