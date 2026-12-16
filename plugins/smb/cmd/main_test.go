package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/horizon/orion/sdk/go/plugin"
)

const fakeScript = `#!/bin/sh
name=$(basename "$0")
{
  printf '%s' "$name"
  for arg in "$@"; do printf ' %s' "$arg"; done
  printf '\n'
} >> "$ORION_TEST_CMD_LOG"
for candidate in $ORION_TEST_FAIL_CMDS; do
  if [ "$candidate" = "$name" ]; then
    printf '%s\n' "${ORION_TEST_FAIL_OUTPUT:-fake failure for $name}" >&2
    exit 1
  fi
done
if [ -n "$ORION_TEST_FAIL_MATCH" ]; then
  case "$*" in
    *"$ORION_TEST_FAIL_MATCH"*) printf '%s\n' "${ORION_TEST_FAIL_OUTPUT:-fake failure}" >&2; exit 1;;
  esac
fi
if [ -n "$ORION_TEST_STDOUT" ]; then printf '%s\n' "$ORION_TEST_STDOUT"; fi
exit 0
`

func installFakeCommands(t *testing.T, names ...string) {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "commands.log")
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(fakeScript), 0o750); err != nil {
			t.Fatalf("write fake %s: %v", name, err)
		}
	}
	t.Setenv("ORION_TEST_CMD_LOG", logPath)
	t.Setenv("ORION_TEST_STDOUT", "")
	t.Setenv("ORION_TEST_FAIL_CMDS", "")
	t.Setenv("ORION_TEST_FAIL_MATCH", "")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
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

func resetCalls(t *testing.T) {
	t.Helper()
	if err := os.Remove(os.Getenv("ORION_TEST_CMD_LOG")); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reset command log: %v", err)
	}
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

func decodeResult(t *testing.T, resp *plugin.ResourceResponse) map[string]interface{} {
	t.Helper()
	var out map[string]interface{}
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		t.Fatalf("decode result %q: %v", string(resp.Result), err)
	}
	return out
}

func requireSuccess(t *testing.T, resp *plugin.ResourceResponse) {
	t.Helper()
	if !resp.Success {
		t.Fatalf("expected success, got error %+v", resp.Error)
	}
}

func requireFailure(t *testing.T, resp *plugin.ResourceResponse, code string) {
	t.Helper()
	if resp.Success || resp.Error == nil {
		t.Fatalf("expected failure %s, got success=%v", code, resp.Success)
	}
	if resp.Error.Code != code {
		t.Fatalf("expected code %s, got %s (%s)", code, resp.Error.Code, resp.Error.Message)
	}
}

func resourceRequest(payload string) *plugin.ResourceRequest {
	return &plugin.ResourceRequest{Payload: []byte(payload)}
}

func setSMBEnv(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("ORION_SMB_SERVER", "srv")
	t.Setenv("ORION_SMB_SHARE_ROOT", root)
	t.Setenv("ORION_SMB_CONFIG_FILE", filepath.Join(root, "etc", "smb.conf"))
	t.Setenv("ORION_SMB_VALID_USERS", "")
	t.Setenv("ORION_SMB_MOUNT_OPTIONS", "")
	return root
}

func TestHandleCreate(t *testing.T) {
	installFakeCommands(t, "testparm", "smbcontrol")
	root := setSMBEnv(t)
	t.Setenv("ORION_SMB_VALID_USERS", "alice,bob")

	resp, _ := handleCreate(context.Background(), resourceRequest(`{"name":"share1","read_only":true}`))
	requireSuccess(t, resp)
	result := decodeResult(t, resp)
	if result["id"] != "share1" || result["path"] != filepath.Join(root, "share1") || result["read_only"] != true {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "smbcontrol all reload-config")

	config, err := os.ReadFile(filepath.Join(root, "etc", "smb.conf"))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	text := string(config)
	if !strings.Contains(text, "# BEGIN ORION SHARE share1") || !strings.Contains(text, "read only = yes") || !strings.Contains(text, "valid users = alice,bob") {
		t.Fatalf("unexpected config: %s", text)
	}
	if info, err := os.Stat(filepath.Join(root, "share1")); err != nil || !info.IsDir() {
		t.Fatalf("share directory not created: %v", err)
	}
}

