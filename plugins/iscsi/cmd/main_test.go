package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/horizon/orion/sdk/go/plugin"
)

const fakeCLIScript = `#!/bin/sh
name=$(basename "$0")
{
	printf '%s' "$name"
	for arg in "$@"; do printf ' %s' "$arg"; done
	printf '\n'
} >> "$FAKE_EXEC_LOG"
if [ -n "$FAKE_EXEC_STDIN" ]; then cat > "$FAKE_EXEC_STDIN"; else cat > /dev/null; fi
case "$name" in
truncate)
	eval "last=\${$#}"
	: > "$last"
	;;
esac
if [ -n "$FAKE_EXEC_STDOUT" ]; then cat "$FAKE_EXEC_STDOUT"; fi
if [ -n "$FAKE_EXEC_STDERR" ]; then cat "$FAKE_EXEC_STDERR" >&2; fi
if [ -n "$FAKE_EXEC_FAIL_AT" ] && [ "$(wc -l < "$FAKE_EXEC_LOG")" -ge "$(cat "$FAKE_EXEC_FAIL_AT")" ]; then
	exit 1
fi
if [ -n "$FAKE_EXEC_EXIT" ]; then exit "$(cat "$FAKE_EXEC_EXIT")"; fi
exit 0
`

type fakeCLI struct {
	t       *testing.T
	logPath string
}

func newFakeCLI(t *testing.T, names ...string) *fakeCLI {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o750); err != nil {
		t.Fatalf("create fake bin dir: %v", err)
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(fakeCLIScript), 0o755); err != nil {
			t.Fatalf("write fake %s: %v", name, err)
		}
	}
	logPath := filepath.Join(dir, "calls.log")
	if err := os.WriteFile(logPath, nil, 0o600); err != nil {
		t.Fatalf("create call log: %v", err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_EXEC_LOG", logPath)
	return &fakeCLI{t: t, logPath: logPath}
}

func (f *fakeCLI) option(name, content string) *fakeCLI {
	f.t.Helper()
	path := filepath.Join(filepath.Dir(f.logPath), name+".txt")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		f.t.Fatalf("write fake option %s: %v", name, err)
	}
	f.t.Setenv("FAKE_EXEC_"+name, path)
	return f
}

func (f *fakeCLI) calls() []string {
	f.t.Helper()
	data, err := os.ReadFile(f.logPath)
	if err != nil {
		f.t.Fatalf("read call log: %v", err)
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func (f *fakeCLI) requireCall(t *testing.T, want string) {
	t.Helper()
	for _, call := range f.calls() {
		if call == want {
			return
		}
	}
	t.Fatalf("missing command %q in calls %v", want, f.calls())
}

func requireResourceSuccess(t *testing.T, resp *plugin.ResourceResponse) map[string]interface{} {
	t.Helper()
	if resp == nil {
		t.Fatal("nil response")
	}
	if !resp.Success || resp.Error != nil {
		t.Fatalf("expected success, got %#v", resp)
	}
	var result map[string]interface{}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode result: %v (%s)", err, resp.Result)
	}
	return result
}

func requireResourceError(t *testing.T, resp *plugin.ResourceResponse, code string) {
	t.Helper()
	if resp == nil {
		t.Fatal("nil response")
	}
	if resp.Success || resp.Error == nil {
		t.Fatalf("expected error %s, got %#v", code, resp)
	}
	if resp.Error.Code != code {
		t.Fatalf("expected error code %s, got %s", code, resp.Error.Code)
	}
	if resp.Error.Message == "" {
		t.Fatal("expected error message")
	}
}

func requireRelationshipSuccess(t *testing.T, resp *plugin.RelationshipResponse) map[string]interface{} {
	t.Helper()
	if resp == nil || !resp.Success || resp.Error != nil {
		t.Fatalf("expected relationship success, got %#v", resp)
	}
	var result map[string]interface{}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode relationship result: %v", err)
	}
	return result
}

func resourceRequest(payload string) *plugin.ResourceRequest {
	return &plugin.ResourceRequest{Operation: "test", Payload: []byte(payload)}
}

