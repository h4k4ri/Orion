package orion

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMissingEnvelopeFields(t *testing.T) {
	cases := []struct {
		name  string
		field string
		call  func(*Client) error
	}{
		{"resources.create", "resource", func(c *Client) error {
			_, err := c.Resources.Create(CreateResourceRequest{Kind: "orion.io/test.widget", ProviderID: "prov-1"})
			return err
		}},
		{"resources.get", "resource", func(c *Client) error {
			_, err := c.Resources.Get("res-1")
			return err
		}},
		{"resources.update", "resource", func(c *Client) error {
			_, err := c.Resources.Update("res-1", json.RawMessage(`{"size":2}`))
			return err
		}},
		{"operations.get", "operation", func(c *Client) error {
			_, err := c.Operations.Get("op-1")
			return err
		}},
		{"operations.cancel", "operation", func(c *Client) error {
			_, err := c.Operations.Cancel("op-1")
			return err
		}},
		{"contracts.get", "contract", func(c *Client) error {
			_, err := c.Contracts.Get("orion.io", "storage.volume", "v1")
			return err
		}},
		{"plugins.get", "plugin", func(c *Client) error {
			_, err := c.Plugins.Get("plug-1")
			return err
		}},
		{"plugins.register", "pluginId", func(c *Client) error {
			_, err := c.Plugins.Register(PluginRegistration{Name: "p", Version: "1.0.0"})
			return err
		}},
		{"providers.create", "provider", func(c *Client) error {
			_, err := c.Providers.Create(ProviderRegistration{ProviderID: "prov-1", PluginID: "plug-1"})
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var rec recorder
			srv := stub(t, &rec, always(http.StatusOK, `{}`))
			c := newClient(t, srv, Config{})

			err := tc.call(c)
			if err == nil {
				t.Fatal("call succeeded with an empty envelope, want error")
			}
			if !strings.Contains(err.Error(), `missing "`+tc.field+`"`) {
				t.Fatalf("error = %v, want missing %q", err, tc.field)
			}
			if IsAPIError(err) {
				t.Fatalf("missing-field error %v reported as API error", err)
			}
			if got := rec.count(); got != 1 {
				t.Fatalf("requests = %d, want 1", got)
			}
		})
	}
}

func TestListAndUpdatePropagateAPIErrors(t *testing.T) {
	cases := []struct {
		name string
		call func(*Client) error
	}{
		{"resources.list", func(c *Client) error {
			_, err := c.Resources.List("", "")
			return err
		}},
		{"resources.update", func(c *Client) error {
			_, err := c.Resources.Update("res-1", json.RawMessage(`{"size":2}`))
			return err
		}},
		{"operations.listByResource", func(c *Client) error {
			_, err := c.Operations.ListByResource("res-1")
			return err
		}},
		{"services.list", func(c *Client) error {
			_, err := c.Services.List()
			return err
		}},
		{"contracts.list", func(c *Client) error {
			_, err := c.Contracts.List()
			return err
		}},
		{"plugins.list", func(c *Client) error {
			_, err := c.Plugins.List()
			return err
		}},
		{"plugins.register", func(c *Client) error {
			_, err := c.Plugins.Register(PluginRegistration{Name: "p", Version: "1.0.0"})
			return err
		}},
		{"providers.list", func(c *Client) error {
			_, err := c.Providers.List()
			return err
		}},
		{"capabilities.list", func(c *Client) error {
			_, err := c.Capabilities.List()
			return err
		}},
		{"workflows.start", func(c *Client) error {
			_, err := c.Workflows.Start(context.Background(), "orion.io/test.flow", "v1", "run", nil)
			return err
		}},
	}

	var rec recorder
	srv := stub(t, &rec, always(http.StatusBadRequest, `{"error":{"code":"invalid_request","message":"bad request"}}`))
	c := newClient(t, srv, Config{})

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call(c)
			apiErr, ok := AsAPIError(err)
			if !ok || !apiErr.IsBadRequest() || apiErr.Code != "invalid_request" {
				t.Fatalf("error = %v, want 400 invalid_request", err)
			}
		})
	}
	if got, want := rec.count(), len(cases); got != want {
		t.Fatalf("requests = %d, want %d (4xx must not be retried)", got, want)
	}
}

func TestOperationsCancelSuccess(t *testing.T) {
	var rec recorder
	srv := stub(t, &rec, always(http.StatusOK, `{"operation":`+fixtureOperation+`}`))
	c := newClient(t, srv, Config{})

	operation, err := c.Operations.Cancel("op-1")
	if err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if operation.OperationID != "op-1" || operation.State != "SUCCEEDED" {
		t.Fatalf("unexpected operation: %+v", operation)
	}
	got := rec.last(t)
	if got.Method != http.MethodPost || got.Path != "/v1/operations/op-1/cancel" {
		t.Fatalf("request = %s %s, want POST /v1/operations/op-1/cancel", got.Method, got.Path)
	}
}

func TestResourceActionOperationInProgress(t *testing.T) {
	var rec recorder
	srv := stub(t, &rec, always(http.StatusConflict,
		`{"error":{"code":"operation_in_progress","message":"resource already has a running operation"}}`))
	c := newClient(t, srv, Config{})

	started, err := c.Resources.Action("res-1", "resize", json.RawMessage(`{"size":3}`), "idem-act-1")
	if started {
		t.Fatal("started = true on 409")
	}
	apiErr, ok := AsAPIError(err)
	if !ok || !apiErr.IsConflict() || apiErr.Code != "operation_in_progress" {
		t.Fatalf("error = %v, want 409 operation_in_progress", err)
	}
	if !IsOperationInProgress(err) {
		t.Fatal("IsOperationInProgress = false")
	}
	if got := rec.count(); got != 1 {
		t.Fatalf("requests = %d, want 1", got)
	}
}

func TestWorkflowStartRejectsMalformedKind(t *testing.T) {
	for _, kind := range []string{"orion.io", "a/b/c", "/flow", "ns/"} {
		t.Run(kind, func(t *testing.T) {
			var rec recorder
			srv := stub(t, &rec, always(http.StatusOK, `{}`))
			c := newClient(t, srv, Config{})

			_, err := c.Workflows.Start(context.Background(), kind, "v1", "run", nil)
			if err == nil {
				t.Fatalf("Start(%q) succeeded, want kind validation error", kind)
			}
			if IsAPIError(err) {
				t.Fatalf("error %v should be a local validation error", err)
			}
			if got := rec.count(); got != 0 {
				t.Fatalf("requests = %d, want 0", got)
			}
		})
	}
}

func TestJSONErrorStatusWithoutEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("  upstream unavailable  "))
	}))
	t.Cleanup(srv.Close)
	c := newClient(t, srv, Config{})

	_, err := c.Providers.List()
	apiErr, ok := AsAPIError(err)
	if !ok {
		t.Fatalf("error = %v, want *APIError", err)
	}
	if apiErr.Status != http.StatusBadGateway || apiErr.Code != "unknown" || apiErr.Message != "upstream unavailable" {
		t.Fatalf("unexpected APIError: %+v", apiErr)
	}
	if !strings.Contains(apiErr.Error(), "unknown") {
		t.Fatalf("Error() = %q, want the unknown code", apiErr.Error())
	}
}
