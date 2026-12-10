package orion

// services_test.go exercises POST /v1/services/{namespace}/{name}/
// {version}/invoke/{method}: success, plugin failure and the 404 answer of
// an unimplemented contract.

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestServicesInvokeSuccess(t *testing.T) {
	var rec recorder
	srv := stub(t, &rec, always(http.StatusOK, `{"success":true,"result":{"pong":true},"error":null}`))
	c := newClient(t, srv, Config{Token: "t"})

	success, result, apiErr, err := c.Services.Invoke(
		context.Background(), "orion.io/test.echo", "v1", "ping", map[string]any{"hello": "world"})
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if !success {
		t.Fatal("success = false, want true")
	}
	if apiErr != nil {
		t.Fatalf("unexpected OrionError: %+v", apiErr)
	}
	var out map[string]any
	if err := json.Unmarshal(result, &out); err != nil {
		t.Fatalf("result is not JSON: %v (%s)", err, result)
	}
	if out["pong"] != true {
		t.Fatalf("unexpected result: %s", result)
	}

	got := rec.at(t, 0)
	if got.Method != http.MethodPost {
		t.Fatalf("method = %s, want POST", got.Method)
	}
	// The kind "namespace/name" becomes two path segments, never %2F.
	if got.Path != "/v1/services/orion.io/test.echo/v1/invoke/ping" {
		t.Fatalf("path = %q", got.Path)
	}
	body := decodeMap(t, got.Body)
	input, ok := body["input"].(map[string]any)
	if !ok || input["hello"] != "world" {
		t.Fatalf("unexpected body: %s", got.Body)
	}
	if h := got.Header.Get("Authorization"); h != "Bearer t" {
		t.Fatalf("Authorization = %q", h)
	}
}

func TestServicesInvokePluginError(t *testing.T) {
	var rec recorder
	srv := stub(t, &rec, always(http.StatusOK, `{"success":false,"error":{"code":"PLUGIN_FAILED","message":"boom"}}`))
	c := newClient(t, srv, Config{})

	success, result, apiErr, err := c.Services.Invoke(
		context.Background(), "orion.io/test.echo", "v1", "ping", nil)
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if success {
		t.Fatal("success = true, want false")
	}
	if len(result) != 0 {
		t.Fatalf("result = %s, want empty on failure", result)
	}
	if apiErr == nil || apiErr.Code != "PLUGIN_FAILED" || apiErr.Message != "boom" {
		t.Fatalf("unexpected OrionError: %+v", apiErr)
	}
	if apiErr.Error() == "" {
		t.Fatal("OrionError.Error() is empty")
	}
	// A nil input sends no body at all (the handler treats it as optional).
	if body := rec.last(t).Body; body != "" {
		t.Fatalf("body = %q, want empty for nil input", body)
	}
}

func TestServicesInvokeNoImplementation(t *testing.T) {
	var rec recorder
	srv := stub(t, &rec, always(http.StatusNotFound,
		`{"error":{"code":"no_implementation","message":"no plugin implements orion.io/absent@v1"}}`))
	c := newClient(t, srv, Config{})

	success, result, apiErr, err := c.Services.Invoke(
		context.Background(), "orion.io/absent", "v1", "ping", map[string]any{})
	if err == nil {
		t.Fatal("Invoke succeeded, want 404")
	}
	apiErrHTTP, ok := AsAPIError(err)
	if !ok {
		t.Fatalf("error %v is not an *APIError", err)
	}
	if !apiErrHTTP.IsNotFound() || apiErrHTTP.Code != "no_implementation" {
		t.Fatalf("unexpected APIError: %+v", apiErrHTTP)
	}
	if !IsNoImplementation(err) {
		t.Fatal("IsNoImplementation = false")
	}
	if success || len(result) != 0 || apiErr != nil {
		t.Fatalf("unexpected values: success=%v result=%s apiErr=%+v", success, result, apiErr)
	}
	// 4xx must not be retried.
	if got := rec.count(); got != 1 {
		t.Fatalf("attempts = %d, want 1", got)
	}
}

func TestServicesInvokeKindMustBeTwoSegments(t *testing.T) {
	cases := []string{"orion.io", "a/b/c", "/name", "ns/", ""}
	for _, kind := range cases {
		t.Run(kind, func(t *testing.T) {
			var rec recorder
			srv := stub(t, &rec, always(http.StatusOK, `{"success":true,"result":null,"error":null}`))
			c := newClient(t, srv, Config{})

			_, _, _, err := c.Services.Invoke(context.Background(), kind, "v1", "ping", nil)
			if err == nil {
				t.Fatalf("Invoke(%q) succeeded, want error", kind)
			}
			if IsAPIError(err) {
				t.Fatalf("error %v should be a local validation error", err)
			}
			if got := rec.count(); got != 0 {
				t.Fatalf("recorded %d requests, want 0", got)
			}
		})
	}
}