func setISCSIConfig(t *testing.T, root string) {
	t.Helper()
	t.Setenv("ORION_ISCSI_PORTAL", "0.0.0.0:3260")
	t.Setenv("ORION_ISCSI_BACKING_ROOT", root)
	t.Setenv("ORION_ISCSI_TARGET_PREFIX", "iqn.2026-01.io.orion")
}

func TestSplitPortal(t *testing.T) {
	if host, port, err := splitPortal("0.0.0.0:3260"); err != nil || host != "0.0.0.0" || port != "3260" {
		t.Fatalf("unexpected split: %q %q %v", host, port, err)
	}
	if host, port, err := splitPortal("iscsi.example.com:3261"); err != nil || host != "iscsi.example.com" || port != "3261" {
		t.Fatalf("unexpected split: %q %q %v", host, port, err)
	}
	if host, port, err := splitPortal("10.0.0.1:3260"); err != nil || host != "10.0.0.1" || port != "3260" {
		t.Fatalf("unexpected split: %q %q %v", host, port, err)
	}
	if _, _, err := splitPortal("0.0.0.0"); err == nil {
		t.Fatal("expected error for portal without port")
	}
	if host, port, err := splitPortal("0.0.0.0:"); err != nil || host != "0.0.0.0" || port != "" {
		t.Fatalf("unexpected split: %q %q %v", host, port, err)
	}
	if _, _, err := splitPortal("noport"); err == nil {
		t.Fatal("expected error for portal without separator")
	}
	if _, _, err := splitPortal("a:b:"); err == nil {
		t.Fatal("expected error for portal ending with separator")
	}
	if host, port, err := splitPortal("::1:3260"); err != nil || host != "::1" || port != "3260" {
		t.Fatalf("unexpected split: %q %q %v", host, port, err)
	}
}

func TestLoadConfig(t *testing.T) {
	root := t.TempDir()
	setISCSIConfig(t, root)
	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.portal != "0.0.0.0:3260" || cfg.targetPrefix != "iqn.2026-01.io.orion" || cfg.root != filepath.Clean(root) {
		t.Fatalf("unexpected config: %#v", cfg)
	}

	t.Setenv("ORION_ISCSI_PORTAL", "0.0.0.0")
	if _, err := loadConfig(); err == nil {
		t.Fatal("expected invalid portal error")
	}

	t.Setenv("ORION_ISCSI_PORTAL", "0.0.0.0:3260")
	t.Setenv("ORION_ISCSI_BACKING_ROOT", "relative/iscsi")
	if _, err := loadConfig(); err == nil {
		t.Fatal("expected relative root error")
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	t.Setenv("ORION_ISCSI_PORTAL", "")
	t.Setenv("ORION_ISCSI_BACKING_ROOT", "")
	t.Setenv("ORION_ISCSI_TARGET_PREFIX", "")
	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig with defaults: %v", err)
	}
	if cfg.portal != "0.0.0.0:3260" || cfg.root != "/var/lib/orion/iscsi" || cfg.targetPrefix != "iqn.2026-01.io.orion" {
		t.Fatalf("unexpected defaults: %#v", cfg)
	}
}

func TestValidateName(t *testing.T) {
	valid := []string{"volume-1", "vol_1", "vol.1", "Vol1"}
	for _, name := range valid {
		if err := validateName(name); err != nil {
			t.Fatalf("expected %q to be valid: %v", name, err)
		}
	}
	invalid := []string{"", strings.Repeat("a", 129), "bad name", "bad/name", "bad:name"}
	for _, name := range invalid {
		if err := validateName(name); err == nil {
			t.Fatalf("expected %q to be invalid", name)
		}
	}
}

func TestValidateIQN(t *testing.T) {
	if err := validateIQN("iqn.2026-01.io.orion:vol1"); err != nil {
		t.Fatalf("expected valid IQN: %v", err)
	}
	for _, value := range []string{"", "iqn with space", "iqn/target", "iqn\n"} {
		if err := validateIQN(value); err == nil {
			t.Fatalf("expected %q to be invalid", value)
		}
	}
}

func TestSizeArgument(t *testing.T) {
	cases := map[float64]string{0: "0", -1: "0", 1: "1073741824", 1.5: "1610612736"}
	for input, want := range cases {
		if got := sizeArgument(input); got != want {
			t.Fatalf("sizeArgument(%v) = %q, want %q", input, got, want)
		}
	}
}

