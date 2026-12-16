package driver

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fakeCommandScript = `#!/bin/sh
name=$(basename "$0")
{
  printf '%s' "$name"
  for arg in "$@"; do printf ' %s' "$arg"; done
  printf '\n'
} >> "$ORION_TEST_CMD_LOG"
if [ -n "$ORION_TEST_STDIN_LOG" ]; then cat >> "$ORION_TEST_STDIN_LOG"; fi
for candidate in $ORION_TEST_FAIL_CMDS; do
  if [ "$candidate" = "$name" ]; then
    printf '%s' "${ORION_TEST_STDERR:-fake failure}" >&2
    exit 1
  fi
done
if [ -n "$ORION_TEST_STDERR" ]; then printf '%s' "$ORION_TEST_STDERR" >&2; fi
if [ -n "$ORION_TEST_STDOUT" ]; then printf '%s' "$ORION_TEST_STDOUT"; fi
exit 0
`

func installFakeCommands(t *testing.T, names ...string) {
	t.Helper()
	dir := t.TempDir()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(fakeCommandScript), 0o750); err != nil {
			t.Fatalf("write fake %s: %v", name, err)
		}
	}
	t.Setenv("ORION_TEST_CMD_LOG", filepath.Join(dir, "commands.log"))
	t.Setenv("ORION_TEST_STDIN_LOG", filepath.Join(dir, "stdin.log"))
	t.Setenv("ORION_TEST_STDOUT", "")
	t.Setenv("ORION_TEST_STDERR", "")
	t.Setenv("ORION_TEST_FAIL_CMDS", "")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

func setCommandOutput(t *testing.T, stdout string) {
	t.Helper()
	t.Setenv("ORION_TEST_STDOUT", stdout)
}

func setCommandFailure(t *testing.T, stderr string, names ...string) {
	t.Helper()
	t.Setenv("ORION_TEST_STDERR", stderr)
	t.Setenv("ORION_TEST_FAIL_CMDS", strings.Join(names, " "))
}

func readCalls(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(os.Getenv("ORION_TEST_CMD_LOG"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		t.Fatalf("read command log: %v", err)
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func requireCall(t *testing.T, want string) {
	t.Helper()
	calls := readCalls(t)
	for _, call := range calls {
		if call == want {
			return
		}
	}
	t.Fatalf("missing command %q in %v", want, calls)
}

func writeKubeconfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kubeconfig")
	content := `apiVersion: v1
kind: Config
clusters:
  - name: test
    cluster:
      server: https://127.0.0.1:6443
      insecure-skip-tls-verify: true
contexts:
  - name: test
    context:
      cluster: test
      user: test
current-context: test
users:
  - name: test
    user:
      token: test-token
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write kubeconfig: %v", err)
	}
	return path
}
