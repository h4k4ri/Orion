// Package drift compares the desired specification of a stack with the state
// saved for one of its workspaces and reports the difference.
package drift

import (
	"context"
	"errors"
	"strings"

	"github.com/horizon/orion/plugins/terraform/runner"
	"github.com/horizon/orion/plugins/terraform/state"
)

// Result of a drift check.
type Result struct {
	// HasDrift is true when the runner reported a non-empty difference.
	HasDrift bool `json:"hasDrift"`
	// Diff is the human readable difference reported by the runner.
	Diff string `json:"diff"`
	// StateFound reports whether the workspace has a saved state document.
	StateFound bool `json:"stateFound"`
}

// Detector runs the drift check for a stack workspace.
type Detector struct {
	// Runner produces the difference between desired and saved state.
	Runner runner.Runner
	// State reports whether the workspace has a saved state document.
	State *state.Store
	// Desired resolves the current desired specification of the stack.
	Desired func(stack, workspace string) ([]byte, error)
}

// Drift compares the desired specification of the stack with the state saved
// for the workspace through Runner.PlanDiff. An empty diff means the
// workspace matches the desired specification.
func (d *Detector) Drift(ctx context.Context, stack, workspace string) (Result, error) {
	if d.Runner == nil {
		return Result{}, errors.New("drift: runner is required")
	}
	var desired []byte
	if d.Desired != nil {
		spec, err := d.Desired(stack, workspace)
		if err != nil {
			return Result{}, err
		}
		desired = spec
	}
	var stateFound bool
	if d.State != nil {
		_, stateFound = d.State.Get(workspace)
	}
	diff, err := d.Runner.PlanDiff(ctx, workspace, desired)
	if err != nil {
		return Result{}, err
	}
	return Result{
		HasDrift:   strings.TrimSpace(diff) != "",
		Diff:       diff,
		StateFound: stateFound,
	}, nil
}