func TestFirstNonEmpty(t *testing.T) {
	if got := firstNonEmpty("", "b", "c"); got != "b" {
		t.Fatalf("firstNonEmpty = %q", got)
	}
	if got := firstNonEmpty("", ""); got != "" {
		t.Fatalf("firstNonEmpty = %q", got)
	}
}

func TestRunTargetCLI(t *testing.T) {
	fake := newFakeCLI(t, "targetcli")
	if _, err := runTargetCLI(context.Background()); err == nil {
		t.Fatal("expected error for missing arguments")
	}

	if _, err := runTargetCLI(context.Background(), "iscsi", "create", "iqn.test:vol"); err != nil {
		t.Fatalf("runTargetCLI: %v", err)
	}
	if _, err := runTargetCLI(context.Background(), "/iscsi/iqn.test:vol/tpg1", "ls"); err != nil {
		t.Fatalf("runTargetCLI absolute: %v", err)
	}
	fake.requireCall(t, "targetcli /iscsi create iqn.test:vol")
	fake.requireCall(t, "targetcli /iscsi/iqn.test:vol/tpg1 ls")
	if len(fake.calls()) != 2 {
		t.Fatalf("unexpected calls: %v", fake.calls())
	}
}

func TestRunCommand(t *testing.T) {
	fake := newFakeCLI(t, "echo-tool").
		option("STDOUT", "  hello world  \n")
	output, err := runCommand(context.Background(), "echo-tool", "arg1")
	if err != nil {
		t.Fatalf("runCommand: %v", err)
	}
	if output != "hello world" {
		t.Fatalf("expected trimmed output, got %q", output)
	}
	fake.requireCall(t, "echo-tool arg1")

	fake.option("STDERR", "boom")
	fake.option("EXIT", "2")
	if _, err := runCommand(context.Background(), "echo-tool", "arg2"); err == nil {
		t.Fatal("expected failure")
	} else {
		if !strings.Contains(err.Error(), "boom") || !strings.Contains(err.Error(), "arg2") {
			t.Fatalf("expected error to include command and stderr, got %v", err)
		}
	}
}

func TestHandleCreateWithSize(t *testing.T) {
	root := filepath.Join(t.TempDir(), "backing")
	setISCSIConfig(t, root)
	fake := newFakeCLI(t, "truncate", "targetcli")

	resp, err := handleCreate(context.Background(), resourceRequest(`{"name":"vol1","sizeGb":2}`))
	if err != nil {
		t.Fatalf("handleCreate: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["id"] != "vol1" || result["name"] != "vol1" || result["status"] != "available" {
		t.Fatalf("unexpected result: %#v", result)
	}
	if result["target_iqn"] != "iqn.2026-01.io.orion:vol1" || result["portal"] != "0.0.0.0:3260" {
		t.Fatalf("unexpected result: %#v", result)
	}
	if result["backing_path"] != filepath.Join(root, "vol1.img") || result["lun"].(float64) != 0 {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "truncate -s 2147483648 "+filepath.Join(root, "vol1.img"))
	fake.requireCall(t, "targetcli /backstores/fileio create vol1 "+filepath.Join(root, "vol1.img")+" 2147483648")
	fake.requireCall(t, "targetcli /iscsi create iqn.2026-01.io.orion:vol1")
	fake.requireCall(t, "targetcli /iscsi/iqn.2026-01.io.orion:vol1/tpg1/luns create /backstores/fileio/vol1")
	fake.requireCall(t, "targetcli /iscsi/iqn.2026-01.io.orion:vol1/tpg1/portals create 0.0.0.0 3260")
}

func TestHandleCreateUsesSizeFallback(t *testing.T) {
	root := filepath.Join(t.TempDir(), "backing")
	setISCSIConfig(t, root)
	fake := newFakeCLI(t, "truncate", "targetcli")

	resp, err := handleCreate(context.Background(), resourceRequest(`{"name":"vol1","size":1}`))
	if err != nil {
		t.Fatalf("handleCreate: %v", err)
	}
	requireResourceSuccess(t, resp)
	fake.requireCall(t, "truncate -s 1073741824 "+filepath.Join(root, "vol1.img"))
	fake.requireCall(t, "targetcli /backstores/fileio create vol1 "+filepath.Join(root, "vol1.img")+" 1073741824")
}

func TestHandleCreateWithBackingPath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "backing")
	setISCSIConfig(t, root)
	backing := filepath.Join(t.TempDir(), "existing.img")
	fake := newFakeCLI(t, "truncate", "targetcli")

	resp, err := handleCreate(context.Background(), resourceRequest(`{"name":"vol2","backing_path":"`+backing+`"}`))
	if err != nil {
		t.Fatalf("handleCreate: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["backing_path"] != backing {
		t.Fatalf("unexpected backing path: %#v", result)
	}
	for _, call := range fake.calls() {
		if strings.HasPrefix(call, "truncate") {
			t.Fatalf("truncate must not run when backing_path is provided: %v", fake.calls())
		}
	}
	fake.requireCall(t, "targetcli /backstores/fileio create vol2 "+backing)
}

