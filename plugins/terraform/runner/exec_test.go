package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeScript installs an executable shell script and returns its path.
func writeScript(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	return path
}

func TestResolveReportsMissingBinary(t *testing.T) {
	t.Setenv(BinaryEnv, "")
	r := &ExecRunner{LookPath: func(string) (string, error) { return "", exec.ErrNotFound }}

	_, err := r.Resolve()
	if err == nil {
		t.Fatal("Resolve accepted a host without terraform or tofu")
	}
	var notFound *BinaryNotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("error = %T %v, want *BinaryNotFoundError", err, err)
	}
	if notFound.Binary != DefaultBinary {
		t.Errorf("Binary = %q, want %q", notFound.Binary, DefaultBinary)
	}
	if !strings.Contains(err.Error(), "terraform") {
		t.Errorf("error %q does not name the missing binary", err)
	}
}

func TestResolvePrefersConfiguredBinary(t *testing.T) {
	t.Setenv(BinaryEnv, "")
	r := &ExecRunner{
		Bin: "custom-tf",
		LookPath: func(name string) (string, error) {
			if name == "custom-tf" {
				return "/usr/local/bin/custom-tf", nil
			}
			return "", exec.ErrNotFound
		},
	}
	path, err := r.Resolve()
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if path != "/usr/local/bin/custom-tf" {
		t.Errorf("path = %q, want /usr/local/bin/custom-tf", path)
	}
}

func TestResolveHonoursBinaryEnv(t *testing.T) {
	explicit := filepath.Join(t.TempDir(), "tofu-alt")
	if err := os.WriteFile(explicit, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write binary: %v", err)
	}
	t.Setenv(BinaryEnv, explicit)

	r := &ExecRunner{LookPath: func(string) (string, error) { return "", exec.ErrNotFound }}
	path, err := r.Resolve()
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if path != explicit {
		t.Errorf("path = %q, want %q", path, explicit)
	}

	// A configured binary that does not exist is reported by name.
	t.Setenv(BinaryEnv, filepath.Join(t.TempDir(), "missing-tf"))
	if _, err := r.Resolve(); err == nil {
		t.Fatal("Resolve accepted a configured binary that does not exist")
	} else {
		var notFound *BinaryNotFoundError
		if !errors.As(err, &notFound) {
			t.Fatalf("error = %T %v, want *BinaryNotFoundError", err, err)
		}
	}
}

func TestResolveFallsBackToTofu(t *testing.T) {
	t.Setenv(BinaryEnv, "")
	r := &ExecRunner{
		LookPath: func(name string) (string, error) {
			if name == FallbackBinary {
				return "/usr/bin/tofu", nil
			}
			return "", exec.ErrNotFound
		},
	}
	path, err := r.Resolve()
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if path != "/usr/bin/tofu" {
		t.Errorf("path = %q, want /usr/bin/tofu", path)
	}
}

func TestExecRunnerApplyDestroyAndPlanDiff(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "calls.log")
	script := writeScript(t, "terraform", `
echo "args:$@" >> "$ORION_TEST_LOG"
echo "workspace:$TF_WORKSPACE" >> "$ORION_TEST_LOG"
echo "token:$ORION_TOKEN" >> "$ORION_TEST_LOG"
case "$1" in
  apply) echo '{"version":4,"serial":1}' ;;
  plan) echo '  ~ resource.changed' ;;
  destroy) echo 'destroyed' ;;
esac
`)
	r := &ExecRunner{
		Bin: script,
		Env: func(workspace string) []string {
			return []string{"ORION_TEST_LOG=" + logPath, "ORION_TOKEN=super-secret"}
		},
	}
	ctx := context.Background()

	patch, err := r.Apply(ctx, "prod", []byte(`{"plan":"planfile"}`))
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if string(patch) != `{"version":4,"serial":1}` {
		t.Errorf("patch = %q, want the trimmed stdout of the command", patch)
	}

	diff, err := r.PlanDiff(ctx, "prod", []byte(`{"desired":true}`))
	if err != nil {
		t.Fatalf("PlanDiff: %v", err)
	}
	if diff != "~ resource.changed" {
		t.Errorf("diff = %q, want %q", diff, "~ resource.changed")
	}

	if err := r.Destroy(ctx, "prod"); err != nil {
		t.Fatalf("Destroy: %v", err)
	}

	logged, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read call log: %v", err)
	}
	content := string(logged)
	if !strings.Contains(content, "args:apply") || !strings.Contains(content, "args:plan") || !strings.Contains(content, "args:destroy") {
		t.Errorf("call log does not record every command:\n%s", content)
	}
	if !strings.Contains(content, "workspace:prod") {
		t.Errorf("call log does not record TF_WORKSPACE:\n%s", content)
	}
	if !strings.Contains(content, "token:super-secret") {
		t.Errorf("credential environment was not passed to the child process:\n%s", content)
	}
}

func TestExecRunnerMissingBinaryFailsEveryOperation(t *testing.T) {
	t.Setenv(BinaryEnv, "")
	r := &ExecRunner{
		Bin:      "no-such-terraform-binary",
		LookPath: func(string) (string, error) { return "", exec.ErrNotFound },
		Env:      func(string) []string { return []string{"ORION_TOKEN=super-secret"} },
	}
	ctx := context.Background()

	if _, err := r.Apply(ctx, "prod", nil); !isBinaryNotFound(err) {
		t.Errorf("Apply error = %v, want *BinaryNotFoundError", err)
	}
	if err := r.Destroy(ctx, "prod"); !isBinaryNotFound(err) {
		t.Errorf("Destroy error = %v, want *BinaryNotFoundError", err)
	}
	if _, err := r.PlanDiff(ctx, "prod", nil); !isBinaryNotFound(err) {
		t.Errorf("PlanDiff error = %v, want *BinaryNotFoundError", err)
	}
}

func TestExecRunnerReportsCommandFailure(t *testing.T) {
	script := writeScript(t, "terraform", `echo "provider rejected the plan" >&2
exit 1
`)
	r := &ExecRunner{Bin: script}

	_, err := r.Apply(context.Background(), "prod", nil)
	if err == nil {
		t.Fatal("Apply accepted a failing command")
	}
	if !strings.Contains(err.Error(), "provider rejected the plan") {
		t.Errorf("error %q does not carry the command output", err)
	}
	if !strings.Contains(err.Error(), "prod") {
		t.Errorf("error %q does not name the workspace", err)
	}
}

func TestExecRunnerBoundsExecutionTime(t *testing.T) {
	script := writeScript(t, "terraform", "exec sleep 5\n")
	r := &ExecRunner{Bin: script, Timeout: 50 * time.Millisecond}

	start := time.Now()
	err := r.Destroy(context.Background(), "prod")
	if err == nil {
		t.Fatal("Destroy accepted a command that exceeded its timeout")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("command ran for %s, timeout was not enforced", elapsed)
	}
	if !strings.Contains(err.Error(), "deadline exceeded") {
		t.Errorf("error %q does not report the deadline", err)
	}
}

func isBinaryNotFound(err error) bool {
	var notFound *BinaryNotFoundError
	return errors.As(err, &notFound)
}
