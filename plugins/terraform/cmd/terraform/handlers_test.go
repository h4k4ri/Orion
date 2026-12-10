package main

import (
	"context"
	"encoding/json"
	"testing"

	terraform "github.com/horizon/orion/plugins/terraform"
	"github.com/horizon/orion/plugins/terraform/state"
	"github.com/horizon/orion/sdk/go/plugin"
)

// fixture wires a plugin registered over an in-memory engine driven by the
// scripted runner.
type fixture struct {
	plugin *plugin.Plugin
	engine *engine
	runner *fakeRunner
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	fake := &fakeRunner{patch: `{"version":4,"serial":2}`, diff: "~ resource.changed"}
	e := newEngineWith(fake, state.NewMemory())
	p := newPlugin()
	if err := registerEngine(p, e); err != nil {
		t.Fatalf("registerEngine: %v", err)
	}
	return &fixture{plugin: p, engine: e, runner: fake}
}

// invoke dispatches one workflow operation through the registered handler,
// exactly as the SDK server does.
func (f *fixture) invoke(t *testing.T, kind, operation string, payload map[string]interface{}) *plugin.WorkflowResponse {
	t.Helper()
	handler, err := f.plugin.GetWorkflowHandler(kind, "v1")
	if err != nil {
		t.Fatalf("GetWorkflowHandler(%s): %v", kind, err)
	}
	op, ok := handler.Ops[operation]
	if !ok {
		t.Fatalf("operation %q is not registered for %s", operation, kind)
	}
	var raw []byte
	if payload != nil {
		raw, err = json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
	}
	resp, err := op(context.Background(), &plugin.WorkflowRequest{
		RequestID: "test-request", Workflow: kind, Version: "v1", Operation: operation, Payload: raw,
	})
	if err != nil {
		t.Fatalf("handler %s/%s returned a transport error: %v", kind, operation, err)
	}
	return resp
}

// requireSuccess fails the test unless the operation succeeded and returns
// its decoded result.
func requireSuccess(t *testing.T, resp *plugin.WorkflowResponse) map[string]interface{} {
	t.Helper()
	if !resp.Success {
		t.Fatalf("operation failed: %+v", resp.Error)
	}
	out := map[string]interface{}{}
	if len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, &out); err != nil {
			t.Fatalf("decode result %s: %v", resp.Result, err)
		}
	}
	return out
}

// requireFailure fails the test unless the operation failed with code.
func requireFailure(t *testing.T, resp *plugin.WorkflowResponse, code string) {
	t.Helper()
	if resp.Success {
		t.Fatalf("operation succeeded, want failure %s (result %s)", code, resp.Result)
	}
	if resp.Error == nil {
		t.Fatalf("failure %s carries no error object", code)
	}
	if resp.Error.Code != code {
		t.Fatalf("error code = %q, want %q (%s)", resp.Error.Code, code, resp.Error.Message)
	}
}

// createStackAndWorkspace runs the two setup operations used by most tests.
func (f *fixture) createStackAndWorkspace(t *testing.T, stack, workspace string) {
	t.Helper()
	requireSuccess(t, f.invoke(t, terraform.AutomationStackKind, "create", map[string]interface{}{
		"name": stack, "spec": `{"cidr":"10.0.0.0/16"}`,
	}))
	requireSuccess(t, f.invoke(t, terraform.AutomationWorkspaceKind, "create", map[string]interface{}{
		"stack": stack, "workspace": workspace,
	}))
}

func TestStackWorkflow(t *testing.T) {
	f := newFixture(t)
	kind := terraform.AutomationStackKind

	out := requireSuccess(t, f.invoke(t, kind, "create", map[string]interface{}{"name": "network", "spec": `{"a":1}`}))
	if out["name"] != "network" || out["spec"] != `{"a":1}` {
		t.Errorf("create result = %v", out)
	}
	requireFailure(t, f.invoke(t, kind, "create", map[string]interface{}{"name": "network"}), "STACK_EXISTS")
	requireFailure(t, f.invoke(t, kind, "create", map[string]interface{}{"spec": "spec"}), "INVALID_PAYLOAD")

	out = requireSuccess(t, f.invoke(t, kind, "update", map[string]interface{}{"name": "network", "spec": `{"a":2}`}))
	if out["spec"] != `{"a":2}` {
		t.Errorf("update result = %v", out)
	}
	requireFailure(t, f.invoke(t, kind, "update", map[string]interface{}{"name": "missing"}), "STACK_NOT_FOUND")

	out = requireSuccess(t, f.invoke(t, kind, "delete", map[string]interface{}{"name": "network"}))
	if out["deleted"] != true {
		t.Errorf("delete result = %v", out)
	}
	requireFailure(t, f.invoke(t, kind, "delete", map[string]interface{}{"name": "network"}), "STACK_NOT_FOUND")
}