func TestHandleCreateValidationErrors(t *testing.T) {
	root := filepath.Join(t.TempDir(), "backing")
	setISCSIConfig(t, root)
	newFakeCLI(t, "truncate", "targetcli")

	cases := []struct {
		name    string
		payload string
	}{
		{"invalid json", `{`},
		{"missing name", `{"sizeGb":1}`},
		{"invalid name", `{"name":"bad name","sizeGb":1}`},
		{"missing size", `{"name":"vol1"}`},
		{"relative backing path", `{"name":"vol1","backing_path":"relative.img"}`},
	}
	for _, tc := range cases {
		resp, err := handleCreate(context.Background(), resourceRequest(tc.payload))
		if err != nil {
			t.Fatalf("%s: unexpected error %v", tc.name, err)
		}
		requireResourceError(t, resp, "INVALID_INPUT")
	}
}

func TestHandleCreateConfigErrors(t *testing.T) {
	newFakeCLI(t, "truncate", "targetcli")
	t.Setenv("ORION_ISCSI_PORTAL", "")
	t.Setenv("ORION_ISCSI_BACKING_ROOT", "relative")

	resp, err := handleCreate(context.Background(), resourceRequest(`{"name":"vol1","sizeGb":1}`))
	if err != nil {
		t.Fatalf("handleCreate: %v", err)
	}
	requireResourceError(t, resp, "ISCSI_CONFIG_ERROR")
}

func TestHandleCreateInvalidTargetPrefix(t *testing.T) {
	setISCSIConfig(t, filepath.Join(t.TempDir(), "backing"))
	t.Setenv("ORION_ISCSI_TARGET_PREFIX", "bad/prefix")
	newFakeCLI(t, "truncate", "targetcli")
	backing := filepath.Join(t.TempDir(), "existing.img")

	resp, err := handleCreate(context.Background(), resourceRequest(`{"name":"vol1","backing_path":"`+backing+`"}`))
	if err != nil {
		t.Fatalf("handleCreate: %v", err)
	}
	requireResourceError(t, resp, "INVALID_INPUT")
}

func TestHandleCreateTruncateFailure(t *testing.T) {
	root := filepath.Join(t.TempDir(), "backing")
	setISCSIConfig(t, root)
	newFakeCLI(t, "truncate", "targetcli").option("EXIT", "1")

	resp, err := handleCreate(context.Background(), resourceRequest(`{"name":"vol1","sizeGb":1}`))
	if err != nil {
		t.Fatalf("handleCreate: %v", err)
	}
	requireResourceError(t, resp, "ISCSI_CREATE_FAILED")
}

