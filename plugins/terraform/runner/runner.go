// Package runner executes Terraform/OpenTofu operations against a workspace.
//
// The package defines the Runner interface consumed by the automation
// workflows, the ExecRunner that shells out to a real binary and a scripted
// fake used by tests (the fake lives in a _test.go file so it can never ship
// in the plugin binary).
package runner

import (
	"context"
	"fmt"
)

// Runner executes the infrastructure operations of a workspace.
//
// Apply receives the plan produced by PlanDiff and returns the state patch
// that must be persisted; Destroy removes the infrastructure of the
// workspace; PlanDiff compares the desired specification with the saved
// state and returns the human readable difference.
type Runner interface {
	Apply(ctx context.Context, workspace string, plan []byte) (statePatch []byte, err error)
	Destroy(ctx context.Context, workspace string) error
	PlanDiff(ctx context.Context, workspace string, desired []byte) (diff string, err error)
}

// BinaryNotFoundError reports that no Terraform/OpenTofu binary could be
// located. The plugin never guesses a path: it either finds the configured
// binary, "terraform" or "tofu", or it fails with this error.
type BinaryNotFoundError struct {
	// Binary is the binary that was requested, either through
	// ORION_TERRAFORM_BIN or the default "terraform".
	Binary string
}

func (e *BinaryNotFoundError) Error() string {
	return fmt.Sprintf(
		"runner: terraform binary %q not found: install terraform or opentofu, or point ORION_TERRAFORM_BIN at a binary",
		e.Binary,
	)
}
