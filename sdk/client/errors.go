package orion

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// APIError is a non-2xx answer of the Orion API, parsed from the
// {"error":{"code","message"}} envelope written by apierror.Write.
type APIError struct {
	// Status is the HTTP status code.
	Status int
	// Code is the machine-readable envelope code, e.g. "not_found".
	Code string
	// Message is the human-readable envelope message.
	Message string
}

// Error implements the error interface.
func (e *APIError) Error() string {
	if e == nil {
		return "orion: <nil> APIError"
	}
	if e.Code != "" {
		return fmt.Sprintf("orion: API error %d (%s): %s", e.Status, e.Code, e.Message)
	}
	return fmt.Sprintf("orion: API error %d: %s", e.Status, e.Message)
}

// IsNotFound reports a 404 answer (unknown resource, contract, plugin,
// execution, operation or service implementation).
func (e *APIError) IsNotFound() bool { return e != nil && e.Status == http.StatusNotFound }

// IsConflict reports a 409 answer (state conflicts such as invalid_state,
// already_deleted, already_exists, unmet_dependency or operation_in_progress).
func (e *APIError) IsConflict() bool { return e != nil && e.Status == http.StatusConflict }

// IsUnauthorized reports a 401 answer (missing or invalid token).
func (e *APIError) IsUnauthorized() bool { return e != nil && e.Status == http.StatusUnauthorized }

// IsForbidden reports a 403 answer (authenticated but not allowed).
func (e *APIError) IsForbidden() bool { return e != nil && e.Status == http.StatusForbidden }

// IsBadRequest reports a 400 answer (invalid request, invalid contract,
// invalid idempotency key, invalid plugin, ...).
func (e *APIError) IsBadRequest() bool { return e != nil && e.Status == http.StatusBadRequest }

// AsAPIError extracts an *APIError from err, if present.
func AsAPIError(err error) (*APIError, bool) {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr, true
	}
	return nil, false
}

// IsAPIError reports whether err carries an *APIError.
func IsAPIError(err error) bool {
	_, ok := AsAPIError(err)
	return ok
}

// HasCode reports whether err is an *APIError whose envelope code equals
// code. The API writes these codes: not_found, contract_not_found,
// plugin_not_found, operation_not_found, execution_not_found,
// no_implementation, invalid_contract, invalid_request,
// invalid_idempotency_key, invalid_plugin, unauthorized, forbidden,
// missing_token, missing_actor, kernel_unavailable,
// operation_in_progress, invalid_state, already_deleted, already_exists,
// unmet_dependency, internal_error and (for synchronous workflow
// cancellation) COMPLETED.
func HasCode(err error, code string) bool {
	apiErr, ok := AsAPIError(err)
	return ok && apiErr.Code == code
}

// The helpers below cover the sentinel codes the v12 API actually emits.
// There is deliberately no IsNotImplemented helper: the API never answers
// 501, it reports a missing implementation as 404 "no_implementation"
// (use IsNoImplementation instead).

// IsNoImplementation reports 404 "no_implementation": the contract exists
// but no registered plugin implements it.
func IsNoImplementation(err error) bool { return HasCode(err, "no_implementation") }

// IsOperationInProgress reports 409 "operation_in_progress": the resource
// already has a running operation.
func IsOperationInProgress(err error) bool { return HasCode(err, "operation_in_progress") }

// IsInvalidState reports 409 "invalid_state": the target is not in a state
// that allows the request (e.g. cancelling a completed operation).
func IsInvalidState(err error) bool { return HasCode(err, "invalid_state") }

// IsAlreadyDeleted reports 409 "already_deleted".
func IsAlreadyDeleted(err error) bool { return HasCode(err, "already_deleted") }

// IsAlreadyExists reports 409 "already_exists" (e.g. duplicate provider id).
func IsAlreadyExists(err error) bool { return HasCode(err, "already_exists") }

// IsUnmetDependency reports 409 "unmet_dependency": a required contract of
// the invoked service is not satisfied.
func IsUnmetDependency(err error) bool { return HasCode(err, "unmet_dependency") }

// newAPIError builds an APIError from a non-2xx response body, falling back
// to the raw body when the envelope is missing or malformed.
func newAPIError(status int, body []byte) *APIError {
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil && (envelope.Error.Code != "" || envelope.Error.Message != "") {
		return &APIError{
			Status:  status,
			Code:    envelope.Error.Code,
			Message: envelope.Error.Message,
		}
	}
	message := strings.TrimSpace(string(body))
	if message == "" {
		message = http.StatusText(status)
	}
	return &APIError{Status: status, Code: "unknown", Message: message}
}
