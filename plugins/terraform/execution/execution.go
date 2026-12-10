// Package execution drives the lifecycle of a workspace execution: an
// approved plan is applied to the workspace, the resulting state is
// persisted, the infrastructure can be destroyed and a running execution can
// be cancelled.
package execution

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/horizon/orion/plugins/terraform/plans"
	"github.com/horizon/orion/plugins/terraform/runner"
	"github.com/horizon/orion/plugins/terraform/state"
	"github.com/horizon/orion/plugins/terraform/workspaces"
)

// Error is an execution failure carrying the code reported to the control
// plane (for example PLAN_NOT_APPROVED or NOT_RUNNING).
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string {
	return e.Message
}

func failure(code, message string) *Error {
	return &Error{Code: code, Message: message}
}

// Engine executes plans against a workspace. It is safe for concurrent use.
type Engine struct {
	runner     runner.Runner
	state      *state.Store
	plans      *plans.Registry
	workspaces *workspaces.Store

	mu      sync.Mutex
	running map[string]context.CancelFunc
}

// New returns an execution engine bound to its collaborators. state and
// plans must not be nil; workspaces may be nil when stack bookkeeping is not
// needed.
func New(r runner.Runner, st *state.Store, pr *plans.Registry, ws *workspaces.Store) *Engine {
	return &Engine{
		runner:     r,
		state:      st,
		plans:      pr,
		workspaces: ws,
		running:    make(map[string]context.CancelFunc),
	}
}

// Apply applies planID to the workspace. Only a plan in APPROVED status for
// the same workspace is accepted: anything else fails with
// PLAN_NOT_APPROVED (or PLAN_NOT_FOUND / PLAN_WORKSPACE_MISMATCH). On
// success the state document returned by the runner is persisted and the
// plan moves to APPLIED.
func (e *Engine) Apply(ctx context.Context, stack, workspace, planID string) error {
	plan, ok := e.plans.Get(planID)
	if !ok {
		return failure("PLAN_NOT_FOUND", fmt.Sprintf("plan %s does not exist", planID))
	}
	if plan.Workspace != workspace {
		return failure("PLAN_WORKSPACE_MISMATCH", fmt.Sprintf(
			"plan %s targets workspace %s, not %s/%s", planID, plan.Workspace, stack, workspace))
	}
	if plan.Status != plans.StatusApproved {
		return failure("PLAN_NOT_APPROVED", fmt.Sprintf(
			"plan %s is %s; only an APPROVED plan can be applied", planID, plan.Status))
	}

	runCtx, cancel := context.WithCancel(ctx)
	e.mu.Lock()
	e.running[workspace] = cancel
	e.mu.Unlock()

	patch, err := e.runner.Apply(runCtx, workspace, []byte(plan.Diff))

	e.mu.Lock()
	delete(e.running, workspace)
	e.mu.Unlock()
	cancel()

	if err != nil {
		return failure("APPLY_FAILED", fmt.Sprintf("apply for workspace %s failed: %s", workspace, err))
	}
	if len(patch) > 0 {
		if err := e.state.Put(workspace, patch); err != nil {
			return failure("STATE_WRITE_FAILED", fmt.Sprintf("persist state for workspace %s: %s", workspace, err))
		}
	}
	if _, err := e.plans.MarkApplied(planID); err != nil {
		return failure("PLAN_UPDATE_FAILED", fmt.Sprintf("mark plan %s applied: %s", planID, err))
	}
	return nil
}

// Destroy removes the infrastructure of the workspace and clears its saved
// state.
func (e *Engine) Destroy(ctx context.Context, stack, workspace string) error {
	if err := e.runner.Destroy(ctx, workspace); err != nil {
		return failure("DESTROY_FAILED", fmt.Sprintf("destroy for workspace %s/%s failed: %s", stack, workspace, err))
	}
	if err := e.state.Clear(workspace); err != nil {
		return failure("STATE_WRITE_FAILED", fmt.Sprintf("clear state for workspace %s: %s", workspace, err))
	}
	return nil
}

// Cancel stops the execution currently running for the workspace. When
// nothing is running it fails with NOT_RUNNING: the MVP cancels only
// executions that are already in flight.
func (e *Engine) Cancel(workspace string) error {
	e.mu.Lock()
	cancel, ok := e.running[workspace]
	if ok {
		delete(e.running, workspace)
	}
	e.mu.Unlock()
	if !ok {
		return failure("NOT_RUNNING", fmt.Sprintf("no execution is running for workspace %s", workspace))
	}
	cancel()
	return nil
}

// Running reports whether an execution is in flight for the workspace.
func (e *Engine) Running(workspace string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.running[workspace]
	return ok
}

// AsError extracts the workflow *Error from err, reporting whether one was
// found. Handlers use it to map failures onto the response error code.
func AsError(err error) (*Error, bool) {
	var workflowErr *Error
	if errors.As(err, &workflowErr) {
		return workflowErr, true
	}
	return nil, false
}