func TestHandleCreateWithExplicitPath(t *testing.T) {
	installFakeCommands(t, "testparm", "smbcontrol")
	root := setSMBEnv(t)
	path := filepath.Join(root, "custom")

	resp, _ := handleCreate(context.Background(), resourceRequest(`{"name":"share1","path":"`+path+`"}`))
	requireSuccess(t, resp)
	if result := decodeResult(t, resp); result["path"] != path {
		t.Fatalf("unexpected result: %v", result)
	}
}

func TestHandleCreateReplacesExistingBlock(t *testing.T) {
	installFakeCommands(t, "testparm", "smbcontrol")
	root := setSMBEnv(t)
	configFile := filepath.Join(root, "etc", "smb.conf")
	if err := os.MkdirAll(filepath.Dir(configFile), 0o750); err != nil {
		t.Fatal(err)
	}
	existing := "# global\n[global]\nworkgroup = WORKGROUP\n\n# BEGIN ORION SHARE share1\n[share1]\npath = /old\n# END ORION SHARE share1\n"
	if err := os.WriteFile(configFile, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}

	resp, _ := handleCreate(context.Background(), resourceRequest(`{"name":"share1"}`))
	requireSuccess(t, resp)

	config, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	text := string(config)
	if !strings.Contains(text, "workgroup = WORKGROUP") {
		t.Fatalf("lost unrelated config: %s", text)
	}
	if strings.Contains(text, "/old") {
		t.Fatalf("stale block kept: %s", text)
	}
	if strings.Count(text, "# BEGIN ORION SHARE share1") != 1 {
		t.Fatalf("unexpected block count: %s", text)
	}
}

