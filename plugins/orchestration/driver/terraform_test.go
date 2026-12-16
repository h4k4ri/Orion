package driver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/horizon/orion/plugins/orchestration/stack"
)

const terraformStub = `#!/bin/sh
if [ -n "$FAKE_TERRAFORM_LOG" ]; then printf '%s\n' "$*" >> "$FAKE_TERRAFORM_LOG"; fi
case "$1" in
  init) if [ -n "$FAKE_TERRAFORM_INIT_ERROR" ]; then exit 1; fi ;;
  apply) if [ -n "$FAKE_TERRAFORM_APPLY_ERROR" ]; then exit 1; fi ;;
  destroy) if [ -n "$FAKE_TERRAFORM_DESTROY_ERROR" ]; then exit 1; fi ;;
  validate) if [ -n "$FAKE_TERRAFORM_VALIDATE_ERROR" ]; then exit 1; fi ;;
  plan) if [ -n "$FAKE_TERRAFORM_PLAN_ERROR" ]; then exit 1; fi ;;
  output)
    if [ -n "$FAKE_TERRAFORM_OUTPUT_ERROR" ]; then exit 1; fi
    if [ -n "$FAKE_TERRAFORM_OUTPUT_INVALID" ]; then printf 'not-json'; exit 0; fi
    printf '%s' '{"ip":{"value":"10.0.0.5"},"ports":{"value":["80"]},"flat":"ignored"}'
    ;;
esac
exit 0
`

func installFakeCommand(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
		t.Fatalf("write fake %s: %v", name, err)
	}
}

func useFakeTerraform(t *testing.T) string {
	t.Helper()
	binDir := t.TempDir()
	installFakeCommand(t, binDir, "terraform", terraformStub)
	logPath := filepath.Join(t.TempDir(), "terraform.log")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_TERRAFORM_LOG", logPath)
	return logPath
}

func readLog(t *testing.T, path string) string {
	t.Helper()
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fake log: %v", err)
	}
	return string(payload)
}

