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

func setNFSEnv(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("ORION_NFS_SERVER", "srv")
	t.Setenv("ORION_NFS_EXPORT_ROOT", root)
	t.Setenv("ORION_NFS_CLIENTS", "10.0.0.0/8")
	t.Setenv("ORION_NFS_EXPORT_OPTIONS", "")
	return root
}

func TestHandleVolumeCreate(t *testing.T) {
	installFakeCommands(t, "exportfs")
	root := setNFSEnv(t)
	ctx := context.Background()

	resp, _ := handleVolumeCreate(ctx, resourceRequest(`{"name":"vol1","size":5}`))
	requireSuccess(t, resp)
	result := decodeResult(t, resp)
	if result["id"] != "vol1" || result["export_path"] != filepath.Join(root, "vol1") || result["mount_options"] != "rw,sync,no_subtree_check" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "exportfs -i -o rw,sync,no_subtree_check 10.0.0.0/8:"+filepath.Join(root, "vol1"))
	if info, err := os.Stat(filepath.Join(root, "vol1")); err != nil || !info.IsDir() {
		t.Fatalf("export directory not created: %v", err)
	}
}

func TestHandleVolumeCreateWithExplicitPath(t *testing.T) {
	installFakeCommands(t, "exportfs")
	root := setNFSEnv(t)
	path := filepath.Join(root, "custom", "dir")

	resp, _ := handleVolumeCreate(context.Background(), resourceRequest(`{"name":"vol1","path":"`+path+`"}`))
	requireSuccess(t, resp)
	result := decodeResult(t, resp)
	if result["id"] != "dir" || result["name"] != "dir" || result["export_path"] != path {
		t.Fatalf("unexpected result: %v", result)
	}
}