func TestHandleCreateFailures(t *testing.T) {
	installFakeCommands(t, "testparm", "smbcontrol")
	root := setSMBEnv(t)
	ctx := context.Background()

	resp, _ := handleCreate(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleCreate(ctx, resourceRequest(`{"name":""}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleCreate(ctx, resourceRequest(`{"name":"share1","path":"relative"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleCreate(ctx, resourceRequest(`{"name":"share1","path":"/etc"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_SMB_SERVER", "")
	resp, _ = handleCreate(ctx, resourceRequest(`{"name":"share1"}`))
	requireFailure(t, resp, "SMB_CONFIG_ERROR")

	root = setSMBEnv(t)
	blocker := filepath.Join(root, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	resp, _ = handleCreate(ctx, resourceRequest(`{"name":"share1","path":"`+filepath.Join(blocker, "nested")+`"}`))
	requireFailure(t, resp, "SMB_CREATE_FAILED")
}

func TestHandleCreateConfigureFailures(t *testing.T) {
	installFakeCommands(t, "testparm", "smbcontrol")
	setSMBEnv(t)
	ctx := context.Background()

	t.Setenv("ORION_TEST_FAIL_CMDS", "testparm")
	resp, _ := handleCreate(ctx, resourceRequest(`{"name":"share1"}`))
	requireFailure(t, resp, "SMB_CONFIGURE_FAILED")
	if !strings.Contains(resp.Error.Message, "validate Samba configuration") {
		t.Fatalf("unexpected message: %s", resp.Error.Message)
	}

	t.Setenv("ORION_TEST_FAIL_CMDS", "smbcontrol")
	resp, _ = handleCreate(ctx, resourceRequest(`{"name":"share1"}`))
	requireFailure(t, resp, "SMB_CONFIGURE_FAILED")
}

func TestHandleCreateUnreadableConfig(t *testing.T) {
	installFakeCommands(t, "testparm", "smbcontrol")
	root := setSMBEnv(t)
	dir := filepath.Join(root, "etc", "smb.conf")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}

	resp, _ := handleCreate(context.Background(), resourceRequest(`{"name":"share1"}`))
	requireFailure(t, resp, "SMB_CONFIGURE_FAILED")
}

func TestHandleDelete(t *testing.T) {
	installFakeCommands(t, "testparm", "smbcontrol")
	root := setSMBEnv(t)
	configFile := filepath.Join(root, "etc", "smb.conf")
	if err := os.MkdirAll(filepath.Dir(configFile), 0o750); err != nil {
		t.Fatal(err)
	}
	existing := "[global]\n# BEGIN ORION SHARE share1\n[share1]\npath = /x\n# END ORION SHARE share1\n"
	if err := os.WriteFile(configFile, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	shareDir := filepath.Join(root, "share1")
	if err := os.MkdirAll(shareDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shareDir, "keep.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	resp, _ := handleDelete(context.Background(), resourceRequest(`{"id":"share1"}`))
	requireSuccess(t, resp)
	if result := decodeResult(t, resp); result["status"] != "deleted" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "smbcontrol all reload-config")

	config, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if strings.Contains(string(config), "ORION SHARE share1") {
		t.Fatalf("managed block not removed: %s", config)
	}
}

func TestHandleDeleteFailures(t *testing.T) {
	installFakeCommands(t, "testparm", "smbcontrol")
	ctx := context.Background()
	setSMBEnv(t)

	resp, _ := handleDelete(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleDelete(ctx, resourceRequest(`{"id":""}`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_SMB_SERVER", "")
	resp, _ = handleDelete(ctx, resourceRequest(`{"id":"share1"}`))
	requireFailure(t, resp, "SMB_CONFIG_ERROR")

	setSMBEnv(t)
	t.Setenv("ORION_TEST_FAIL_CMDS", "testparm")
	resp, _ = handleDelete(ctx, resourceRequest(`{"id":"share1"}`))
	requireFailure(t, resp, "SMB_DELETE_FAILED")
}

func TestHandleAttach(t *testing.T) {
	installFakeCommands(t, "mount")
	setSMBEnv(t)
	ctx := context.Background()
	mountPoint := filepath.Join(t.TempDir(), "mnt")

	resp, _ := handleAttach(ctx, resourceRequest(`{"share_id":"share1","mount_point":"`+mountPoint+`"}`))
	requireSuccess(t, resp)
	requireCall(t, "mount -t cifs //srv/share1 "+mountPoint)

	resetCalls(t)
	resp, _ = handleAttach(ctx, resourceRequest(`{"id":"share1","mount_point":"`+mountPoint+`","mount_options":"vers=3.0"}`))
	requireSuccess(t, resp)
	requireCall(t, "mount -t cifs -o vers=3.0 //srv/share1 "+mountPoint)

	resetCalls(t)
	t.Setenv("ORION_SMB_MOUNT_OPTIONS", "uid=1000")
	resp, _ = handleAttach(ctx, resourceRequest(`{"id":"share1","mount_point":"`+mountPoint+`"}`))
	requireSuccess(t, resp)
	requireCall(t, "mount -t cifs -o uid=1000 //srv/share1 "+mountPoint)
}

func TestHandleAttachFailures(t *testing.T) {
	installFakeCommands(t, "mount")
	setSMBEnv(t)
	ctx := context.Background()

	resp, _ := handleAttach(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleAttach(ctx, resourceRequest(`{"share_id":"","mount_point":"/mnt"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleAttach(ctx, resourceRequest(`{"share_id":"share1"}`))
	requireFailure(t, resp, "INVALID_INPUT")
	if !strings.Contains(resp.Error.Message, "mount_point is required") {
		t.Fatalf("unexpected message: %s", resp.Error.Message)
	}

	t.Setenv("ORION_SMB_SERVER", "")
	resp, _ = handleAttach(ctx, resourceRequest(`{"share_id":"share1","mount_point":"/mnt"}`))
	requireFailure(t, resp, "SMB_CONFIG_ERROR")

	setSMBEnv(t)
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	resp, _ = handleAttach(ctx, resourceRequest(`{"share_id":"share1","mount_point":"`+file+`"}`))
	requireFailure(t, resp, "SMB_MOUNT_FAILED")

	t.Setenv("ORION_TEST_FAIL_CMDS", "mount")
	resp, _ = handleAttach(ctx, resourceRequest(`{"share_id":"share1","mount_point":"`+filepath.Join(t.TempDir(), "m")+`"}`))
	requireFailure(t, resp, "SMB_MOUNT_FAILED")
}

func TestHandleDetach(t *testing.T) {
	installFakeCommands(t, "umount")
	ctx := context.Background()

	resp, _ := handleDetach(ctx, resourceRequest(`{"mount_point":"/mnt/x"}`))
	requireSuccess(t, resp)
	requireCall(t, "umount /mnt/x")

	resp, _ = handleDetach(ctx, resourceRequest(`{"mount_point":""}`))
	requireFailure(t, resp, "INVALID_INPUT")
	if !strings.Contains(resp.Error.Message, "mount_point is required") {
		t.Fatalf("unexpected message: %s", resp.Error.Message)
	}

	resp, _ = handleDetach(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_TEST_FAIL_CMDS", "umount")
	resp, _ = handleDetach(ctx, resourceRequest(`{"mount_point":"/mnt/x"}`))
	requireFailure(t, resp, "SMB_UNMOUNT_FAILED")
}

func TestHandlePrepare(t *testing.T) {
	setSMBEnv(t)

	resp, _ := handlePrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: "share1", TargetResourceID: "inst-1"})
	if !resp.Success {
		t.Fatalf("expected success, got %+v", resp.Error)
	}
	var result map[string]string
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if result["protocol"] != "smb3" || result["server"] != "srv" || result["share"] != "share1" || result["instance_id"] != "inst-1" {
		t.Fatalf("unexpected result: %v", result)
	}

	resp, _ = handlePrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: ""})
	if resp.Success || resp.Error.Code != "INVALID_INPUT" {
		t.Fatalf("expected INVALID_INPUT, got %+v", resp)
	}

	t.Setenv("ORION_SMB_SERVER", "")
	resp, _ = handlePrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: "share1"})
	if resp.Success || resp.Error.Code != "SMB_CONFIG_ERROR" {
		t.Fatalf("expected SMB_CONFIG_ERROR, got %+v", resp)
	}
}

func TestHandleRelease(t *testing.T) {
	installFakeCommands(t, "umount")
	ctx := context.Background()

	resp, _ := handleRelease(ctx, &plugin.RelationshipRequest{})
	if !resp.Success {
		t.Fatalf("expected success, got %+v", resp.Error)
	}
	if calls := readCalls(t); len(calls) != 0 {
		t.Fatalf("expected no commands, got %v", calls)
	}

	resp, _ = handleRelease(ctx, &plugin.RelationshipRequest{Payload: []byte(`{"mount_point":"/mnt/x"}`)})
	if !resp.Success {
		t.Fatalf("expected success, got %+v", resp.Error)
	}
	requireCall(t, "umount /mnt/x")

	t.Setenv("ORION_TEST_FAIL_CMDS", "umount")
	resp, _ = handleRelease(ctx, &plugin.RelationshipRequest{Payload: []byte(`{"mount_point":"/mnt/x"}`)})
	if resp.Success || resp.Error.Code != "SMB_UNMOUNT_FAILED" {
		t.Fatalf("expected SMB_UNMOUNT_FAILED, got %+v", resp)
	}
}

func TestLoadConfig(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ORION_SMB_SERVER", "srv")
	t.Setenv("ORION_SMB_SHARE_ROOT", root+"/")
	t.Setenv("ORION_SMB_CONFIG_FILE", "/etc/samba/smb.conf")
	t.Setenv("ORION_SMB_VALID_USERS", "alice")
	t.Setenv("ORION_SMB_MOUNT_OPTIONS", "vers=3.0")

	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.server != "srv" || cfg.shareRoot != filepath.Clean(root) || cfg.configFile != "/etc/samba/smb.conf" || cfg.validUsers != "alice" || cfg.mountOptions != "vers=3.0" {
		t.Fatalf("unexpected config: %+v", cfg)
	}

	t.Setenv("ORION_SMB_SERVER", "")
	if _, err := loadConfig(); err == nil {
		t.Fatal("expected error for missing server")
	}

	t.Setenv("ORION_SMB_SERVER", "srv")
	t.Setenv("ORION_SMB_SHARE_ROOT", "relative")
	if _, err := loadConfig(); err == nil {
		t.Fatal("expected error for relative share root")
	}

	t.Setenv("ORION_SMB_SHARE_ROOT", root)
	t.Setenv("ORION_SMB_CONFIG_FILE", "relative/smb.conf")
	if _, err := loadConfig(); err == nil {
		t.Fatal("expected error for relative config file")
	}
}

func TestSharePath(t *testing.T) {
	root := t.TempDir()
	cfg := smbConfig{shareRoot: root}

	path, err := sharePath(cfg, "share1", "")
	if err != nil || path != filepath.Join(root, "share1") {
		t.Fatalf("unexpected: %q %v", path, err)
	}

	path, err = sharePath(cfg, "share1", filepath.Join(root, "a", "b"))
	if err != nil || path != filepath.Join(root, "a", "b") {
		t.Fatalf("unexpected: %q %v", path, err)
	}

	if _, err := sharePath(cfg, "share1", "relative"); err == nil {
		t.Fatal("expected error for relative path")
	}
	if _, err := sharePath(cfg, "share1", filepath.Join(root, "..", "x")); err == nil {
		t.Fatal("expected error for path outside root")
	}
	if _, err := sharePath(cfg, "share1", root); err == nil {
		t.Fatal("expected error for root itself")
	}
}

func TestRenderShare(t *testing.T) {
	block := renderShare("share1", "/srv/share1", true, "alice")
	for _, want := range []string{"# BEGIN ORION SHARE share1", "[share1]", "path = /srv/share1", "read only = yes", "valid users = alice", "# END ORION SHARE share1"} {
		if !strings.Contains(block, want) {
			t.Fatalf("missing %q in %q", want, block)
		}
	}

	block = renderShare("share2", "/srv/share2", false, "")
	if !strings.Contains(block, "read only = no") || strings.Contains(block, "valid users") {
		t.Fatalf("unexpected block: %q", block)
	}
}

func TestRemoveManagedBlock(t *testing.T) {
	base := "[global]\n"

	withNewline := base + "# BEGIN ORION SHARE s1\n[s1]\npath = /x\n# END ORION SHARE s1\n[other]\n"
	if got := removeManagedBlock(withNewline, "s1"); strings.Contains(got, "ORION SHARE s1") || !strings.Contains(got, "[other]") {
		t.Fatalf("unexpected result: %q", got)
	}

	withoutTrailingNewline := base + "# BEGIN ORION SHARE s1\n[s1]\n# END ORION SHARE s1"
	if got := removeManagedBlock(withoutTrailingNewline, "s1"); got != base {
		t.Fatalf("unexpected result: %q", got)
	}

	missingEnd := base + "# BEGIN ORION SHARE s1\n[s1]\npath = /x\n"
	if got := removeManagedBlock(missingEnd, "s1"); got != base {
		t.Fatalf("unexpected result: %q", got)
	}

	noMarker := base + "[s1]\n"
	if got := removeManagedBlock(noMarker, "s1"); got != noMarker {
		t.Fatalf("unexpected result: %q", got)
	}

	multiple := "# BEGIN ORION SHARE s1\n[a]\n# END ORION SHARE s1\n" + "# BEGIN ORION SHARE s1\n[b]\n# END ORION SHARE s1\nkeep\n"
	if got := removeManagedBlock(multiple, "s1"); got != "keep\n" {
		t.Fatalf("unexpected result: %q", got)
	}
}

func TestApplyShareRemovesMissingConfig(t *testing.T) {
	installFakeCommands(t, "testparm", "smbcontrol")
	root := t.TempDir()
	cfg := smbConfig{configFile: filepath.Join(root, "etc", "smb.conf")}

	if err := applyShare(context.Background(), cfg, "s1", "", true); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	config, err := os.ReadFile(cfg.configFile)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if len(config) != 0 {
		t.Fatalf("expected empty config, got %q", config)
	}
	if info, err := os.Stat(cfg.configFile); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("unexpected config file mode: %v", err)
	}
}

func TestWithinRoot(t *testing.T) {
	root := t.TempDir()
	if !withinRoot(root, filepath.Join(root, "a")) {
		t.Fatal("expected path inside root")
	}
	if withinRoot(root, root) {
		t.Fatal("expected root itself to be rejected")
	}
	if withinRoot(root, filepath.Join(root, "..")) {
		t.Fatal("expected parent to be rejected")
	}
	if withinRoot(root, "/etc/passwd") {
		t.Fatal("expected unrelated path to be rejected")
	}
}

func TestValidateNameAndHelpers(t *testing.T) {
	if err := validateName("valid-name_1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := validateName(""); err == nil {
		t.Fatal("expected error for empty name")
	}
	if err := validateName(strings.Repeat("a", 129)); err == nil {
		t.Fatal("expected error for long name")
	}
	if err := validateName("bad name"); err == nil {
		t.Fatal("expected error for space")
	}

	if got := firstNonEmpty("", "b", "c"); got != "b" {
		t.Fatalf("got %q", got)
	}
	if got := firstNonEmpty("", ""); got != "" {
		t.Fatalf("got %q", got)
	}

	resp := success(map[string]string{"k": "v"})
	requireSuccess(t, resp)
	if string(resp.Result) != `{"k":"v"}` {
		t.Fatalf("unexpected result: %s", resp.Result)
	}

	fail := errorResponse("CODE", errors.New("boom"))
	if fail.Success || fail.Error.Code != "CODE" {
		t.Fatalf("unexpected failure: %+v", fail)
	}

	rel := relationshipError("REL", errors.New("boom"))
	if rel.Success || rel.Error.Code != "REL" {
		t.Fatalf("unexpected relationship failure: %+v", rel)
	}

	t.Setenv("ORION_TEST_ENV", "value")
	if got := envOr("ORION_TEST_ENV", "fallback"); got != "value" {
		t.Fatalf("got %q", got)
	}
	if got := envOr("ORION_TEST_ENV_MISSING", "fallback"); got != "fallback" {
		t.Fatalf("got %q", got)
	}

	if err := decode([]byte(`{"a":1}`), &map[string]int{}); err != nil {
		t.Fatalf("unexpected decode error: %v", err)
	}
	if err := decode([]byte(`{`), &map[string]int{}); err == nil {
		t.Fatal("expected decode error")
	}
}

func TestRunCommandFailure(t *testing.T) {
	installFakeCommands(t, "broken")
	t.Setenv("ORION_TEST_FAIL_CMDS", "broken")

	_, err := runCommand(context.Background(), "broken", "arg")
	if err == nil || !strings.Contains(err.Error(), "broken arg") {
		t.Fatalf("unexpected error: %v", err)
	}
}
