package runner

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Environment and default settings of the exec runner.
const (
	// BinaryEnv points at an explicit Terraform/OpenTofu binary.
	BinaryEnv = "ORION_TERRAFORM_BIN"
	// DefaultBinary is used when BinaryEnv is unset.
	DefaultBinary = "terraform"
	// FallbackBinary is tried when DefaultBinary is not installed.
	FallbackBinary = "tofu"
	// DefaultTimeout bounds every single command.
	DefaultTimeout = 10 * time.Minute
)

// ExecRunner runs a real Terraform/OpenTofu binary through os/exec.
//
// The binary is resolved when the command runs: ORION_TERRAFORM_BIN first,
// then "terraform", then "tofu"; when none exists a *BinaryNotFoundError is
// returned. Every command is bounded by Timeout and runs with
// TF_WORKSPACE=<workspace> plus the extra environment returned by Env
// (credential values are passed to the child process only and are never
// logged).
type ExecRunner struct {
	// Bin overrides the binary lookup. When empty the lookup honours
	// BinaryEnv and falls back to terraform/tofu.
	Bin string
	// Timeout bounds every command; DefaultTimeout when zero.
	Timeout time.Duration
	// Env returns extra "KEY=VALUE" entries for a workspace (credentials).
	// It must never be logged; nil means no extra environment.
	Env func(workspace string) []string
	// LookPath is injectable for tests; exec.LookPath by default.
	LookPath func(string) (string, error)
}

// NewExecRunner returns an ExecRunner that resolves its binary lazily, so
// registering the plugin never fails on a host without terraform installed.
func NewExecRunner() *ExecRunner {
	return &ExecRunner{}
}

// Resolve returns the path of the binary to run, or a *BinaryNotFoundError.
func (r *ExecRunner) Resolve() (string, error) {
	look := r.LookPath
	if look == nil {
		look = exec.LookPath
	}
	requested := r.Bin
	if requested == "" {
		requested = os.Getenv(BinaryEnv)
	}
	if requested != "" {
		if path, err := look(requested); err == nil {
			return path, nil
		}
		// An explicit path (with a separator or absolute) is checked
		// directly so ORION_TERRAFORM_BIN works outside PATH.
		if strings.ContainsRune(requested, os.PathSeparator) {
			if info, err := os.Stat(requested); err == nil && !info.IsDir() {
				return requested, nil
			}
		}
		return "", &BinaryNotFoundError{Binary: requested}
	}
	for _, candidate := range []string{DefaultBinary, FallbackBinary} {
		if path, err := look(candidate); err == nil {
			return path, nil
		}
	}
	return "", &BinaryNotFoundError{Binary: DefaultBinary}
}

// Apply runs "apply" for the workspace, feeding it the plan document. The
// stdout of the command is returned as the state patch to persist.
func (r *ExecRunner) Apply(ctx context.Context, workspace string, plan []byte) ([]byte, error) {
	dir, cleanup, err := tempDir("orion-apply-")
	if err != nil {
		return nil, err
	}
	defer cleanup()

	planPath := filepath.Join(dir, "plan.tfplan")
	if err := os.WriteFile(planPath, plan, 0o600); err != nil {
		return nil, fmt.Errorf("runner: write plan for workspace %s: %w", workspace, err)
	}
	stdout, err := r.run(ctx, workspace, dir, nil, "apply", "-input=false", "-no-color", planPath)
	if err != nil {
		return nil, err
	}
	return []byte(strings.TrimSpace(stdout)), nil
}

// Destroy runs "destroy" for the workspace and drops its infrastructure.
func (r *ExecRunner) Destroy(ctx context.Context, workspace string) error {
	dir, cleanup, err := tempDir("orion-destroy-")
	if err != nil {
		return err
	}
	defer cleanup()
	_, err = r.run(ctx, workspace, dir, nil, "destroy", "-input=false", "-no-color", "-auto-approve")
	return err
}

// PlanDiff runs "plan" for the workspace and returns its output as the diff.
func (r *ExecRunner) PlanDiff(ctx context.Context, workspace string, desired []byte) (string, error) {
	dir, cleanup, err := tempDir("orion-plan-")
	if err != nil {
		return "", err
	}
	defer cleanup()

	// The desired specification is fed on stdin: the command compares it
	// with the state saved for the workspace and prints the difference.
	stdout, err := r.run(ctx, workspace, dir, bytes.NewReader(desired), "plan", "-input=false", "-no-color")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(stdout), nil
}

// run executes the binary in dir with a bounded context. Error messages
// carry the workspace and the command output but never the environment, so
// credential values cannot leak through logs.
func (r *ExecRunner) run(ctx context.Context, workspace, dir string, stdin *bytes.Reader, args ...string) (string, error) {
	bin, err := r.Resolve()
	if err != nil {
		return "", err
	}
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, bin, args...)
	cmd.Dir = dir
	if stdin != nil {
		cmd.Stdin = stdin
	}
	cmd.Env = append(os.Environ(), "TF_WORKSPACE="+workspace)
	if r.Env != nil {
		cmd.Env = append(cmd.Env, r.Env(workspace)...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if runCtx.Err() != nil {
			return "", fmt.Errorf("runner: %s %s for workspace %s: %w", filepath.Base(bin), args[0], workspace, runCtx.Err())
		}
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if detail == "" {
			return "", fmt.Errorf("runner: %s %s for workspace %s: %w", filepath.Base(bin), args[0], workspace, err)
		}
		return "", fmt.Errorf("runner: %s %s for workspace %s: %w: %s", filepath.Base(bin), args[0], workspace, err, detail)
	}
	return stdout.String(), nil
}

// tempDir creates a private working directory for one command.
func tempDir(pattern string) (string, func(), error) {
	dir, err := os.MkdirTemp("", pattern)
	if err != nil {
		return "", func() {}, fmt.Errorf("runner: create working directory: %w", err)
	}
	return dir, func() { os.RemoveAll(dir) }, nil
}
