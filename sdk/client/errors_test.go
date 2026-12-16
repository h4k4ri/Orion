package orion

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func TestAPIErrorString(t *testing.T) {
	var nilErr *APIError
	if got := nilErr.Error(); got != "orion: <nil> APIError" {
		t.Fatalf("nil APIError.Error() = %q", got)
	}

	cases := []struct {
		name string
		err  *APIError
		want string
	}{
		{
			name: "with envelope code",
			err:  &APIError{Status: http.StatusConflict, Code: "invalid_state", Message: "bad state"},
			want: "orion: API error 409 (invalid_state): bad state",
		},
		{
			name: "without envelope code",
			err:  &APIError{Status: http.StatusInternalServerError, Message: "boom"},
			want: "orion: API error 500: boom",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.err.Error(); got != tc.want {
				t.Fatalf("Error() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestOrionErrorString(t *testing.T) {
	var nilErr *OrionError
	if got := nilErr.Error(); got != "orion: <nil> OrionError" {
		t.Fatalf("nil OrionError.Error() = %q", got)
	}
	if got := (&OrionError{Code: "PLUGIN_FAILED", Message: "boom"}).Error(); got != "orion: PLUGIN_FAILED: boom" {
		t.Fatalf("coded OrionError.Error() = %q", got)
	}
	if got := (&OrionError{Message: "boom"}).Error(); got != "orion: boom" {
		t.Fatalf("uncoded OrionError.Error() = %q", got)
	}
}

func TestOperationInProgressSentinel(t *testing.T) {
	wrapped := fmt.Errorf("cancel resource: %w", &APIError{
		Status:  http.StatusConflict,
		Code:    "operation_in_progress",
		Message: "resource already has a running operation",
	})
	if !IsOperationInProgress(wrapped) {
		t.Fatal("IsOperationInProgress = false for wrapped operation_in_progress")
	}
	if !HasCode(wrapped, "operation_in_progress") {
		t.Fatal("HasCode did not unwrap the APIError")
	}
	if IsInvalidState(wrapped) || IsAlreadyDeleted(wrapped) || IsAlreadyExists(wrapped) || IsUnmetDependency(wrapped) {
		t.Fatal("conflict sentinels are not selective")
	}
	if IsOperationInProgress(&APIError{Status: http.StatusConflict, Code: "invalid_state"}) {
		t.Fatal("IsOperationInProgress matched invalid_state")
	}
	if IsOperationInProgress(errors.New("operation_in_progress")) {
		t.Fatal("IsOperationInProgress matched a plain error")
	}
}

func TestNewAPIErrorFallbacks(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		body        string
		wantCode    string
		wantMessage string
	}{
		{
			name:        "envelope code and message",
			status:      http.StatusConflict,
			body:        `{"error":{"code":"invalid_state","message":"bad"}}`,
			wantCode:    "invalid_state",
			wantMessage: "bad",
		},
		{
			name:        "envelope message only",
			status:      http.StatusTeapot,
			body:        `{"error":{"message":"only message"}}`,
			wantCode:    "",
			wantMessage: "only message",
		},
		{
			name:        "plain text body",
			status:      http.StatusBadGateway,
			body:        "upstream boom",
			wantCode:    "unknown",
			wantMessage: "upstream boom",
		},
		{
			name:        "empty body uses status text",
			status:      http.StatusServiceUnavailable,
			body:        "",
			wantCode:    "unknown",
			wantMessage: http.StatusText(http.StatusServiceUnavailable),
		},
		{
			name:        "empty envelope keeps raw body",
			status:      http.StatusInternalServerError,
			body:        `{"error":{}}`,
			wantCode:    "unknown",
			wantMessage: `{"error":{}}`,
		},
		{
			name:        "malformed json keeps raw body",
			status:      http.StatusBadRequest,
			body:        `{oops`,
			wantCode:    "unknown",
			wantMessage: `{oops`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			apiErr := newAPIError(tc.status, []byte(tc.body))
			if apiErr.Status != tc.status || apiErr.Code != tc.wantCode || apiErr.Message != tc.wantMessage {
				t.Fatalf("newAPIError(%d, %q) = %+v", tc.status, tc.body, apiErr)
			}
		})
	}
}