func TestHandleCreateStageFailures(t *testing.T) {
	cases := []struct {
		name    string
		failAt  string
		code    string
		cleanup bool
	}{
		{"backstore", "2", "ISCSI_BACKSTORE_FAILED", false},
		{"target", "3", "ISCSI_TARGET_FAILED", true},
		{"lun", "4", "ISCSI_LUN_FAILED", true},
		{"portal", "5", "ISCSI_PORTAL_FAILED", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "backing")
			setISCSIConfig(t, root)
			fake := newFakeCLI(t, "truncate", "targetcli").option("FAIL_AT", tc.failAt)

			resp, err := handleCreate(context.Background(), resourceRequest(`{"name":"vol1","sizeGb":1}`))
			if err != nil {
				t.Fatalf("handleCreate: %v", err)
			}
			requireResourceError(t, resp, tc.code)
			if tc.cleanup {
				fake.requireCall(t, "targetcli /iscsi/iqn.2026-01.io.orion:vol1 delete")
				fake.requireCall(t, "targetcli /backstores/fileio vol1 delete")
			} else {
				for _, call := range fake.calls() {
					if strings.Contains(call, "delete") {
						t.Fatalf("unexpected cleanup command: %v", fake.calls())
					}
				}
			}
			if _, err := os.Stat(filepath.Join(root, "vol1.img")); !os.IsNotExist(err) {
				t.Fatalf("expected backing file cleanup, stat err = %v", err)
			}
		})
	}
}

