package apierror

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWriteEnvelope(t *testing.T) {
	rec := httptest.NewRecorder()
	Write(rec, http.StatusConflict, "conflict", "name already taken")

	res := rec.Result()
	defer res.Body.Close()

	if res.StatusCode != http.StatusConflict {
		t.Fatalf("status: got %d, want %d", res.StatusCode, http.StatusConflict)
	}
	if got := res.Header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("content type: got %q", got)
	}

	var envelope Envelope
	if err := json.NewDecoder(res.Body).Decode(&envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if envelope.Error.Code != "conflict" {
		t.Errorf("code: got %q, want %q", envelope.Error.Code, "conflict")
	}
	if envelope.Error.Message != "name already taken" {
		t.Errorf("message: got %q", envelope.Error.Message)
	}
}
