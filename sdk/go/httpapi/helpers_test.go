package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func decodeResponse(t *testing.T, rec *httptest.ResponseRecorder) Response {
	t.Helper()
	var resp Response
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return resp
}

func TestWriteSuccessAndError(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteSuccess(rec, http.StatusCreated, map[string]string{"id": "1"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("unexpected status %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("unexpected content type %q", ct)
	}
	resp := decodeResponse(t, rec)
	if !resp.Success || resp.Data == nil || resp.Error != nil {
		t.Fatalf("unexpected success response %#v", resp)
	}

	rec = httptest.NewRecorder()
	WriteError(rec, http.StatusBadRequest, "INVALID", "bad input")
	resp = decodeResponse(t, rec)
	if resp.Success || resp.Error == nil || resp.Error.Code != "INVALID" || resp.Error.Message != "bad input" {
		t.Fatalf("unexpected error response %#v", resp)
	}
}

func TestWritePaginatedHasMore(t *testing.T) {
	cases := []struct {
		page, pageSize, total int
		want                  bool
	}{
		{page: 1, pageSize: 10, total: 25, want: true},
		{page: 3, pageSize: 10, total: 25, want: false},
		{page: 2, pageSize: 5, total: 10, want: false},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		WritePaginated(rec, []string{"a"}, tc.total, tc.page, tc.pageSize)
		var resp PaginatedResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp.HasMore != tc.want || resp.Total != tc.total || resp.Page != tc.page || resp.PageSize != tc.pageSize {
			t.Fatalf("unexpected pagination for %+v: %+v", tc, resp)
		}
	}
}

func TestWrapHandler(t *testing.T) {
	rec := httptest.NewRecorder()
	WrapHandler(func(context.Context, http.ResponseWriter, *http.Request) error {
		return nil
	}, nil)(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("unexpected response %d %q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	WrapHandler(func(context.Context, http.ResponseWriter, *http.Request) error {
		return errors.New("boom")
	}, nil)(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("unexpected status %d", rec.Code)
	}
	if resp := decodeResponse(t, rec); resp.Error == nil || resp.Error.Code != "INTERNAL_ERROR" || resp.Error.Message != "boom" {
		t.Fatalf("unexpected error payload %#v", resp)
	}

	rec = httptest.NewRecorder()
	WrapHandler(func(context.Context, http.ResponseWriter, *http.Request) error {
		return errors.New("missing")
	}, func(context.Context, error) (int, *ErrorInfo) {
		return http.StatusNotFound, &ErrorInfo{Code: "NOT_FOUND", Message: "missing"}
	})(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unexpected status %d", rec.Code)
	}
	if resp := decodeResponse(t, rec); resp.Error == nil || resp.Error.Code != "NOT_FOUND" {
		t.Fatalf("unexpected error payload %#v", resp)
	}
}

func TestParseJSONBody(t *testing.T) {
	if body, err := ParseJSONBody(&http.Request{}); err != nil || body != nil {
		t.Fatalf("unexpected nil-body result %q %v", body, err)
	}
	if body, err := ParseJSONBody(httptest.NewRequest(http.MethodPost, "/", nil)); err != nil || len(body) != 0 {
		t.Fatalf("unexpected empty-body result %q %v", body, err)
	}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"a":1}`))
	body, err := ParseJSONBody(req)
	if err != nil || string(body) != `{"a":1}` {
		t.Fatalf("unexpected body %q err %v", body, err)
	}
}

func TestPathAndQueryHelpers(t *testing.T) {
	router := chi.NewRouter()
	router.Get("/volumes/{id}", func(w http.ResponseWriter, r *http.Request) {
		if got := GetPathParam(r, "id"); got != "vol-1" {
			t.Errorf("unexpected path param %q", got)
		}
		if got := GetQueryParam(r, "expand"); got != "true" {
			t.Errorf("unexpected query param %q", got)
		}
	})
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/volumes/vol-1?expand=true", nil))

	req := httptest.NewRequest(http.MethodGet, "/?limit=25&expand=yes&unknown=abc", nil)
	if got := GetQueryInt(req, "limit", 10); got != 25 {
		t.Fatalf("unexpected limit %d", got)
	}
	if got := GetQueryInt(req, "missing", 10); got != 10 {
		t.Fatalf("unexpected default limit %d", got)
	}
	if got := GetQueryInt(req, "unknown", 7); got != 7 {
		t.Fatalf("unexpected limit for non-numeric value %d", got)
	}

	truthy := []string{"true", "1", "yes"}
	for _, val := range truthy {
		req := httptest.NewRequest(http.MethodGet, "/?flag="+val, nil)
		if !GetQueryBool(req, "flag", false) {
			t.Fatalf("expected %q to be true", val)
		}
	}
	falsy := []string{"false", "0", "no"}
	for _, val := range falsy {
		req := httptest.NewRequest(http.MethodGet, "/?flag="+val, nil)
		if GetQueryBool(req, "flag", true) {
			t.Fatalf("expected %q to be false", val)
		}
	}
	req = httptest.NewRequest(http.MethodGet, "/?flag=maybe", nil)
	if GetQueryBool(req, "flag", true) != true {
		t.Fatal("expected default value for unrecognized boolean")
	}
	if GetQueryBool(httptest.NewRequest(http.MethodGet, "/", nil), "flag", false) != false {
		t.Fatal("expected default value for missing boolean")
	}
}

func TestChainAppliesMiddlewareInOrder(t *testing.T) {
	var order []string
	middleware := func(name string) Middleware {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				order = append(order, name)
				next.ServeHTTP(w, r)
			})
		}
	}
	handler := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		order = append(order, "handler")
	}), middleware("first"), middleware("second"))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if strings.Join(order, ",") != "first,second,handler" {
		t.Fatalf("unexpected order %v", order)
	}
}

func TestRecoveryMiddleware(t *testing.T) {
	handler := RecoveryMiddleware()(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("unexpected status %d", rec.Code)
	}
	if resp := decodeResponse(t, rec); resp.Error == nil || resp.Error.Code != "PANIC" {
		t.Fatalf("unexpected error payload %#v", resp)
	}
}

func TestRequestIDMiddleware(t *testing.T) {
	var seen string
	handler := RequestIDMiddleware("X-Request-ID")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen, _ = r.Context().Value("request_id").(string)
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if len(seen) != 20 || !strings.HasPrefix(seen, "req-") {
		t.Fatalf("expected generated request id, got %q", seen)
	}

	var header string
	handler = RequestIDMiddleware("X-Request-ID")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header = w.Header().Get("X-Request-ID")
		seen, _ = r.Context().Value("request_id").(string)
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Request-ID", "req-abc")
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if header != "req-abc" || seen != "req-abc" {
		t.Fatalf("expected provided request id, got header=%q context=%q", header, seen)
	}
}

func TestRequestIDContextHelpers(t *testing.T) {
	if got := generateRequestID(); len(got) != 20 || !strings.HasPrefix(got, "req-") {
		t.Fatalf("unexpected generated id %q", got)
	}
	if got := randomString(5); got != "abcde" {
		t.Fatalf("unexpected random string %q", got)
	}
	ctx := context.WithValue(context.Background(), requestIDKey, "req-xyz")
	if got := getRequestIDFromContext(ctx); got != "req-xyz" {
		t.Fatalf("unexpected request id %q", got)
	}
	if got := getRequestIDFromContext(context.Background()); got != "" {
		t.Fatalf("expected empty request id, got %q", got)
	}
}

func TestContentTypeJSON(t *testing.T) {
	var called bool
	handler := ContentTypeJSON()(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}")))
	if rec.Code != http.StatusUnsupportedMediaType || called {
		t.Fatalf("expected unsupported media type, got %d called=%v", rec.Code, called)
	}
	if resp := decodeResponse(t, rec); resp.Error == nil || resp.Error.Code != "INVALID_CONTENT_TYPE" {
		t.Fatalf("unexpected error payload %#v", resp)
	}

	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if !called {
		t.Fatal("expected handler to be called for JSON content type")
	}

	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		called = false
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(method, "/", nil))
		if !called {
			t.Fatalf("expected %s request to bypass content-type check", method)
		}
	}
}