func TestHandleDelete(t *testing.T) {
	root := t.TempDir()
	setISCSIConfig(t, root)
	fake := newFakeCLI(t, "targetcli")
	backing := filepath.Join(root, "vol1.img")
	if err := os.WriteFile(backing, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}

	resp, err := handleDelete(context.Background(), resourceRequest(`{"id":"vol1"}`))
	if err != nil {
		t.Fatalf("handleDelete: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["id"] != "vol1" || result["status"] != "deleted" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "targetcli /iscsi/iqn.2026-01.io.orion:vol1 delete")
	fake.requireCall(t, "targetcli /backstores/fileio vol1 delete")
	if _, err := os.Stat(backing); !os.IsNotExist(err) {
		t.Fatalf("expected backing file removal, stat err = %v", err)
	}
}

func TestHandleDeleteValidation(t *testing.T) {
	setISCSIConfig(t, t.TempDir())
	newFakeCLI(t, "targetcli")
	for _, payload := range []string{`{`, `{}`, `{"id":"bad id"}`} {
		resp, err := handleDelete(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleDelete: %v", err)
		}
		requireResourceError(t, resp, "INVALID_INPUT")
	}
}

func TestHandleDeleteConfigError(t *testing.T) {
	newFakeCLI(t, "targetcli")
	t.Setenv("ORION_ISCSI_PORTAL", "bad")
	t.Setenv("ORION_ISCSI_BACKING_ROOT", "/var/lib/orion/iscsi")
	resp, err := handleDelete(context.Background(), resourceRequest(`{"id":"vol1"}`))
	if err != nil {
		t.Fatalf("handleDelete: %v", err)
	}
	requireResourceError(t, resp, "ISCSI_CONFIG_ERROR")
}

func TestHandleDeleteFailures(t *testing.T) {
	setISCSIConfig(t, t.TempDir())
	newFakeCLI(t, "targetcli").option("FAIL_AT", "1")
	resp, err := handleDelete(context.Background(), resourceRequest(`{"id":"vol1"}`))
	if err != nil {
		t.Fatalf("handleDelete: %v", err)
	}
	requireResourceError(t, resp, "ISCSI_TARGET_DELETE_FAILED")

	newFakeCLI(t, "targetcli").option("FAIL_AT", "2")
	resp, err = handleDelete(context.Background(), resourceRequest(`{"id":"vol1"}`))
	if err != nil {
		t.Fatalf("handleDelete: %v", err)
	}
	requireResourceError(t, resp, "ISCSI_BACKSTORE_DELETE_FAILED")
}

func TestHandleDeleteBackingFileFailure(t *testing.T) {
	root := t.TempDir()
	setISCSIConfig(t, root)
	newFakeCLI(t, "targetcli")
	blocking := filepath.Join(root, "vol1.img")
	if err := os.MkdirAll(filepath.Join(blocking, "nested"), 0o750); err != nil {
		t.Fatal(err)
	}

	resp, err := handleDelete(context.Background(), resourceRequest(`{"id":"vol1"}`))
	if err != nil {
		t.Fatalf("handleDelete: %v", err)
	}
	requireResourceError(t, resp, "ISCSI_FILE_DELETE_FAILED")
}

func TestHandleDeleteMissingBackingFile(t *testing.T) {
	setISCSIConfig(t, t.TempDir())
	newFakeCLI(t, "targetcli")
	resp, err := handleDelete(context.Background(), resourceRequest(`{"id":"absent"}`))
	if err != nil {
		t.Fatalf("handleDelete: %v", err)
	}
	requireResourceSuccess(t, resp)
}

func TestHandleAttach(t *testing.T) {
	setISCSIConfig(t, t.TempDir())
	fake := newFakeCLI(t, "iscsiadm")

	resp, err := handleAttach(context.Background(), resourceRequest(`{"volume_id":"vol1"}`))
	if err != nil {
		t.Fatalf("handleAttach: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["target_iqn"] != "iqn.2026-01.io.orion:vol1" || result["portal"] != "0.0.0.0:3260" || result["status"] != "attached" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "iscsiadm -m node -T iqn.2026-01.io.orion:vol1 -p 0.0.0.0:3260 --login")

	fake = newFakeCLI(t, "iscsiadm")
	resp, err = handleAttach(context.Background(), resourceRequest(`{"target_iqn":"iqn.external:vol","portal":"10.0.0.5:3260"}`))
	if err != nil {
		t.Fatalf("handleAttach: %v", err)
	}
	result = requireResourceSuccess(t, resp)
	if result["target_iqn"] != "iqn.external:vol" || result["portal"] != "10.0.0.5:3260" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "iscsiadm -m node -T iqn.external:vol -p 10.0.0.5:3260 --login")
}

func TestHandleAttachErrors(t *testing.T) {
	setISCSIConfig(t, t.TempDir())
	newFakeCLI(t, "iscsiadm")

	for _, payload := range []string{`{`, `{"volume_id":"bad id"}`} {
		resp, err := handleAttach(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleAttach: %v", err)
		}
		requireResourceError(t, resp, "INVALID_INPUT")
	}

	newFakeCLI(t, "iscsiadm").option("EXIT", "1")
	resp, err := handleAttach(context.Background(), resourceRequest(`{"volume_id":"vol1"}`))
	if err != nil {
		t.Fatalf("handleAttach: %v", err)
	}
	requireResourceError(t, resp, "ISCSI_LOGIN_FAILED")
}

func TestHandleAttachConfigError(t *testing.T) {
	newFakeCLI(t, "iscsiadm")
	t.Setenv("ORION_ISCSI_PORTAL", "")
	t.Setenv("ORION_ISCSI_BACKING_ROOT", "relative")
	resp, err := handleAttach(context.Background(), resourceRequest(`{"volume_id":"vol1"}`))
	if err != nil {
		t.Fatalf("handleAttach: %v", err)
	}
	requireResourceError(t, resp, "ISCSI_CONFIG_ERROR")
}

func TestHandleDetach(t *testing.T) {
	fake := newFakeCLI(t, "iscsiadm")
	resp, err := handleDetach(context.Background(), resourceRequest(`{"target_iqn":"iqn.test:vol1","portal":"10.0.0.5:3260"}`))
	if err != nil {
		t.Fatalf("handleDetach: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["target_iqn"] != "iqn.test:vol1" || result["status"] != "detached" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "iscsiadm -m node -T iqn.test:vol1 -p 10.0.0.5:3260 --logout")

	fake = newFakeCLI(t, "iscsiadm")
	if _, err := handleDetach(context.Background(), resourceRequest(`{"target_iqn":"iqn.test:vol1"}`)); err != nil {
		t.Fatalf("handleDetach: %v", err)
	}
	fake.requireCall(t, "iscsiadm -m node -T iqn.test:vol1 --logout")
}

func TestHandleDetachErrors(t *testing.T) {
	newFakeCLI(t, "iscsiadm")
	for _, payload := range []string{`{`, `{}`} {
		resp, err := handleDetach(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleDetach: %v", err)
		}
		requireResourceError(t, resp, "INVALID_INPUT")
	}

	newFakeCLI(t, "iscsiadm").option("EXIT", "1")
	resp, err := handleDetach(context.Background(), resourceRequest(`{"target_iqn":"iqn.test:vol1"}`))
	if err != nil {
		t.Fatalf("handleDetach: %v", err)
	}
	requireResourceError(t, resp, "ISCSI_LOGOUT_FAILED")
}

func TestHandlePrepare(t *testing.T) {
	setISCSIConfig(t, t.TempDir())
	fake := newFakeCLI(t, "targetcli")

	resp, err := handlePrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: "vol1", TargetResourceID: "instance-1"})
	if err != nil {
		t.Fatalf("handlePrepare: %v", err)
	}
	result := requireRelationshipSuccess(t, resp)
	if result["protocol"] != "iscsi" || result["target_iqn"] != "iqn.2026-01.io.orion:vol1" || result["instance_id"] != "instance-1" {
		t.Fatalf("unexpected result: %#v", result)
	}
	if result["portal"] != "0.0.0.0:3260" || result["lun"].(float64) != 0 {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "targetcli /iscsi/iqn.2026-01.io.orion:vol1/tpg1 ls")
}

func TestHandlePrepareErrors(t *testing.T) {
	setISCSIConfig(t, t.TempDir())
	fake := newFakeCLI(t, "targetcli")

	resp, err := handlePrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: ""})
	if err != nil {
		t.Fatalf("handlePrepare: %v", err)
	}
	if resp.Success || resp.Error == nil || resp.Error.Code != "INVALID_INPUT" {
		t.Fatalf("expected INVALID_INPUT, got %#v", resp)
	}

	fake.option("EXIT", "1")
	resp, err = handlePrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: "vol1", TargetResourceID: "instance-1"})
	if err != nil {
		t.Fatalf("handlePrepare: %v", err)
	}
	if resp.Success || resp.Error == nil || resp.Error.Code != "ISCSI_TARGET_NOT_FOUND" {
		t.Fatalf("expected ISCSI_TARGET_NOT_FOUND, got %#v", resp)
	}
}

