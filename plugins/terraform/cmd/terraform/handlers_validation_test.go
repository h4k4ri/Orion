package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	terraform "github.com/horizon/orion/plugins/terraform"
	"github.com/horizon/orion/plugins/terraform/state"
	"github.com/horizon/orion/sdk/go/plugin"
)

type workflowOperation struct {
	kind      string
	operation string
}

func allWorkflowOperations() []workflowOperation {
	return []workflowOperation{
		{terraform.AutomationStackKind, "create"},
		{terraform.AutomationStackKind, "update"},
		{terraform.AutomationStackKind, "delete"},
		{terraform.AutomationWorkspaceKind, "create"},
		{terraform.AutomationWorkspaceKind, "select"},
		{terraform.AutomationWorkspaceKind, "delete"},
		{terraform.AutomationPlanKind, "generate"},
		{terraform.AutomationPlanKind, "inspect"},
		{terraform.AutomationPlanKind, "approve"},
		{terraform.AutomationExecutionKind, "apply"},
		{terraform.AutomationExecutionKind, "destroy"},
		{terraform.AutomationExecutionKind, "cancel"},
		{terraform.AutomationStateKind, "inspect"},
		{terraform.AutomationStateKind, "import"},
		{terraform.AutomationModuleKind, "register"},
		{terraform.AutomationModuleKind, "validate"},
	}
}

func invokeRaw(t *testing.T, f *fixture, kind, operation string, payload []byte) *plugin.WorkflowResponse {
	t.Helper()
	handler, err := f.plugin.GetWorkflowHandler(kind, "v1")
	if err != nil {
		t.Fatalf("GetWorkflowHandler(%s): %v", kind, err)
	}
	op, ok := handler.Ops[operation]
	if !ok {
		t.Fatalf("operation %q is not registered for %s", operation, kind)
	}
	resp, err := op(context.Background(), &plugin.WorkflowRequest{
		RequestID: "test-request", Workflow: kind, Version: "v1", Operation: operation, Payload: payload,
	})
	if err != nil {
		t.Fatalf("handler %s/%s returned a transport error: %v", kind, operation, err)
	}
	return resp
}

func TestHandlersRejectMalformedPayload(t *testing.T) {
	f := newFixture(t)
	for _, op := range allWorkflowOperations() {
		resp := invokeRaw(t, f, op.kind, op.operation, []byte(`{"name":`))
		requireFailure(t, resp, "INVALID_PAYLOAD")
		if !strings.Contains(resp.Error.Message, "invalid payload") {
			t.Errorf("%s/%s message = %q, want invalid payload", op.kind, op.operation, resp.Error.Message)
		}
	}
}

func TestHandlersReportMissingRequiredField(t *testing.T) {
	f := newFixture(t)
	cases := []struct {
		op      workflowOperation
		payload map[string]interface{}
		field   string
	}{
		{workflowOperation{terraform.AutomationStackKind, "create"}, map[string]interface{}{"spec": "{}"}, "name"},
		{workflowOperation{terraform.AutomationStackKind, "update"}, nil, "name"},
		{workflowOperation{terraform.AutomationStackKind, "delete"}, map[string]interface{}{}, "name"},
		{workflowOperation{terraform.AutomationWorkspaceKind, "create"}, map[string]interface{}{"stack": "network"}, "workspace"},
		{workflowOperation{terraform.AutomationWorkspaceKind, "create"}, map[string]interface{}{"workspace": "prod"}, "stack"},
		{workflowOperation{terraform.AutomationWorkspaceKind, "select"}, map[string]interface{}{"stack": "network"}, "workspace"},
		{workflowOperation{terraform.AutomationWorkspaceKind, "select"}, map[string]interface{}{"workspace": "prod"}, "stack"},
		{workflowOperation{terraform.AutomationPlanKind, "inspect"}, map[string]interface{}{}, "planId"},
		{workflowOperation{terraform.AutomationPlanKind, "approve"}, map[string]interface{}{}, "planId"},
		{workflowOperation{terraform.AutomationExecutionKind, "apply"}, map[string]interface{}{"stack": "network", "workspace": "prod"}, "planId"},
		{workflowOperation{terraform.AutomationExecutionKind, "cancel"}, nil, "workspace"},
		{workflowOperation{terraform.AutomationStateKind, "inspect"}, map[string]interface{}{}, "workspace"},
		{workflowOperation{terraform.AutomationStateKind, "import"}, map[string]interface{}{}, "workspace"},
		{workflowOperation{terraform.AutomationStateKind, "import"}, map[string]interface{}{"workspace": "prod"}, "state"},
	}
	for _, tc := range cases {
		resp := f.invoke(t, tc.op.kind, tc.op.operation, tc.payload)
		requireFailure(t, resp, "INVALID_PAYLOAD")
		if !strings.Contains(resp.Error.Message, tc.field+" is required") {
			t.Errorf("%s/%s message = %q, want %q", tc.op.kind, tc.op.operation, resp.Error.Message, tc.field+" is required")
		}
	}
}