func TestWorkspaceWorkflow(t *testing.T) {
	f := newFixture(t)
	requireSuccess(t, f.invoke(t, terraform.AutomationStackKind, "create", map[string]interface{}{
		"name": "network", "spec": "{}",
	}))
	kind := terraform.AutomationWorkspaceKind

	out := requireSuccess(t, f.invoke(t, kind, "create", map[string]interface{}{"stack": "network", "workspace": "prod"}))
	if out["active"] != true || out["workspace"] != "prod" {
		t.Errorf("create result = %v", out)
	}
	requireSuccess(t, f.invoke(t, kind, "create", map[string]interface{}{"stack": "network", "workspace": "dev"}))
	requireFailure(t, f.invoke(t, kind, "create", map[string]interface{}{"stack": "network", "workspace": "dev"}), "WORKSPACE_EXISTS")
	requireFailure(t, f.invoke(t, kind, "create", map[string]interface{}{"stack": "missing", "workspace": "x"}), "STACK_NOT_FOUND")

	out = requireSuccess(t, f.invoke(t, kind, "select", map[string]interface{}{"stack": "network", "workspace": "prod"}))
	if out["active"] != true {
		t.Errorf("select result = %v", out)
	}
	if active, _ := f.engine.workspaces.Active("network"); active != "prod" {
		t.Errorf("active workspace = %q, want prod", active)
	}
	requireFailure(t, f.invoke(t, kind, "select", map[string]interface{}{"stack": "network", "workspace": "staging"}), "WORKSPACE_NOT_FOUND")

	// prod still holds state: deleting it requires force.
	if err := f.engine.state.Put("prod", []byte(`{"version":4}`)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	requireFailure(t, f.invoke(t, kind, "delete", map[string]interface{}{"stack": "network", "workspace": "prod"}), "WORKSPACE_NOT_EMPTY")
	out = requireSuccess(t, f.invoke(t, kind, "delete", map[string]interface{}{"stack": "network", "workspace": "prod", "force": true}))
	if out["deleted"] != true {
		t.Errorf("delete result = %v", out)
	}
	// dev has no state: plain delete works.
	requireSuccess(t, f.invoke(t, kind, "delete", map[string]interface{}{"stack": "network", "workspace": "dev"}))
	requireFailure(t, f.invoke(t, kind, "delete", map[string]interface{}{"stack": "network", "workspace": "dev"}), "WORKSPACE_NOT_FOUND")
}

func TestPlanWorkflowGenerateApproveAndReject(t *testing.T) {
	f := newFixture(t)
	f.createStackAndWorkspace(t, "network", "prod")
	kind := terraform.AutomationPlanKind

	generated := requireSuccess(t, f.invoke(t, kind, "generate", map[string]interface{}{
		"stack": "network", "workspace": "prod", "desired": `{"cidr":"10.1.0.0/16"}`,
	}))
	if generated["status"] != "PENDING" || generated["diff"] != "~ resource.changed" {
		t.Errorf("generate result = %v", generated)
	}
	planID, _ := generated["planId"].(string)
	if planID == "" {
		t.Fatal("generate did not return a planId")
	}
	if len(f.runner.diffs) != 1 || f.runner.diffs[0] != "prod" {
		t.Errorf("PlanDiff calls = %v, want [prod]", f.runner.diffs)
	}

	inspected := requireSuccess(t, f.invoke(t, kind, "inspect", map[string]interface{}{"planId": planID}))
	if inspected["status"] != "PENDING" || inspected["stack"] != "network" {
		t.Errorf("inspect result = %v", inspected)
	}
	requireFailure(t, f.invoke(t, kind, "inspect", map[string]interface{}{"planId": "plan-missing"}), "PLAN_NOT_FOUND")

	approved := requireSuccess(t, f.invoke(t, kind, "approve", map[string]interface{}{"planId": planID}))
	if approved["status"] != "APPROVED" {
		t.Errorf("approve result = %v", approved)
	}
	requireFailure(t, f.invoke(t, kind, "approve", map[string]interface{}{"planId": planID}), "PLAN_INVALID_TRANSITION")
	requireFailure(t, f.invoke(t, kind, "approve", map[string]interface{}{"planId": "plan-missing"}), "PLAN_NOT_FOUND")

	// approve:false rejects a pending plan instead.
	second := requireSuccess(t, f.invoke(t, kind, "generate", map[string]interface{}{
		"stack": "network", "workspace": "prod", "desired": "{}",
	}))
	secondID, _ := second["planId"].(string)
	rejected := requireSuccess(t, f.invoke(t, kind, "approve", map[string]interface{}{"planId": secondID, "approve": false}))
	if rejected["status"] != "REJECTED" {
		t.Errorf("reject result = %v", rejected)
	}
}

func TestExecutionApplyRequiresApprovedPlan(t *testing.T) {
	f := newFixture(t)
	f.createStackAndWorkspace(t, "network", "prod")
	kind := terraform.AutomationPlanKind

	generated := requireSuccess(t, f.invoke(t, kind, "generate", map[string]interface{}{
		"stack": "network", "workspace": "prod", "desired": "{}",
	}))
	planID, _ := generated["planId"].(string)

	applyKind := terraform.AutomationExecutionKind
	requireFailure(t, f.invoke(t, applyKind, "apply", map[string]interface{}{
		"stack": "network", "workspace": "prod", "planId": planID,
	}), "PLAN_NOT_APPROVED")
	if len(f.runner.applies) != 0 {
		t.Errorf("runner applied without an approved plan: %v", f.runner.applies)
	}

	requireSuccess(t, f.invoke(t, kind, "approve", map[string]interface{}{"planId": planID}))
	applied := requireSuccess(t, f.invoke(t, applyKind, "apply", map[string]interface{}{
		"stack": "network", "workspace": "prod", "planId": planID,
	}))
	if applied["applied"] != true {
		t.Errorf("apply result = %v", applied)
	}
	if len(f.runner.applies) != 1 || f.runner.applies[0] != "prod" {
		t.Errorf("applied workspaces = %v, want [prod]", f.runner.applies)
	}

	// The state written by the apply is visible through state.inspect and
	// the plan moved to APPLIED.
	inspected := requireSuccess(t, f.invoke(t, terraform.AutomationStateKind, "inspect", map[string]interface{}{"workspace": "prod"}))
	if inspected["state"] != `{"version":4,"serial":2}` {
		t.Errorf("saved state = %v", inspected["state"])
	}
	plan := requireSuccess(t, f.invoke(t, kind, "inspect", map[string]interface{}{"planId": planID}))
	if plan["status"] != "APPLIED" {
		t.Errorf("plan status after apply = %v, want APPLIED", plan["status"])
	}
}

func TestExecutionApplyRejectsUnknownPlanAndWorkspace(t *testing.T) {
	f := newFixture(t)
	f.createStackAndWorkspace(t, "network", "prod")
	requireSuccess(t, f.invoke(t, terraform.AutomationWorkspaceKind, "create", map[string]interface{}{
		"stack": "network", "workspace": "dev",
	}))
	kind := terraform.AutomationPlanKind
	applyKind := terraform.AutomationExecutionKind

	requireFailure(t, f.invoke(t, applyKind, "apply", map[string]interface{}{
		"stack": "network", "workspace": "prod", "planId": "plan-missing",
	}), "PLAN_NOT_FOUND")

	generated := requireSuccess(t, f.invoke(t, kind, "generate", map[string]interface{}{
		"stack": "network", "workspace": "prod", "desired": "{}",
	}))
	planID, _ := generated["planId"].(string)
	requireSuccess(t, f.invoke(t, kind, "approve", map[string]interface{}{"planId": planID}))

	requireFailure(t, f.invoke(t, applyKind, "apply", map[string]interface{}{
		"stack": "network", "workspace": "dev", "planId": planID,
	}), "PLAN_WORKSPACE_MISMATCH")
	requireFailure(t, f.invoke(t, applyKind, "apply", map[string]interface{}{
		"stack": "missing", "workspace": "prod", "planId": planID,
	}), "STACK_NOT_FOUND")
	if len(f.runner.applies) != 0 {
		t.Errorf("runner was called for rejected applies: %v", f.runner.applies)
	}
}

func TestExecutionDestroyClearsState(t *testing.T) {
	f := newFixture(t)
	f.createStackAndWorkspace(t, "network", "prod")
	kind := terraform.AutomationStateKind
	applyKind := terraform.AutomationExecutionKind

	requireSuccess(t, f.invoke(t, kind, "import", map[string]interface{}{
		"workspace": "prod", "state": `{"version":4}`,
	}))
	out := requireSuccess(t, f.invoke(t, applyKind, "destroy", map[string]interface{}{
		"stack": "network", "workspace": "prod",
	}))
	if out["destroyed"] != true {
		t.Errorf("destroy result = %v", out)
	}
	if len(f.runner.destroys) != 1 || f.runner.destroys[0] != "prod" {
		t.Errorf("destroyed workspaces = %v, want [prod]", f.runner.destroys)
	}
	requireFailure(t, f.invoke(t, kind, "inspect", map[string]interface{}{"workspace": "prod"}), "STATE_NOT_FOUND")
}

func TestExecutionCancelWithoutRunningExecution(t *testing.T) {
	f := newFixture(t)
	requireFailure(t, f.invoke(t, terraform.AutomationExecutionKind, "cancel", map[string]interface{}{
		"workspace": "prod",
	}), "NOT_RUNNING")
}

func TestStateWorkflowInspectAndImport(t *testing.T) {
	f := newFixture(t)
	kind := terraform.AutomationStateKind

	requireFailure(t, f.invoke(t, kind, "inspect", map[string]interface{}{"workspace": "prod"}), "STATE_NOT_FOUND")
	requireFailure(t, f.invoke(t, kind, "import", map[string]interface{}{"workspace": "prod"}), "INVALID_PAYLOAD")
	requireFailure(t, f.invoke(t, kind, "import", map[string]interface{}{
		"workspace": "prod", "state": "not json",
	}), "STATE_INVALID")

	out := requireSuccess(t, f.invoke(t, kind, "import", map[string]interface{}{
		"workspace": "prod", "state": `{"version":4}`,
	}))
	if out["imported"] != true {
		t.Errorf("import result = %v", out)
	}
	inspected := requireSuccess(t, f.invoke(t, kind, "inspect", map[string]interface{}{"workspace": "prod"}))
	if inspected["state"] != `{"version":4}` {
		t.Errorf("state = %v", inspected["state"])
	}
}

func TestModuleWorkflowRegisterAndValidate(t *testing.T) {
	f := newFixture(t)
	kind := terraform.AutomationModuleKind

	out := requireSuccess(t, f.invoke(t, kind, "register", map[string]interface{}{
		"name": "network", "source": "git::https://example.com/network.git", "version": "1.2.3",
	}))
	if out["name"] != "network" || out["version"] != "1.2.3" {
		t.Errorf("register result = %v", out)
	}
	stored, ok := f.engine.modules.Get("network")
	if !ok || stored.Source != "git::https://example.com/network.git" {
		t.Errorf("stored module = %+v, %v", stored, ok)
	}

	requireFailure(t, f.invoke(t, kind, "register", map[string]interface{}{
		"name": "vpc", "version": "1.0.0",
	}), "INVALID_MODULE")
	requireFailure(t, f.invoke(t, kind, "register", map[string]interface{}{
		"name": "vpc", "source": "source", "version": "1.0",
	}), "INVALID_MODULE")

	valid := requireSuccess(t, f.invoke(t, kind, "validate", map[string]interface{}{
		"name": "vpc", "source": "source", "version": "1.0.0",
	}))
	if valid["valid"] != true {
		t.Errorf("validate result = %v", valid)
	}
	requireFailure(t, f.invoke(t, kind, "validate", map[string]interface{}{
		"name": "vpc", "source": "source", "version": "latest",
	}), "INVALID_MODULE")
	requireFailure(t, f.invoke(t, kind, "validate", map[string]interface{}{
		"source": "source",
	}), "INVALID_MODULE")
}

func TestDriftComparison(t *testing.T) {
	f := newFixture(t)
	f.createStackAndWorkspace(t, "network", "prod")
	if err := f.engine.state.Put("prod", []byte(`{"version":4}`)); err != nil {
		t.Fatalf("Put: %v", err)
	}

	f.runner.diff = ""
	result, err := f.engine.Drift(context.Background(), "network", "prod")
	if err != nil {
		t.Fatalf("Drift: %v", err)
	}
	if result.HasDrift {
		t.Errorf("HasDrift = true for an empty diff (%q)", result.Diff)
	}
	if !result.StateFound {
		t.Error("StateFound = false, want true")
	}

	f.runner.diff = "  ~ vpc.cidr changed"
	result, err = f.engine.Drift(context.Background(), "network", "prod")
	if err != nil {
		t.Fatalf("Drift: %v", err)
	}
	if !result.HasDrift {
		t.Error("HasDrift = false for a non-empty diff")
	}
	if result.Diff != "  ~ vpc.cidr changed" {
		t.Errorf("Diff = %q", result.Diff)
	}

	if _, err := f.engine.Drift(context.Background(), "missing", "prod"); err == nil {
		t.Error("Drift accepted an unknown stack")
	}
}
