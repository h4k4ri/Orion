package orion

// workflows_test.go exercises POST /v1/workflows/{namespace}/{name}/
// {version}/executions plus the execution lookup and cancellation routes.

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestWorkflowStartAndGetExecution(t *testing.T) {
	var rec recorder
	startBody := `{"success":true,"result":{"steps":1},"error":null,` +
		`"executionId":"exec-12345678","state":"SUCCEEDED"}`
	srv := stub(t, &rec, func(_ int, req *http.Request, _ string) (int, string) {
		switch {
		case req.Method == http.MethodPost && req.URL.Path == "/v1/workflows/orion.io/test.flow/v1/executions":
			return http.StatusOK, startBody
		case req.Method == http.MethodGet && req.URL.Path == "/v1/executions/exec-12345678":
			return http.StatusOK, fixtureExecutionRecord
		case req.Method == http.MethodGet && req.URL.Path == "/v1/executions/exec-deadbeef":
			return http.StatusNotFound, `{"error":{"code":"execution_not_found","message":"execution not found"}}`
		}
		return http.StatusNotFound, `{"error":{"code":"execution_not_found","message":"execution not found"}}`
	})
	c := newClient(t, srv, Config{})

	execution, err := c.Workflows.Start(
		context.Background(), "orion.io/test.flow", "v1", "run", map[string]any{"depth": 1})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if execution.ExecutionID != "exec-12345678" || execution.State != "SUCCEEDED" || !execution.Success {
		t.Fatalf("unexpected execution: %+v", execution)
	}
	if execution.Kind != "orion.io/test.flow" || execution.Operation != "run" {
		t.Fatalf("execution not backfilled from the request: %+v", execution)
	}
	var result map[string]any
	if err := json.Unmarshal(execution.Result, &result); err != nil || result["steps"] != float64(1) {
		t.Fatalf("unexpected result: %s", execution.Result)
	}
	if execution.Error != nil {
		t.Fatalf("unexpected error detail: %+v", execution.Error)
	}

	startReq := rec.at(t, 0)
	if startReq.Method != http.MethodPost || startReq.Path != "/v1/workflows/orion.io/test.flow/v1/executions" {
		t.Fatalf("start request = %s %s", startReq.Method, startReq.Path)
	}
	startMap := decodeMap(t, startReq.Body)
	if startMap["operation"] != "run" {
		t.Fatalf("unexpected start body: %s", startReq.Body)
	}
	input, ok := startMap["input"].(map[string]any)
	if !ok || input["depth"] != float64(1) {
		t.Fatalf("unexpected input: %s", startReq.Body)
	}

	stored, err := c.Workflows.GetExecution("exec-12345678")
	if err != nil {
		t.Fatalf("GetExecution: %v", err)
	}
	if stored.ExecutionID != "exec-12345678" || stored.State != "SUCCEEDED" {
		t.Fatalf("unexpected stored execution: %+v", stored)
	}
	// The stored record carries no "success" key: it derives from the state.
	if !stored.Success {
		t.Fatalf("stored execution success = false for state %s", stored.State)
	}
	if stored.Kind != "orion.io/test.flow" || stored.Operation != "run" || stored.CreatedAt.IsZero() {
		t.Fatalf("stored record incomplete: %+v", stored)
	}

	_, err = c.Workflows.GetExecution("exec-deadbeef")
	if apiErr, ok := AsAPIError(err); !ok || !apiErr.IsNotFound() || apiErr.Code != "execution_not_found" {
		t.Fatalf("GetExecution(missing) = %v, want 404 execution_not_found", err)
	}

	if got := rec.count(); got != 3 {
		t.Fatalf("recorded %d requests, want 3", got)
	}
}

func TestWorkflowCancelExecutionConflict(t *testing.T) {
	var rec recorder
	srv := stub(t, &rec, func(_ int, req *http.Request, _ string) (int, string) {
		switch {
		case req.URL.Path == "/v1/executions/exec-12345678/cancel":
			return http.StatusConflict, `{"error":{"code":"COMPLETED","message":"execution is already completed"}}`
		case req.URL.Path == "/v1/executions/exec-deadbeef/cancel":
			return http.StatusNotFound, `{"error":{"code":"execution_not_found","message":"execution not found"}}`
		}
		return http.StatusNotFound, `{"error":{"code":"execution_not_found","message":"execution not found"}}`
	})
	c := newClient(t, srv, Config{})

	err := c.Workflows.CancelExecution("exec-12345678")
	apiErr, ok := AsAPIError(err)
	if !ok {
		t.Fatalf("CancelExecution error = %v, want *APIError", err)
	}
	if !apiErr.IsConflict() || apiErr.Code != "COMPLETED" {
		t.Fatalf("unexpected APIError: %+v", apiErr)
	}
	// "COMPLETED" is the code the handler writes for a synchronous runtime;
	// it is not one of the kernel state codes covered by IsInvalidState.
	if IsInvalidState(err) {
		t.Fatal("IsInvalidState matched code COMPLETED")
	}

	err = c.Workflows.CancelExecution("exec-deadbeef")
	if apiErr, ok := AsAPIError(err); !ok || !apiErr.IsNotFound() || apiErr.Code != "execution_not_found" {
		t.Fatalf("CancelExecution(missing) = %v, want 404 execution_not_found", err)
	}

	reqs := rec.all()
	if len(reqs) != 2 {
		t.Fatalf("recorded %d requests, want 2", len(reqs))
	}
	for i, want := range []string{"/v1/executions/exec-12345678/cancel", "/v1/executions/exec-deadbeef/cancel"} {
		if reqs[i].Method != http.MethodPost || reqs[i].Path != want {
			t.Fatalf("request %d = %s %s, want POST %s", i, reqs[i].Method, reqs[i].Path, want)
		}
	}
}

func TestWorkflowStartValidation(t *testing.T) {
	t.Run("missing operation", func(t *testing.T) {
		var rec recorder
		srv := stub(t, &rec, always(http.StatusOK, `{}`))
		c := newClient(t, srv, Config{})

		_, err := c.Workflows.Start(context.Background(), "orion.io/test.flow", "v1", "", nil)
		if err == nil {
			t.Fatal("Start succeeded without an operation, want error")
		}
		if IsAPIError(err) {
			t.Fatalf("error %v should be a local validation error", err)
		}
		if got := rec.count(); got != 0 {
			t.Fatalf("recorded %d requests, want 0", got)
		}
	})

	t.Run("unimplemented workflow", func(t *testing.T) {
		var rec recorder
		srv := stub(t, &rec, always(http.StatusNotFound,
			`{"error":{"code":"no_implementation","message":"no plugin implements orion.io/absent@v1"}}`))
		c := newClient(t, srv, Config{})

		_, err := c.Workflows.Start(context.Background(), "orion.io/absent", "v1", "run", nil)
		if apiErr, ok := AsAPIError(err); !ok || !apiErr.IsNotFound() || !IsNoImplementation(err) {
			t.Fatalf("error = %v, want 404 no_implementation", err)
		}
	})
}
