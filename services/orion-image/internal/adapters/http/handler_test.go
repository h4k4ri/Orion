package httpadapter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/horizon/orion/libs/go/kit/apierror"
	"github.com/horizon/orion/libs/go/kit/image"
	"github.com/horizon/orion/services/orion-image/internal/application"
)

type fakeService struct {
	list         []image.Image
	getResult    image.Image
	getErr       error
	createResult image.Image
	createErr    error
	uploadResult image.Image
	uploadErr    error
	deleteErr    error
}

func (f *fakeService) ListImages(context.Context) []image.Image { return f.list }

func (f *fakeService) GetImage(context.Context, string) (image.Image, error) {
	return f.getResult, f.getErr
}

func (f *fakeService) CreateImage(context.Context, image.Image) (image.Image, error) {
	return f.createResult, f.createErr
}

func (f *fakeService) UploadImage(context.Context, string, io.Reader) (image.Image, error) {
	return f.uploadResult, f.uploadErr
}

func (f *fakeService) DeleteImage(context.Context, string) error { return f.deleteErr }

func newHandler(service ImageService) http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewHandler(logger, service).Routes()
}

func request(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeEnvelope(t *testing.T, rec *httptest.ResponseRecorder) apierror.Envelope {
	t.Helper()
	var envelope apierror.Envelope
	if err := json.NewDecoder(rec.Body).Decode(&envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	return envelope
}

func TestHealthAndReady(t *testing.T) {
	h := newHandler(&fakeService{})

	for _, path := range []string{"/healthz", "/readyz"} {
		rec := request(h, http.MethodGet, path, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", path, rec.Code)
		}
		var payload map[string]string
		if err := json.NewDecoder(rec.Body).Decode(&payload); err != nil {
			t.Fatalf("%s decode: %v", path, err)
		}
		if payload["status"] == "" {
			t.Fatalf("%s payload = %#v", path, payload)
		}
	}
}

func TestListImages(t *testing.T) {
	h := newHandler(&fakeService{list: []image.Image{{ID: "img_1", Name: "one"}}})
	rec := request(h, http.MethodGet, "/v1/images/", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var payload struct {
		Images []image.Image `json:"images"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Images) != 1 || payload.Images[0].ID != "img_1" {
		t.Fatalf("images = %#v", payload.Images)
	}
}

func TestCreateImage(t *testing.T) {
	h := newHandler(&fakeService{createResult: image.Image{ID: "img_1", Name: "one"}})

	if rec := request(h, http.MethodPost, "/v1/images/", `{`); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid json status = %d", rec.Code)
	}
	if envelope := decodeEnvelope(t, request(h, http.MethodPost, "/v1/images/", `{`)); envelope.Error.Code != "invalid_request" {
		t.Fatalf("code = %q", envelope.Error.Code)
	}

	rec := request(h, http.MethodPost, "/v1/images/", `{"name":"one"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}

	h = newHandler(&fakeService{createErr: errors.New("image name is required")})
	rec = request(h, http.MethodPost, "/v1/images/", `{"name":""}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("service error status = %d", rec.Code)
	}
	if envelope := decodeEnvelope(t, rec); envelope.Error.Code != "invalid_image" {
		t.Fatalf("code = %q", envelope.Error.Code)
	}
}

func TestGetImage(t *testing.T) {
	h := newHandler(&fakeService{getResult: image.Image{ID: "img_1", Name: "one"}})
	rec := request(h, http.MethodGet, "/v1/images/img_1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}

	h = newHandler(&fakeService{getErr: application.ErrImageNotFound})
	rec = request(h, http.MethodGet, "/v1/images/img_missing", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("not found status = %d", rec.Code)
	}
	if envelope := decodeEnvelope(t, rec); envelope.Error.Code != "image_not_found" {
		t.Fatalf("code = %q", envelope.Error.Code)
	}

	h = newHandler(&fakeService{getErr: errors.New("boom")})
	rec = request(h, http.MethodGet, "/v1/images/img_1", "")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("internal error status = %d", rec.Code)
	}
	if envelope := decodeEnvelope(t, rec); envelope.Error.Code != "internal_error" {
		t.Fatalf("code = %q", envelope.Error.Code)
	}
}

func TestGetImageFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "img_1.img")
	if err := os.WriteFile(path, []byte("disk-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := newHandler(&fakeService{getResult: image.Image{ID: "img_1", Path: path}})

	rec := request(h, http.MethodGet, "/v1/images/img_1/file", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); body != "disk-data" {
		t.Fatalf("body = %q", body)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/octet-stream" {
		t.Fatalf("content type = %q", got)
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.Contains(got, "img_1") {
		t.Fatalf("content disposition = %q", got)
	}

	h = newHandler(&fakeService{getErr: application.ErrImageNotFound})
	if rec := request(h, http.MethodGet, "/v1/images/img_missing/file", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("not found status = %d", rec.Code)
	}

	h = newHandler(&fakeService{getErr: errors.New("boom")})
	if rec := request(h, http.MethodGet, "/v1/images/img_1/file", ""); rec.Code != http.StatusInternalServerError {
		t.Fatalf("internal error status = %d", rec.Code)
	}
}

func TestUploadImage(t *testing.T) {
	h := newHandler(&fakeService{uploadResult: image.Image{ID: "img_1", Status: "active"}})
	rec := request(h, http.MethodPut, "/v1/images/img_1/file", "content")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}

	tests := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"not found", application.ErrImageNotFound, http.StatusNotFound, "image_not_found"},
		{"protected", application.ErrImageProtected, http.StatusConflict, "image_protected"},
		{"too large", application.ErrImageTooLarge, http.StatusRequestEntityTooLarge, "image_too_large"},
		{"internal", errors.New("boom"), http.StatusInternalServerError, "internal_error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHandler(&fakeService{uploadErr: tt.err})
			rec := request(h, http.MethodPut, "/v1/images/img_1/file", "content")
			if rec.Code != tt.status {
				t.Fatalf("status = %d, want %d", rec.Code, tt.status)
			}
			if envelope := decodeEnvelope(t, rec); envelope.Error.Code != tt.code {
				t.Fatalf("code = %q, want %q", envelope.Error.Code, tt.code)
			}
		})
	}
}

func TestDeleteImage(t *testing.T) {
	h := newHandler(&fakeService{})
	if rec := request(h, http.MethodDelete, "/v1/images/img_1", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d", rec.Code)
	}

	tests := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"not found", application.ErrImageNotFound, http.StatusNotFound, "image_not_found"},
		{"protected", application.ErrImageProtected, http.StatusConflict, "image_protected"},
		{"internal", errors.New("boom"), http.StatusInternalServerError, "internal_error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHandler(&fakeService{deleteErr: tt.err})
			rec := request(h, http.MethodDelete, "/v1/images/img_1", "")
			if rec.Code != tt.status {
				t.Fatalf("status = %d, want %d", rec.Code, tt.status)
			}
			if envelope := decodeEnvelope(t, rec); envelope.Error.Code != tt.code {
				t.Fatalf("code = %q, want %q", envelope.Error.Code, tt.code)
			}
		})
	}
}