func TestHandleVolumeCreateFailures(t *testing.T) {
	installFakeCommands(t, "exportfs")
	root := setNFSEnv(t)
	ctx := context.Background()

	resp, _ := handleVolumeCreate(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleVolumeCreate(ctx, resourceRequest(`{"name":"vol1","export_path":"relative"}`))
	requireFailure(t, resp, "INVALID_INPUT")
	if !strings.Contains(resp.Error.Message, "absolute") {
		t.Fatalf("unexpected message: %s", resp.Error.Message)
	}

	resp, _ = handleVolumeCreate(ctx, resourceRequest(`{"name":"vol1","export_path":"/etc/passwd"}`))
	requireFailure(t, resp, "INVALID_INPUT")
	if !strings.Contains(resp.Error.Message, "ORION_NFS_EXPORT_ROOT") {
		t.Fatalf("unexpected message: %s", resp.Error.Message)
	}

	resp, _ = handleVolumeCreate(ctx, resourceRequest(`{"name":"bad name"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_NFS_SERVER", "")
	resp, _ = handleVolumeCreate(ctx, resourceRequest(`{"name":"vol1"}`))
	requireFailure(t, resp, "NFS_CONFIG_ERROR")

	setNFSEnv(t)
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ORION_NFS_EXPORT_ROOT", file)
	resp, _ = handleVolumeCreate(ctx, resourceRequest(`{"name":"vol1"}`))
	requireFailure(t, resp, "NFS_CREATE_FAILED")

	setNFSEnv(t)
	t.Setenv("ORION_TEST_FAIL_CMDS", "exportfs")
	resp, _ = handleVolumeCreate(ctx, resourceRequest(`{"name":"vol1"}`))
	requireFailure(t, resp, "NFS_EXPORT_FAILED")

	_ = root
}

func TestHandleVolumeDelete(t *testing.T) {
	installFakeCommands(t, "exportfs")
	root := setNFSEnv(t)
	path := filepath.Join(root, "vol1")
	if err := os.MkdirAll(path, 0o750); err != nil {
		t.Fatal(err)
	}

	resp, _ := handleVolumeDelete(context.Background(), resourceRequest(`{"id":"`+path+`"}`))
	requireSuccess(t, resp)
	requireCall(t, "exportfs -u 10.0.0.0/8:"+path)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected export path removed, got %v", err)
	}
}

func TestHandleVolumeDeleteFailures(t *testing.T) {
	installFakeCommands(t, "exportfs")
	ctx := context.Background()

	resp, _ := handleVolumeDelete(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_NFS_SERVER", "")
	resp, _ = handleVolumeDelete(ctx, resourceRequest(`{"id":"/srv/orion/nfs/vol1"}`))
	requireFailure(t, resp, "NFS_CONFIG_ERROR")

	root := setNFSEnv(t)
	path := filepath.Join(root, "vol1")
	resp, _ = handleVolumeDelete(ctx, resourceRequest(`{"id":"relative"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_TEST_FAIL_CMDS", "exportfs")
	resp, _ = handleVolumeDelete(ctx, resourceRequest(`{"id":"`+path+`"}`))
	requireFailure(t, resp, "NFS_UNEXPORT_FAILED")
}

func TestHandleVolumeAttach(t *testing.T) {
	installFakeCommands(t, "mount")
	root := setNFSEnv(t)
	ctx := context.Background()
	mountPoint := filepath.Join(t.TempDir(), "mnt")
	volumePath := filepath.Join(root, "vol1")

	resp, _ := handleVolumeAttach(ctx, resourceRequest(`{"share_id":"`+volumePath+`","mount_point":"`+mountPoint+`"}`))
	requireSuccess(t, resp)
	requireCall(t, "mount -t nfs4 -o rw,sync,no_subtree_check srv:"+volumePath+" "+mountPoint)

	resetCalls(t)
	resp, _ = handleVolumeAttach(ctx, resourceRequest(`{"id":"`+filepath.Join(root, "vol2")+`","mount_point":"`+mountPoint+`","mount_options":"ro"}`))
	requireSuccess(t, resp)
	requireCall(t, "mount -t nfs4 -o ro srv:"+filepath.Join(root, "vol2")+" "+mountPoint)
}

func TestHandleVolumeAttachFailures(t *testing.T) {
	installFakeCommands(t, "mount")
	root := setNFSEnv(t)
	ctx := context.Background()

	resp, _ := handleVolumeAttach(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_NFS_SERVER", "")
	resp, _ = handleVolumeAttach(ctx, resourceRequest(`{"share_id":"/srv/orion/nfs/vol1","mount_point":"/mnt"}`))
	requireFailure(t, resp, "NFS_CONFIG_ERROR")

	root = setNFSEnv(t)
	resp, _ = handleVolumeAttach(ctx, resourceRequest(`{"share_id":"relative","mount_point":"/mnt"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleVolumeAttach(ctx, resourceRequest(`{"share_id":"`+filepath.Join(root, "vol1")+`"}`))
	requireFailure(t, resp, "INVALID_INPUT")
	if !strings.Contains(resp.Error.Message, "mount_point is required") {
		t.Fatalf("unexpected message: %s", resp.Error.Message)
	}

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	resp, _ = handleVolumeAttach(ctx, resourceRequest(`{"share_id":"`+filepath.Join(root, "vol1")+`","mount_point":"`+file+`"}`))
	requireFailure(t, resp, "NFS_MOUNT_FAILED")

	t.Setenv("ORION_TEST_FAIL_CMDS", "mount")
	resp, _ = handleVolumeAttach(ctx, resourceRequest(`{"share_id":"`+filepath.Join(root, "vol1")+`","mount_point":"`+filepath.Join(t.TempDir(), "m")+`"}`))
	requireFailure(t, resp, "NFS_MOUNT_FAILED")
}

func TestHandleVolumeDetach(t *testing.T) {
	installFakeCommands(t, "umount")
	ctx := context.Background()

	resp, _ := handleVolumeDetach(ctx, resourceRequest(`{"mount_point":"/mnt/x"}`))
	requireSuccess(t, resp)
	requireCall(t, "umount /mnt/x")

	resp, _ = handleVolumeDetach(ctx, resourceRequest(`{"mount_point":""}`))
	requireFailure(t, resp, "INVALID_INPUT")
	if !strings.Contains(resp.Error.Message, "mount_point is required") {
		t.Fatalf("unexpected message: %s", resp.Error.Message)
	}

	resp, _ = handleVolumeDetach(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_TEST_FAIL_CMDS", "umount")
	resp, _ = handleVolumeDetach(ctx, resourceRequest(`{"mount_point":"/mnt/x"}`))
	requireFailure(t, resp, "NFS_UNMOUNT_FAILED")
}

func TestHandleAttachmentPrepare(t *testing.T) {
	installFakeCommands(t, "exportfs")
	root := setNFSEnv(t)
	path := filepath.Join(root, "vol1")
	if err := os.MkdirAll(path, 0o750); err != nil {
		t.Fatal(err)
	}

	resp, _ := handleAttachmentPrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: path, TargetResourceID: "inst-1"})
	if !resp.Success {
		t.Fatalf("expected success, got %+v", resp.Error)
	}
	var result map[string]string
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if result["protocol"] != "nfs4" || result["server"] != "srv" || result["export_path"] != path || result["instance_id"] != "inst-1" {
		t.Fatalf("unexpected result: %v", result)
	}
}

func TestHandleAttachmentPrepareFailures(t *testing.T) {
	setNFSEnv(t)

	t.Setenv("ORION_NFS_SERVER", "")
	resp, _ := handleAttachmentPrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: "/srv/x"})
	if resp.Success || resp.Error.Code != "NFS_CONFIG_ERROR" {
		t.Fatalf("expected NFS_CONFIG_ERROR, got %+v", resp)
	}

	setNFSEnv(t)
	resp, _ = handleAttachmentPrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: "relative"})
	if resp.Success || resp.Error.Code != "INVALID_INPUT" {
		t.Fatalf("expected INVALID_INPUT, got %+v", resp)
	}

	cfg, err := loadNFSConfig()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	resp, _ = handleAttachmentPrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: filepath.Join(cfg.root, "missing")})
	if resp.Success || resp.Error.Code != "NFS_NOT_FOUND" {
		t.Fatalf("expected NFS_NOT_FOUND, got %+v", resp)
	}
}

func TestHandleAttachmentRelease(t *testing.T) {
	installFakeCommands(t, "umount")
	ctx := context.Background()

	resp, _ := handleAttachmentRelease(ctx, &plugin.RelationshipRequest{})
	if !resp.Success {
		t.Fatalf("expected success, got %+v", resp.Error)
	}
	if calls := readCalls(t); len(calls) != 0 {
		t.Fatalf("expected no commands, got %v", calls)
	}

	resp, _ = handleAttachmentRelease(ctx, &plugin.RelationshipRequest{Payload: []byte(`{"mount_point":"/mnt/x"}`)})
	if !resp.Success {
		t.Fatalf("expected success, got %+v", resp.Error)
	}
	requireCall(t, "umount /mnt/x")

	t.Setenv("ORION_TEST_FAIL_CMDS", "umount")
	resp, _ = handleAttachmentRelease(ctx, &plugin.RelationshipRequest{Payload: []byte(`{"mount_point":"/mnt/x"}`)})
	if resp.Success || resp.Error.Code != "NFS_UNMOUNT_FAILED" {
		t.Fatalf("expected NFS_UNMOUNT_FAILED, got %+v", resp)
	}
}

func TestLoadNFSConfig(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ORION_NFS_SERVER", "srv")
	t.Setenv("ORION_NFS_EXPORT_ROOT", root+"/")
	t.Setenv("ORION_NFS_CLIENTS", "")
	t.Setenv("ORION_NFS_EXPORT_OPTIONS", "")

	cfg, err := loadNFSConfig()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.server != "srv" || cfg.root != filepath.Clean(root) || cfg.clients != "*" || cfg.options != "rw,sync,no_subtree_check" {
		t.Fatalf("unexpected config: %+v", cfg)
	}

	t.Setenv("ORION_NFS_SERVER", "")
	if _, err := loadNFSConfig(); err == nil {
		t.Fatal("expected error for missing server")
	}

	t.Setenv("ORION_NFS_SERVER", "srv")
	t.Setenv("ORION_NFS_EXPORT_ROOT", "relative")
	if _, err := loadNFSConfig(); err == nil {
		t.Fatal("expected error for relative root")
	}
}

func TestVolumePath(t *testing.T) {
	root := t.TempDir()
	cfg := nfsConfig{root: root}

	path, name, err := cfg.volumePath("vol1", "")
	if err != nil || path != filepath.Join(root, "vol1") || name != "vol1" {
		t.Fatalf("unexpected: %q %q %v", path, name, err)
	}

	path, name, err = cfg.volumePath("ignored", filepath.Join(root, "a", "b"))
	if err != nil || path != filepath.Join(root, "a", "b") || name != "b" {
		t.Fatalf("unexpected: %q %q %v", path, name, err)
	}

	if _, _, err := cfg.volumePath("", root); err == nil {
		t.Fatal("expected error for root itself")
	}
	if _, _, err := cfg.volumePath("vol1", "relative"); err == nil {
		t.Fatal("expected error for relative explicit path")
	}
	if _, _, err := cfg.volumePath("vol1", filepath.Join(root, "..", "outside")); err == nil {
		t.Fatal("expected error for path outside root")
	}
	if _, _, err := cfg.volumePath("bad name", ""); err == nil {
		t.Fatal("expected error for invalid name")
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

func TestExportHelpers(t *testing.T) {
	installFakeCommands(t, "exportfs")
	cfg := nfsConfig{clients: "*", options: "rw"}

	if err := exportPath(context.Background(), cfg, "/srv/x"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	requireCall(t, "exportfs -i -o rw *:/srv/x")

	if err := unexportPath(context.Background(), cfg, "/srv/x"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	requireCall(t, "exportfs -u *:/srv/x")

	t.Setenv("ORION_TEST_FAIL_CMDS", "exportfs")
	if err := exportPath(context.Background(), cfg, "/srv/x"); err == nil {
		t.Fatal("expected export error")
	}
	if err := unexportPath(context.Background(), cfg, "/srv/x"); err == nil {
		t.Fatal("expected unexport error")
	}
}

func TestRunMount(t *testing.T) {
	installFakeCommands(t, "mount")

	if err := runMount(context.Background(), "srv:/x", "/mnt/x", ""); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	requireCall(t, "mount -t nfs4 srv:/x /mnt/x")

	if err := runMount(context.Background(), "srv:/x", "/mnt/x", "ro"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	requireCall(t, "mount -t nfs4 -o ro srv:/x /mnt/x")

	t.Setenv("ORION_TEST_FAIL_CMDS", "mount")
	if err := runMount(context.Background(), "srv:/x", "/mnt/x", ""); err == nil {
		t.Fatal("expected mount error")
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
	if err := validateName("bad/name"); err == nil {
		t.Fatal("expected error for slash")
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