func TestTerraformDriverLifecycle(t *testing.T) {
	logPath := useFakeTerraform(t)
	workDir := t.TempDir()
	drv, err := NewTerraformDriver(Config{WorkDir: workDir})
	if err != nil {
		t.Fatalf("new driver: %v", err)
	}

	st := &stack.Stack{ID: "stack-1", Variables: map[string]interface{}{
		"region":  "eu-west",
		"label":   "eu west",
		"literal": "{not-a-map}",
		"debug":   true,
		"count":   2,
		"ratio":   1.5,
		"zones":   []interface{}{"a", "b b"},
		"tags":    map[string]interface{}{"team": "platform"},
	}}
	template := &stack.Template{Content: `variable "region" {}`}

	if err := drv.Create(context.Background(), st, template); err != nil {
		t.Fatalf("create: %v", err)
	}
	if st.State != stack.StackStateCompleted {
		t.Fatalf("unexpected state after create: %s", st.State)
	}
	mainFile, err := os.ReadFile(filepath.Join(workDir, "stack-1", "main.tf"))
	if err != nil {
		t.Fatalf("read main.tf: %v", err)
	}
	if string(mainFile) != template.Content {
		t.Fatalf("unexpected main.tf content: %s", mainFile)
	}
	vars, err := os.ReadFile(filepath.Join(workDir, "stack-1", "terraform.tfvars"))
	if err != nil {
		t.Fatalf("read tfvars: %v", err)
	}
	for _, want := range []string{
		"region = eu-west",
		`label = "eu west"`,
		`literal = "{not-a-map}"`,
		"debug = true",
		"count = 2",
		"ratio = 1.5",
		`zones = [a, "b b"]`,
		"tags = {team = platform}",
	} {
		if !strings.Contains(string(vars), want) {
			t.Fatalf("tfvars missing %q in:\n%s", want, vars)
		}
	}

	log := readLog(t, logPath)
	if !strings.Contains(log, "init") || !strings.Contains(log, "apply -auto-approve -input=false") {
		t.Fatalf("unexpected terraform calls:\n%s", log)
	}

	updateTemplate := &stack.Template{Content: `variable "region" { default = "us" }`}
	st.Variables = map[string]interface{}{"region": "us-east"}
	if err := drv.Update(context.Background(), st, updateTemplate); err != nil {
		t.Fatalf("update: %v", err)
	}
	mainFile, err = os.ReadFile(filepath.Join(workDir, "stack-1", "main.tf"))
	if err != nil {
		t.Fatalf("read updated main.tf: %v", err)
	}
	if string(mainFile) != updateTemplate.Content {
		t.Fatalf("update did not rewrite main.tf: %s", mainFile)
	}
	vars, err = os.ReadFile(filepath.Join(workDir, "stack-1", "terraform.tfvars"))
	if err != nil {
		t.Fatalf("read updated tfvars: %v", err)
	}
	if !strings.Contains(string(vars), "region = us-east") {
		t.Fatalf("update did not rewrite tfvars: %s", vars)
	}
	if err := drv.Update(context.Background(), st, nil); err != nil {
		t.Fatalf("update without template: %v", err)
	}

	if err := drv.Check(context.Background(), st); err != nil {
		t.Fatalf("check: %v", err)
	}
	log = readLog(t, logPath)
	if !strings.Contains(log, "validate") || !strings.Contains(log, "plan -input=false -out=tfplan") {
		t.Fatalf("check did not validate and plan:\n%s", log)
	}

	outputs, err := drv.GetOutputs(context.Background(), st)
	if err != nil {
		t.Fatalf("get outputs: %v", err)
	}
	if outputs["ip"] != "10.0.0.5" {
		t.Fatalf("unexpected ip output: %#v", outputs)
	}
	if _, ok := outputs["flat"]; ok {
		t.Fatalf("non-object output should be dropped: %#v", outputs)
	}

	if err := drv.Delete(context.Background(), st); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workDir, "stack-1")); !os.IsNotExist(err) {
		t.Fatalf("stack dir should be removed, stat err = %v", err)
	}
	if st.State != stack.StackStateCompleted {
		t.Fatalf("unexpected state after delete: %s", st.State)
	}
	if err := drv.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestTerraformDriverCreateErrors(t *testing.T) {
	useFakeTerraform(t)
	drv, err := NewTerraformDriver(Config{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("new driver: %v", err)
	}
	st := &stack.Stack{ID: "stack-init"}
	t.Setenv("FAKE_TERRAFORM_INIT_ERROR", "1")
	if err := drv.Create(context.Background(), st, &stack.Template{Content: "#"}); err == nil {
		t.Fatal("expected init failure")
	}
	t.Setenv("FAKE_TERRAFORM_INIT_ERROR", "")
	t.Setenv("FAKE_TERRAFORM_APPLY_ERROR", "1")
	st = &stack.Stack{ID: "stack-apply"}
	if err := drv.Create(context.Background(), st, &stack.Template{Content: "#"}); err == nil {
		t.Fatal("expected apply failure")
	}
	if st.State != stack.StackStateFailed {
		t.Fatalf("state should be failed, got %s", st.State)
	}
}

func TestTerraformDriverUpdateErrors(t *testing.T) {
	useFakeTerraform(t)
	drv, err := NewTerraformDriver(Config{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("new driver: %v", err)
	}
	st := &stack.Stack{ID: "stack-update"}
	if err := drv.Create(context.Background(), st, &stack.Template{Content: "#"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Setenv("FAKE_TERRAFORM_APPLY_ERROR", "1")
	if err := drv.Update(context.Background(), st, &stack.Template{Content: "#"}); err == nil {
		t.Fatal("expected update failure")
	}
	if st.State != stack.StackStateFailed {
		t.Fatalf("state should be failed, got %s", st.State)
	}
}

func TestTerraformDriverDeletePaths(t *testing.T) {
	useFakeTerraform(t)
	workDir := t.TempDir()
	drv, err := NewTerraformDriver(Config{WorkDir: workDir})
	if err != nil {
		t.Fatalf("new driver: %v", err)
	}
	if err := drv.Delete(context.Background(), &stack.Stack{ID: "missing"}); err != nil {
		t.Fatalf("delete of missing stack should succeed: %v", err)
	}

	st := &stack.Stack{ID: "stack-delete"}
	if err := drv.Create(context.Background(), st, &stack.Template{Content: "#"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Setenv("FAKE_TERRAFORM_DESTROY_ERROR", "1")
	if err := drv.Delete(context.Background(), st); err == nil {
		t.Fatal("expected destroy failure")
	}
	if st.State != stack.StackStateFailed {
		t.Fatalf("state should be failed, got %s", st.State)
	}
}

func TestTerraformDriverSuspendResumeUnsupported(t *testing.T) {
	drv, err := NewTerraformDriver(Config{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("new driver: %v", err)
	}
	st := &stack.Stack{ID: "stack"}
	if err := drv.Suspend(context.Background(), st); err == nil {
		t.Fatal("expected suspend to be unsupported")
	}
	if err := drv.Resume(context.Background(), st); err == nil {
		t.Fatal("expected resume to be unsupported")
	}
}

func TestTerraformDriverCheckErrors(t *testing.T) {
	useFakeTerraform(t)
	drv, err := NewTerraformDriver(Config{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("new driver: %v", err)
	}
	st := &stack.Stack{ID: "stack-check"}
	t.Setenv("FAKE_TERRAFORM_VALIDATE_ERROR", "1")
	if err := drv.Check(context.Background(), st); err == nil {
		t.Fatal("expected validate failure")
	}
	t.Setenv("FAKE_TERRAFORM_VALIDATE_ERROR", "")
	t.Setenv("FAKE_TERRAFORM_PLAN_ERROR", "1")
	if err := drv.Check(context.Background(), st); err == nil {
		t.Fatal("expected plan failure")
	}
}

func TestTerraformDriverGetOutputsErrors(t *testing.T) {
	useFakeTerraform(t)
	drv, err := NewTerraformDriver(Config{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("new driver: %v", err)
	}
	st := &stack.Stack{ID: "stack-output"}
	t.Setenv("FAKE_TERRAFORM_OUTPUT_ERROR", "1")
	if _, err := drv.GetOutputs(context.Background(), st); err == nil {
		t.Fatal("expected output command failure")
	}
	t.Setenv("FAKE_TERRAFORM_OUTPUT_ERROR", "")
	t.Setenv("FAKE_TERRAFORM_OUTPUT_INVALID", "1")
	if _, err := drv.GetOutputs(context.Background(), st); err == nil {
		t.Fatal("expected invalid output error")
	}
}

func TestNewTerraformDriverWorkDirError(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if _, err := NewTerraformDriver(Config{WorkDir: filepath.Join(file, "nested")}); err == nil {
		t.Fatal("expected work dir creation error")
	}
}

func TestFormatVarValue(t *testing.T) {
	cases := []struct {
		value interface{}
		want  string
	}{
		{"plain", "plain"},
		{"with space", `"with space"`},
		{"{json}", `"{json}"`},
		{"[list]", `"[list]"`},
		{true, "true"},
		{false, "false"},
		{7, "7"},
		{int64(8), "8"},
		{2.25, "2.25"},
		{[]interface{}{"a b", 1}, `["a b", 1]`},
		{map[string]interface{}{"key": "value"}, "{key = value}"},
		{struct{ Name string }{"x"}, `"{x}"`},
	}
	for _, tc := range cases {
		if got := formatVarValue(tc.value); got != tc.want {
			t.Fatalf("formatVarValue(%#v) = %q, want %q", tc.value, got, tc.want)
		}
	}
}
