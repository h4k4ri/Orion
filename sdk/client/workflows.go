package orion

import (
	"context"
	"errors"
	"net/url"
)

// WorkflowsService starts and inspects synchronous workflow executions
// (/v1/workflows and /v1/executions).
type WorkflowsService struct{ c *Client }

// Start executes a workflow operation synchronously through
// POST /v1/workflows/{namespace}/{name}/{version}/executions and returns
// the created execution (200 with executionId and state). kind must be a
// single "namespace/name" pair. A workflow nobody implements answers 404
// (*APIError); a missing operation is rejected client-side before any
// request is sent.
func (s *WorkflowsService) Start(ctx context.Context, kind, version, operation string, input any) (*Execution, error) {
	if operation == "" {
		return nil, errors.New("orion: operation is required")
	}
	path, err := servicePath("/v1/workflows", kind, version, "/executions")
	if err != nil {
		return nil, err
	}
	body := struct {
		Operation string `json:"operation"`
		Input     any    `json:"input,omitempty"`
	}{Operation: operation, Input: input}

	var wire executionWire
	if err := s.c.post(ctx, path, body, nil, &wire); err != nil {
		return nil, err
	}
	execution := wire.toExecution()
	if execution.Kind == "" {
		execution.Kind = kind
	}
	if execution.Operation == "" {
		execution.Operation = operation
	}
	return execution, nil
}

// GetExecution returns the stored record of an execution. Unknown
// execution ids answer 404 (*APIError).
func (s *WorkflowsService) GetExecution(id string) (*Execution, error) {
	var wire executionWire
	if err := s.c.get(context.Background(), "/v1/executions/"+url.PathEscape(id), nil, &wire); err != nil {
		return nil, err
	}
	return wire.toExecution(), nil
}

// CancelExecution requests the cancellation of an execution. The v12
// runtime executes workflows synchronously, so a readable execution is
// already terminal and the API answers 409 with code "COMPLETED"
// (*APIError with IsConflict); unknown ids answer 404.
func (s *WorkflowsService) CancelExecution(id string) error {
	return s.c.post(context.Background(), "/v1/executions/"+url.PathEscape(id)+"/cancel", nil, nil, nil)
}
