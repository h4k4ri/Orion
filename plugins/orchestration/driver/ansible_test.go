package driver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/horizon/orion/plugins/orchestration/stack"
)

const ansibleStub = `#!/bin/sh
if [ -n "$FAKE_ANSIBLE_LOG" ]; then printf '%s\n' "$*" >> "$FAKE_ANSIBLE_LOG"; fi
case "$*" in
  *--syntax-check*) if [ -n "$FAKE_ANSIBLE_SYNTAX_ERROR" ]; then exit 1; fi ;;
esac
if [ -n "$FAKE_ANSIBLE_FAIL" ]; then exit 1; fi
exit 0
`

func useFakeAnsible(t *testing.T) string {
	t.Helper()
	binDir := t.TempDir()
	installFakeCommand(t, binDir, "ansible-playbook", ansibleStub)
	logPath := filepath.Join(t.TempDir(), "ansible.log")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_ANSIBLE_LOG", logPath)
	return logPath
}

func TestAnsibleDriverLifecycle(t *testing.T) {
	logPath := useFakeAnsible(t)
	workDir := t.TempDir()
	drv, err := NewAnsibleDriver(Config{WorkDir: workDir})
	if err != nil {
		t.Fatalf("new driver: %v", err)
	}
	st := &stack.Stack{ID: "stack-1", Variables: map[string]interface{}{
		"password":           "secret",
		"password_sensitive": true,
		"region":             "eu west",
		"flag":               true,
		"replicas":           3,
		"zones":              []interface{}{"a"},
		"labels":             map[string]interface{}{"team": "platform"},
	}}
	template := &stack.Template{Content: "- hosts: all\n  tasks: []\n"}

	if err := drv.Create(context.Background(), st, template); err != nil {
		t.Fatalf("create: %v", err)
	}
	if st.State != stack.StackStateCompleted {
		t.Fatalf("unexpected state after create: %s", st.State)
	}
	stackDir := filepath.Join(workDir, "stack-1")
	playbook, err := os.ReadFile(filepath.Join(stackDir, "playbook.yml"))
	if err != nil {
		t.Fatalf("read playbook: %v", err)
	}
	if string(playbook) != template.Content {
		t.Fatalf("unexpected playbook: %s", playbook)
	}
	inventory, err := os.ReadFile(filepath.Join(stackDir, "inventory"))
	if err != nil {
		t.Fatalf("read inventory: %v", err)
	}
	if !strings.Contains(string(inventory), "localhost ansible_connection=local") {
		t.Fatalf("unexpected inventory: %s", inventory)
	}
	vars, err := os.ReadFile(filepath.Join(stackDir, "group_vars", "all", "main.yml"))
	if err != nil {
		t.Fatalf("read vars: %v", err)
	}
	for _, want := range []string{"---", `password: "{{ password }}"`, `region: "eu west"`, "flag: true", "replicas: 3", "zones: [a]", "labels: {team: platform}"} {
		if !strings.Contains(string(vars), want) {
			t.Fatalf("vars missing %q in:\n%s", want, vars)
		}
	}
	log := readLog(t, logPath)
	if !strings.Contains(log, "playbook.yml") || !strings.Contains(log, "--tags create") || !strings.Contains(log, "stack_id=stack-1") {
		t.Fatalf("unexpected ansible invocation:\n%s", log)
	}

	updateTemplate := &stack.Template{Content: "- hosts: all\n  tasks: [debug]\n"}
	st.Variables = map[string]interface{}{"region": "us-east"}
	if err := drv.Update(context.Background(), st, updateTemplate); err != nil {
		t.Fatalf("update: %v", err)
	}
	playbook, err = os.ReadFile(filepath.Join(stackDir, "playbook.yml"))
	if err != nil {
		t.Fatalf("read updated playbook: %v", err)
	}
	if string(playbook) != updateTemplate.Content {
		t.Fatalf("update did not rewrite playbook: %s", playbook)
	}
	if err := drv.Update(context.Background(), st, nil); err != nil {
		t.Fatalf("update without template: %v", err)
	}

	if err := drv.Check(context.Background(), st); err != nil {
		t.Fatalf("check: %v", err)
	}
	if !strings.Contains(readLog(t, logPath), "--syntax-check") {
		t.Fatal("check did not run syntax check")
	}
	if err := drv.Suspend(context.Background(), st); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	if err := drv.Resume(context.Background(), st); err != nil {
		t.Fatalf("resume: %v", err)
	}

	if err := os.WriteFile(filepath.Join(stackDir, "output.json"), []byte(`{"ip":"10.0.0.9"}`), 0o600); err != nil {
		t.Fatalf("write outputs: %v", err)
	}
	outputs, err := drv.GetOutputs(context.Background(), st)
	if err != nil {
		t.Fatalf("get outputs: %v", err)
	}
	if outputs["ip"] != "10.0.0.9" {
		t.Fatalf("unexpected outputs: %#v", outputs)
	}

	if err := drv.Delete(context.Background(), st); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := os.Stat(stackDir); !os.IsNotExist(err) {
		t.Fatalf("stack dir should be removed, stat err = %v", err)
	}
	if st.State != stack.StackStateCompleted {
		t.Fatalf("unexpected state after delete: %s", st.State)
	}
	if err := drv.Delete(context.Background(), &stack.Stack{ID: "stack-1"}); err != nil {
		t.Fatalf("delete of missing stack should succeed: %v", err)
	}
	if err := drv.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestAnsibleDriverCreateError(t *testing.T) {
	useFakeAnsible(t)
	drv, err := NewAnsibleDriver(Config{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("new driver: %v", err)
	}
	t.Setenv("FAKE_ANSIBLE_FAIL", "1")
	st := &stack.Stack{ID: "stack-create"}
	if err := drv.Create(context.Background(), st, &stack.Template{Content: "- hosts: all\n"}); err == nil {
		t.Fatal("expected create failure")
	}
	if st.State != stack.StackStateFailed {
		t.Fatalf("state should be failed, got %s", st.State)
	}
}

func TestAnsibleDriverUpdateError(t *testing.T) {
	useFakeAnsible(t)
	drv, err := NewAnsibleDriver(Config{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("new driver: %v", err)
	}
	st := &stack.Stack{ID: "stack-update"}
	if err := drv.Create(context.Background(), st, &stack.Template{Content: "- hosts: all\n"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Setenv("FAKE_ANSIBLE_FAIL", "1")
	if err := drv.Update(context.Background(), st, &stack.Template{Content: "- hosts: all\n"}); err == nil {
		t.Fatal("expected update failure")
	}
	if st.State != stack.StackStateFailed {
		t.Fatalf("state should be failed, got %s", st.State)
	}
}

func TestAnsibleDriverDeleteError(t *testing.T) {
	useFakeAnsible(t)
	drv, err := NewAnsibleDriver(Config{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("new driver: %v", err)
	}
	st := &stack.Stack{ID: "stack-delete"}
	if err := drv.Create(context.Background(), st, &stack.Template{Content: "- hosts: all\n"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Setenv("FAKE_ANSIBLE_FAIL", "1")
	if err := drv.Delete(context.Background(), st); err == nil {
		t.Fatal("expected delete failure")
	}
	if st.State != stack.StackStateFailed {
		t.Fatalf("state should be failed, got %s", st.State)
	}
}

func TestAnsibleDriverCheckError(t *testing.T) {
	useFakeAnsible(t)
	drv, err := NewAnsibleDriver(Config{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("new driver: %v", err)
	}
	st := &stack.Stack{ID: "stack-check"}
	if err := drv.Create(context.Background(), st, &stack.Template{Content: "- hosts: all\n"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Setenv("FAKE_ANSIBLE_SYNTAX_ERROR", "1")
	if err := drv.Check(context.Background(), st); err == nil {
		t.Fatal("expected syntax check failure")
	}
}

func TestAnsibleDriverGetOutputsErrors(t *testing.T) {
	drv, err := NewAnsibleDriver(Config{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("new driver: %v", err)
	}
	st := &stack.Stack{ID: "stack-outputs"}
	if _, err := drv.GetOutputs(context.Background(), st); err == nil {
		t.Fatal("expected missing outputs error")
	}
	stackDir := filepath.Join(t.TempDir(), "stack-outputs")
	if err := os.MkdirAll(stackDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	drv = &AnsibleDriver{workDir: filepath.Dir(stackDir)}
	if err := os.WriteFile(filepath.Join(stackDir, "output.json"), []byte("not-json"), 0o600); err != nil {
		t.Fatalf("write outputs: %v", err)
	}
	if _, err := drv.GetOutputs(context.Background(), st); err == nil {
		t.Fatal("expected invalid outputs error")
	}
}

func TestNewAnsibleDriverWorkDirError(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if _, err := NewAnsibleDriver(Config{WorkDir: filepath.Join(file, "nested")}); err == nil {
		t.Fatal("expected work dir creation error")
	}
}

func TestFormatAnsibleVar(t *testing.T) {
	cases := []struct {
		value interface{}
		want  string
	}{
		{"plain", "plain"},
		{"with space", `"with space"`},
		{"{{ lookup('env','HOME') }}", `"{{ lookup('env','HOME') }}"`},
		{true, "true"},
		{4, "4"},
		{int64(5), "5"},
		{1.5, "1.5"},
		{[]interface{}{"a b", 2}, `["a b", 2]`},
		{map[string]interface{}{"key": "value"}, "{key: value}"},
		{struct{ Name string }{"x"}, `"{x}"`},
	}
	for _, tc := range cases {
		if got := formatAnsibleVar(tc.value); got != tc.want {
			t.Fatalf("formatAnsibleVar(%#v) = %q, want %q", tc.value, got, tc.want)
		}
	}
}