func TestHandlePrepareConfigError(t *testing.T) {
	newFakeCLI(t, "targetcli")
	t.Setenv("ORION_ISCSI_PORTAL", "")
	t.Setenv("ORION_ISCSI_BACKING_ROOT", "relative")
	resp, err := handlePrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: "vol1"})
	if err != nil {
		t.Fatalf("handlePrepare: %v", err)
	}
	if resp.Success || resp.Error == nil || resp.Error.Code != "ISCSI_CONFIG_ERROR" {
		t.Fatalf("expected ISCSI_CONFIG_ERROR, got %#v", resp)
	}
}

func TestHandleRelease(t *testing.T) {
	fake := newFakeCLI(t, "iscsiadm")
	resp, err := handleRelease(context.Background(), &plugin.RelationshipRequest{Payload: []byte(`{"TargetIQN":"iqn.test:vol1","Portal":"10.0.0.5:3260"}`)})
	if err != nil {
		t.Fatalf("handleRelease: %v", err)
	}
	result := requireRelationshipSuccess(t, resp)
	if result["status"] != "released" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "iscsiadm -m node -T iqn.test:vol1 -p 10.0.0.5:3260 --logout")

	fake = newFakeCLI(t, "iscsiadm")
	resp, err = handleRelease(context.Background(), &plugin.RelationshipRequest{})
	if err != nil {
		t.Fatalf("handleRelease: %v", err)
	}
	requireRelationshipSuccess(t, resp)
	if len(fake.calls()) != 0 {
		t.Fatalf("expected no logout calls, got %v", fake.calls())
	}
}

func TestHandleReleaseLogoutFailure(t *testing.T) {
	newFakeCLI(t, "iscsiadm").option("EXIT", "1")
	resp, err := handleRelease(context.Background(), &plugin.RelationshipRequest{Payload: []byte(`{"TargetIQN":"iqn.test:vol1"}`)})
	if err != nil {
		t.Fatalf("handleRelease: %v", err)
	}
	if resp.Success || resp.Error == nil || resp.Error.Code != "ISCSI_LOGOUT_FAILED" {
		t.Fatalf("expected ISCSI_LOGOUT_FAILED, got %#v", resp)
	}
}

func TestEnvOr(t *testing.T) {
	t.Setenv("ORION_TEST_ENV_OR", "value")
	if got := envOr("ORION_TEST_ENV_OR", "fallback"); got != "value" {
		t.Fatalf("envOr = %q", got)
	}
	t.Setenv("ORION_TEST_ENV_OR", "")
	if got := envOr("ORION_TEST_ENV_OR", "fallback"); got != "fallback" {
		t.Fatalf("envOr = %q", got)
	}
}
