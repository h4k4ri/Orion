package execution

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/horizon/orion/plugins/terraform/plans"
	"github.com/horizon/orion/plugins/terraform/runner"
	"github.com/horizon/orion/plugins/terraform/state"
	"github.com/horizon/orion/plugins/terraform/workspaces"
)

// newTestEngine wires an engine over an in-memory store and the scripted
// runner.
func newTestEngine(r runner.Runner) (*Engine, *state.Store, *plans.Registry) {
	st := state.NewMemory()
	pr := plans.New()
	ws := workspaces.New(st)
	return New(r, st, pr, ws), st, pr
}

// requireCode fails the test unless err is a workflow error with code.
func requireCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil, want code %s", code)
	}
	workflowErr, ok := AsError(err)
	if !ok {
		t.Fatalf("error = %T %v, want *execution.Error", err, err)
	}
	if workflowErr.Code != code {
		t.Errorf("error code = %q, want %q (%s)", workflowErr.Code, code, err)
	}
}

func TestApplyRejectsUnusablePlans(t *testing.T) {
	fake := &fakeRunner{}
	engine, _, pr := newTestEngine(fake)
	ctx := context.Background()

	requireCode(t, engine.Apply(ctx, "network", "prod", "plan-missing"), "PLAN_NOT_FOUND")

	pending := pr.Generate("network", "prod", "diff")
	requireCode(t, engine.Apply(ctx, "network", "prod", pending.ID), "PLAN_NOT_APPROVED")

	if _, err := pr.Approve(pending.ID); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	requireCode(t, engine.Apply(ctx, "network", "staging", pending.ID), "PLAN_WORKSPACE_MISMATCH")

	if got := fake.applies; len(got) != 0 {
		t.Errorf("runner was called for rejected plans: %v", got)
	}
}

func TestApplyPersistsStateAndMarksPlanApplied(t *testing.T) {
	fake := &fakeRunner{patch: `{"version":4,"serial":9}`}
	engine, st, pr := newTestEngine(fake)
	ctx := context.Background()

	plan := pr.Generate("network", "prod", "diff-payload")
	if _, err := pr.Approve(plan.ID); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if err := engine.Apply(ctx, "network", "prod", plan.ID); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	if got := fake.appliedWorkspaces(); len(got) != 1 || got[0] != "prod" {
		t.Errorf("applied workspaces = %v, want [prod]", got)
	}
	doc, ok := st.Get("prod")
	if !ok || string(doc) != `{"version":4,"serial":9}` {
		t.Errorf("saved state = %q, %v; want the patch returned by the runner", doc, ok)
	}
	applied, ok := pr.Get(plan.ID)
	if !ok || applied.Status != plans.StatusApplied {
		t.Errorf("plan status = %v, %v; want APPLIED", applied.Status, ok)
	}
	if engine.Running("prod") {
		t.Error("execution is still marked as running after Apply returned")
	}
}

func TestApplyPropagatesRunnerFailure(t *testing.T) {
	fake := &fakeRunner{applyErr: errors.New("provider rejected the plan")}
	engine, st, pr := newTestEngine(fake)
	ctx := context.Background()

	plan := pr.Generate("network", "prod", "diff")
	if _, err := pr.Approve(plan.ID); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	err := engine.Apply(ctx, "network", "prod", plan.ID)
	requireCode(t, err, "APPLY_FAILED")
	if _, ok := st.Get("prod"); ok {
		t.Error("failed apply wrote a state document")
	}
	kept, _ := pr.Get(plan.ID)
	if kept.Status != plans.StatusApproved {
		t.Errorf("plan status after failure = %q, want APPROVED", kept.Status)
	}
}

func TestApplyWithoutStatePatchKeepsExistingState(t *testing.T) {
	fake := &fakeRunner{patch: ""}
	engine, st, pr := newTestEngine(fake)
	ctx := context.Background()

	if err := st.Put("prod", []byte(`{"version":1}`)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	plan := pr.Generate("network", "prod", "diff")
	if _, err := pr.Approve(plan.ID); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if err := engine.Apply(ctx, "network", "prod", plan.ID); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	doc, ok := st.Get("prod")
	if !ok || string(doc) != `{"version":1}` {
		t.Errorf("state = %q, %v; want the previous document kept", doc, ok)
	}
}

func TestDestroyClearsState(t *testing.T) {
	fake := &fakeRunner{}
	engine, st, _ := newTestEngine(fake)
	ctx := context.Background()

	if err := st.Put("prod", []byte(`{"version":4}`)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := engine.Destroy(ctx, "network", "prod"); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	if _, ok := st.Get("prod"); ok {
		t.Error("Destroy left the state document behind")
	}
	if len(fake.destroys) != 1 || fake.destroys[0] != "prod" {
		t.Errorf("destroyed workspaces = %v, want [prod]", fake.destroys)
	}

	fake.destroyErr = errors.New("provider is unreachable")
	err := engine.Destroy(ctx, "network", "dev")
	requireCode(t, err, "DESTROY_FAILED")
}

func TestCancelWithoutRunningExecution(t *testing.T) {
	engine, _, _ := newTestEngine(&fakeRunner{})
	requireCode(t, engine.Cancel("prod"), "NOT_RUNNING")
}

func TestCancelStopsRunningExecution(t *testing.T) {
	fake := &fakeRunner{
		patch:   `{"version":1}`,
		started: make(chan struct{}, 1),
		block:   make(chan struct{}),
	}
	engine, _, pr := newTestEngine(fake)
	ctx := context.Background()

	plan := pr.Generate("network", "prod", "diff")
	if _, err := pr.Approve(plan.ID); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	result := make(chan error, 1)
	go func() { result <- engine.Apply(ctx, "network", "prod", plan.ID) }()

	<-fake.started
	if !engine.Running("prod") {
		t.Fatal("execution is not marked as running while the runner is in flight")
	}
	if err := engine.Cancel("prod"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if engine.Running("prod") {
		t.Error("execution is still marked as running after Cancel")
	}

	err := <-result
	requireCode(t, err, "APPLY_FAILED")
	if !strings.Contains(err.Error(), "context canceled") {
		t.Errorf("error %q does not report the cancellation", err)
	}
	// A second cancel finds nothing running.
	requireCode(t, engine.Cancel("prod"), "NOT_RUNNING")
}