func TestPlanGenerateRejectsUnknownWorkspace(t *testing.T) {
	f := newFixture(t)
	resp := f.invoke(t, terraform.AutomationPlanKind, "generate", map[string]interface{}{
		"stack": "network", "workspace": "prod", "desired": "{}",
	})
	requireFailure(t, resp, "STACK_NOT_FOUND")
	if len(f.runner.diffs) != 0 {
		t.Errorf("PlanDiff ran for an unknown stack: %v", f.runner.diffs)
	}
}

func TestPlanGenerateReportsDiffFailure(t *testing.T) {
	f := newFixture(t)
	f.createStackAndWorkspace(t, "network", "prod")
	f.runner.diffErr = errors.New("terraform binary not found")

	resp := f.invoke(t, terraform.AutomationPlanKind, "generate", map[string]interface{}{
		"stack": "network", "workspace": "prod", "desired": "{}",
	})
	requireFailure(t, resp, "PLAN_DIFF_FAILED")
	if !strings.Contains(resp.Error.Message, "terraform binary not found") {
		t.Errorf("message = %q, want the runner failure", resp.Error.Message)
	}
}

func TestExecutionDestroyRejectsUnknownWorkspace(t *testing.T) {
	f := newFixture(t)
	resp := f.invoke(t, terraform.AutomationExecutionKind, "destroy", map[string]interface{}{
		"stack": "network", "workspace": "prod",
	})
	requireFailure(t, resp, "STACK_NOT_FOUND")
	if len(f.runner.destroys) != 0 {
		t.Errorf("destroy ran for an unknown stack: %v", f.runner.destroys)
	}
}

func TestExecutionDestroyReportsRunnerFailure(t *testing.T) {
	f := newFixture(t)
	f.createStackAndWorkspace(t, "network", "prod")
	f.runner.destroyErr = errors.New("provider rejected destroy")

	resp := f.invoke(t, terraform.AutomationExecutionKind, "destroy", map[string]interface{}{
		"stack": "network", "workspace": "prod",
	})
	requireFailure(t, resp, "DESTROY_FAILED")
	if !strings.Contains(resp.Error.Message, "provider rejected destroy") {
		t.Errorf("message = %q, want the runner failure", resp.Error.Message)
	}
}

type blockingRunner struct {
	started chan struct{}
}

func (b *blockingRunner) Apply(ctx context.Context, _ string, _ []byte) ([]byte, error) {
	close(b.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

func (b *blockingRunner) Destroy(context.Context, string) error { return nil }

func (b *blockingRunner) PlanDiff(context.Context, string, []byte) (string, error) {
	return "", nil
}

func TestExecutionCancelStopsRunningExecution(t *testing.T) {
	block := &blockingRunner{started: make(chan struct{})}
	e := newEngineWith(block, state.NewMemory())
	p := newPlugin()
	if err := registerEngine(p, e); err != nil {
		t.Fatalf("registerEngine: %v", err)
	}
	f := &fixture{plugin: p, engine: e}
	f.createStackAndWorkspace(t, "network", "prod")

	generated := requireSuccess(t, f.invoke(t, terraform.AutomationPlanKind, "generate", map[string]interface{}{
		"stack": "network", "workspace": "prod", "desired": "{}",
	}))
	planID, _ := generated["planId"].(string)
	requireSuccess(t, f.invoke(t, terraform.AutomationPlanKind, "approve", map[string]interface{}{"planId": planID}))

	handler, err := p.GetWorkflowHandler(terraform.AutomationExecutionKind, "v1")
	if err != nil {
		t.Fatalf("GetWorkflowHandler: %v", err)
	}
	done := make(chan *plugin.WorkflowResponse, 1)
	go func() {
		resp, opErr := handler.Ops["apply"](context.Background(), &plugin.WorkflowRequest{
			RequestID: "apply-request", Workflow: terraform.AutomationExecutionKind,
			Version: "v1", Operation: "apply",
			Payload: []byte(`{"stack":"network","workspace":"prod","planId":"` + planID + `"}`),
		})
		if opErr != nil {
			done <- nil
			return
		}
		done <- resp
	}()
	<-block.started
	if !e.execution.Running("prod") {
		t.Fatal("apply did not register the execution as running")
	}

	out := requireSuccess(t, f.invoke(t, terraform.AutomationExecutionKind, "cancel", map[string]interface{}{
		"workspace": "prod",
	}))
	if out["cancelled"] != true {
		t.Errorf("cancel result = %v", out)
	}
	if e.execution.Running("prod") {
		t.Error("cancelled execution is still registered as running")
	}

	applied := <-done
	if applied == nil {
		t.Fatal("apply returned a transport error")
	}
	requireFailure(t, applied, "APPLY_FAILED")
}
