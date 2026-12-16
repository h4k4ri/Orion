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

func setCephFSEnv(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("ORION_CEPHFS_NAME", "fs1")
	t.Setenv("ORION_CEPHFS_MONITORS", "mon1")
	t.Setenv("ORION_CEPHFS_MOUNT_ROOT", root)
	t.Setenv("ORION_CEPHFS_USER", "")
	t.Setenv("ORION_CEPHFS_CONF", "")
	t.Setenv("ORION_CEPHFS_KEYRING", "")
	t.Setenv("ORION_CEPHFS_GROUP", "")
	return root
}

func TestHandleSnapshotLifecycle(t *testing.T) {
	installFakeCommands(t, "ceph")
	setCephFSEnv(t)
	ctx := context.Background()

	resp, _ := handleSnapshotCreate(ctx, resourceRequest(`{"share_id":"fs1/sub1","name":"snap1"}`))
	requireSuccess(t, resp)
	result := decodeResult(t, resp)
	if result["id"] != "fs1/sub1@snap1" || result["share_id"] != "fs1/sub1" || result["snapshot"] != "snap1" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "ceph --id admin fs subvolume snapshot create fs1 sub1 snap1")

	t.Setenv("ORION_CEPHFS_GROUP", "g1")
	resetCalls(t)
	resp, _ = handleSnapshotCreate(ctx, resourceRequest(`{"id":"fs1/sub1","snapshot":"snap2"}`))
	requireSuccess(t, resp)
	requireCall(t, "ceph --id admin fs subvolume snapshot create fs1 sub1 snap2 --group g1")
	t.Setenv("ORION_CEPHFS_GROUP", "")

	resetCalls(t)
	resp, _ = handleSnapshotDelete(ctx, resourceRequest(`{"id":"fs1/sub1","snapshot":"snap1"}`))
	requireSuccess(t, resp)
	if result := decodeResult(t, resp); result["status"] != "deleted" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "ceph --id admin fs subvolume snapshot rm fs1 sub1 snap1")

	resetCalls(t)
	resp, _ = handleSnapshotRestore(ctx, resourceRequest(`{"share_id":"fs1/sub1","name":"snap1"}`))
	requireSuccess(t, resp)
	if result := decodeResult(t, resp); result["status"] != "restored" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "ceph --id admin fs subvolume snapshot rollback fs1 sub1 snap1")
}

func TestHandleSnapshotValidation(t *testing.T) {
	installFakeCommands(t, "ceph")
	setCephFSEnv(t)
	ctx := context.Background()

	for _, handler := range []func(context.Context, *plugin.ResourceRequest) (*plugin.ResourceResponse, error){handleSnapshotCreate, handleSnapshotDelete, handleSnapshotRestore} {
		resp, _ := handler(ctx, resourceRequest(`{`))
		requireFailure(t, resp, "INVALID_INPUT")

		resp, _ = handler(ctx, resourceRequest(`{"id":"a/b/c","name":"snap"}`))
		requireFailure(t, resp, "INVALID_INPUT")

		resp, _ = handler(ctx, resourceRequest(`{"id":"fs1/sub1","name":""}`))
		requireFailure(t, resp, "INVALID_INPUT")
	}
}

func TestHandleSnapshotCommandFailures(t *testing.T) {
	installFakeCommands(t, "ceph")
	setCephFSEnv(t)
	ctx := context.Background()
	t.Setenv("ORION_TEST_FAIL_CMDS", "ceph")

	resp, _ := handleSnapshotCreate(ctx, resourceRequest(`{"id":"fs1/sub1","name":"snap"}`))
	requireFailure(t, resp, "CEPHFS_SNAPSHOT_CREATE_FAILED")

	resp, _ = handleSnapshotDelete(ctx, resourceRequest(`{"id":"fs1/sub1","name":"snap"}`))
	requireFailure(t, resp, "CEPHFS_SNAPSHOT_DELETE_FAILED")

	resp, _ = handleSnapshotRestore(ctx, resourceRequest(`{"id":"fs1/sub1","name":"snap"}`))
	requireFailure(t, resp, "CEPHFS_SNAPSHOT_RESTORE_FAILED")
}

func TestHandleCreate(t *testing.T) {
	installFakeCommands(t, "ceph")
	setCephFSEnv(t)
	ctx := context.Background()

	resp, _ := handleCreate(ctx, resourceRequest(`{"name":"sub1","sizeGb":1}`))
	requireSuccess(t, resp)
	result := decodeResult(t, resp)
	if result["id"] != "fs1/sub1" || result["filesystem"] != "fs1" || result["sizeGb"] != float64(1) {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "ceph --id admin fs subvolume create fs1 sub1 --size 1073741824")

	resetCalls(t)
	resp, _ = handleCreate(ctx, resourceRequest(`{"name":"sub2","size":2,"group":"g2"}`))
	requireSuccess(t, resp)
	if result := decodeResult(t, resp); result["group"] != "g2" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "ceph --id admin fs subvolume create fs1 sub2 --size 2147483648 --group g2")

	resetCalls(t)
	resp, _ = handleCreate(ctx, resourceRequest(`{"name":"sub3"}`))
	requireSuccess(t, resp)
	requireCall(t, "ceph --id admin fs subvolume create fs1 sub3")
}

func TestHandleCreateValidationAndFailures(t *testing.T) {
	installFakeCommands(t, "ceph")
	setCephFSEnv(t)
	ctx := context.Background()

	resp, _ := handleCreate(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleCreate(ctx, resourceRequest(`{"name":""}`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_CEPHFS_NAME", "")
	resp, _ = handleCreate(ctx, resourceRequest(`{"name":"sub1"}`))
	requireFailure(t, resp, "CEPHFS_CONFIG_ERROR")

	setCephFSEnv(t)
	t.Setenv("ORION_TEST_FAIL_CMDS", "ceph")
	resp, _ = handleCreate(ctx, resourceRequest(`{"name":"sub1"}`))
	requireFailure(t, resp, "CEPHFS_CREATE_FAILED")
}

func TestHandleDelete(t *testing.T) {
	installFakeCommands(t, "ceph")
	setCephFSEnv(t)
	ctx := context.Background()

	resp, _ := handleDelete(ctx, resourceRequest(`{"id":"cephfs/fs1/sub1"}`))
	requireSuccess(t, resp)
	requireCall(t, "ceph --id admin fs subvolume rm fs1 sub1 --force")

	resetCalls(t)
	resp, _ = handleDelete(ctx, resourceRequest(`{"id":"fs1/sub1"}`))
	requireSuccess(t, resp)
	requireCall(t, "ceph --id admin fs subvolume rm fs1 sub1 --force")

	resp, _ = handleDelete(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleDelete(ctx, resourceRequest(`{"id":"a/b/c"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_TEST_FAIL_CMDS", "ceph")
	resp, _ = handleDelete(ctx, resourceRequest(`{"id":"fs1/sub1"}`))
	requireFailure(t, resp, "CEPHFS_DELETE_FAILED")
}

func TestHandleDeleteWithGroup(t *testing.T) {
	installFakeCommands(t, "ceph")
	setCephFSEnv(t)
	t.Setenv("ORION_CEPHFS_GROUP", "grp")

	resp, _ := handleDelete(context.Background(), resourceRequest(`{"id":"fs1/sub1"}`))
	requireSuccess(t, resp)
	requireCall(t, "ceph --id admin fs subvolume rm fs1 sub1 --group grp --force")
}

func TestHandleResize(t *testing.T) {
	installFakeCommands(t, "ceph")
	setCephFSEnv(t)
	ctx := context.Background()

	resp, _ := handleResize(ctx, resourceRequest(`{"id":"fs1/sub1","sizeGb":2}`))
	requireSuccess(t, resp)
	if result := decodeResult(t, resp); result["sizeGb"] != float64(2) {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "ceph --id admin fs subvolume resize fs1 sub1 2147483648")

	t.Setenv("ORION_CEPHFS_GROUP", "g")
	resetCalls(t)
	resp, _ = handleResize(ctx, resourceRequest(`{"id":"fs1/sub1","size":3}`))
	requireSuccess(t, resp)
	requireCall(t, "ceph --id admin fs subvolume resize fs1 sub1 3221225472 --group g")
	t.Setenv("ORION_CEPHFS_GROUP", "")

	resp, _ = handleResize(ctx, resourceRequest(`{"id":"fs1/sub1"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleResize(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleResize(ctx, resourceRequest(`{"id":"a/b/c","sizeGb":1}`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_TEST_FAIL_CMDS", "ceph")
	resp, _ = handleResize(ctx, resourceRequest(`{"id":"fs1/sub1","sizeGb":1}`))
	requireFailure(t, resp, "CEPHFS_RESIZE_FAILED")
}

func TestHandleMount(t *testing.T) {
	installFakeCommands(t, "ceph", "mount")
	setCephFSEnv(t)
	t.Setenv("ORION_TEST_STDOUT", "/volumes/_nogroup/sub1/abc")
	ctx := context.Background()
	mountPoint := filepath.Join(t.TempDir(), "mnt")

	resp, _ := handleMount(ctx, resourceRequest(`{"share_id":"fs1/sub1","mount_point":"`+mountPoint+`"}`))
	requireSuccess(t, resp)
	result := decodeResult(t, resp)
	if result["path"] != "/volumes/_nogroup/sub1/abc" || result["status"] != "mounted" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "ceph --id admin fs subvolume getpath fs1 sub1")
	requireCall(t, "mount -t ceph -o name=admin mon1:/volumes/_nogroup/sub1/abc "+mountPoint)
}

func TestHandleMountWithExplicitOptionsAndConfig(t *testing.T) {
	installFakeCommands(t, "ceph", "mount")
	setCephFSEnv(t)
	t.Setenv("ORION_TEST_STDOUT", "/vol")
	t.Setenv("ORION_CEPHFS_CONF", "/etc/ceph/ceph.conf")
	t.Setenv("ORION_CEPHFS_KEYRING", "/etc/ceph/keyring")
	t.Setenv("ORION_CEPHFS_MOUNT_ROOT", "/srv/x")
	mountPoint := filepath.Join(t.TempDir(), "mnt")

	resp, _ := handleMount(context.Background(), resourceRequest(`{"filesystem_id":"fs1/sub1","mount_point":"`+mountPoint+`","mount_options":"rw"}`))
	requireSuccess(t, resp)
	requireCall(t, "ceph --conf /etc/ceph/ceph.conf --id admin --keyring /etc/ceph/keyring fs subvolume getpath fs1 sub1")
	requireCall(t, "mount -t ceph -o rw mon1:/vol "+mountPoint)

	resetCalls(t)
	resp, _ = handleMount(context.Background(), resourceRequest(`{"volume_id":"fs1/sub1","mount_point":"`+mountPoint+`"}`))
	requireSuccess(t, resp)
	requireCall(t, "mount -t ceph -o name=admin,conf=/etc/ceph/ceph.conf,secretfile=/etc/ceph/keyring mon1:/vol "+mountPoint)
}

func TestHandleMountFailures(t *testing.T) {
	installFakeCommands(t, "ceph", "mount")
	setCephFSEnv(t)
	ctx := context.Background()

	resp, _ := handleMount(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleMount(ctx, resourceRequest(`{"id":"a/b/c","mount_point":"/mnt"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleMount(ctx, resourceRequest(`{"id":"fs1/sub1"}`))
	requireFailure(t, resp, "INVALID_INPUT")
	if !strings.Contains(resp.Error.Message, "mount_point is required") {
		t.Fatalf("unexpected message: %s", resp.Error.Message)
	}

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	resp, _ = handleMount(ctx, resourceRequest(`{"id":"fs1/sub1","mount_point":"`+file+`"}`))
	requireFailure(t, resp, "CEPHFS_MOUNT_FAILED")

	t.Setenv("ORION_TEST_FAIL_CMDS", "ceph")
	resp, _ = handleMount(ctx, resourceRequest(`{"id":"fs1/sub1","mount_point":"`+filepath.Join(t.TempDir(), "m")+`"}`))
	requireFailure(t, resp, "CEPHFS_PATH_FAILED")

	t.Setenv("ORION_TEST_FAIL_CMDS", "mount")
	resp, _ = handleMount(ctx, resourceRequest(`{"id":"fs1/sub1","mount_point":"`+filepath.Join(t.TempDir(), "m")+`"}`))
	requireFailure(t, resp, "CEPHFS_MOUNT_FAILED")
}

func TestHandleUnmount(t *testing.T) {
	installFakeCommands(t, "umount")
	ctx := context.Background()

	resp, _ := handleUnmount(ctx, resourceRequest(`{"mount_point":"/mnt/x"}`))
	requireSuccess(t, resp)
	requireCall(t, "umount /mnt/x")

	resp, _ = handleUnmount(ctx, resourceRequest(`{"mount_point":""}`))
	requireFailure(t, resp, "INVALID_INPUT")
	if !strings.Contains(resp.Error.Message, "mount_point is required") {
		t.Fatalf("unexpected message: %s", resp.Error.Message)
	}

	resp, _ = handleUnmount(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_TEST_FAIL_CMDS", "umount")
	resp, _ = handleUnmount(ctx, resourceRequest(`{"mount_point":"/mnt/x"}`))
	requireFailure(t, resp, "CEPHFS_UNMOUNT_FAILED")
}

func TestHandlePrepare(t *testing.T) {
	installFakeCommands(t, "ceph")
	setCephFSEnv(t)
	t.Setenv("ORION_TEST_STDOUT", "/vol/sub1")

	resp, err := handlePrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: "fs1/sub1", TargetResourceID: "inst-1"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !resp.Success {
		t.Fatalf("expected success, got %+v", resp.Error)
	}
	var result map[string]string
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if result["protocol"] != "cephfs" || result["filesystem"] != "fs1" || result["monitors"] != "mon1" || result["path"] != "/vol/sub1" || result["instance_id"] != "inst-1" {
		t.Fatalf("unexpected result: %v", result)
	}

	resp, _ = handlePrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: "a/b/c"})
	if resp.Success || resp.Error.Code != "INVALID_INPUT" {
		t.Fatalf("expected INVALID_INPUT, got %+v", resp)
	}

	t.Setenv("ORION_TEST_FAIL_CMDS", "ceph")
	resp, _ = handlePrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: "fs1/sub1"})
	if resp.Success || resp.Error.Code != "CEPHFS_PATH_FAILED" {
		t.Fatalf("expected CEPHFS_PATH_FAILED, got %+v", resp)
	}
}

func TestHandleRelease(t *testing.T) {
	installFakeCommands(t, "umount")
	ctx := context.Background()

	resp, _ := handleRelease(ctx, &plugin.RelationshipRequest{})
	if !resp.Success {
		t.Fatalf("expected success, got %+v", resp.Error)
	}

	resp, _ = handleRelease(ctx, &plugin.RelationshipRequest{Payload: []byte(`{"mount_point":"/mnt/x"}`)})
	if !resp.Success {
		t.Fatalf("expected success, got %+v", resp.Error)
	}
	requireCall(t, "umount /mnt/x")

	t.Setenv("ORION_TEST_FAIL_CMDS", "umount")
	resp, _ = handleRelease(ctx, &plugin.RelationshipRequest{Payload: []byte(`{"mount_point":"/mnt/x"}`)})
	if resp.Success || resp.Error.Code != "CEPHFS_UNMOUNT_FAILED" {
		t.Fatalf("expected CEPHFS_UNMOUNT_FAILED, got %+v", resp)
	}
}

func TestLoadConfig(t *testing.T) {
	root := setCephFSEnv(t)

	cfg, err := loadConfig("grp")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.name != "fs1" || cfg.monitors != "mon1" || cfg.user != "admin" || cfg.group != "grp" || cfg.mountRoot != filepath.Clean(root) {
		t.Fatalf("unexpected config: %+v", cfg)
	}

	t.Setenv("ORION_CEPHFS_NAME", "")
	if _, err := loadConfig(""); err == nil {
		t.Fatal("expected error for missing name")
	}

	t.Setenv("ORION_CEPHFS_NAME", "fs1")
	t.Setenv("ORION_CEPHFS_MOUNT_ROOT", "relative/path")
	if _, err := loadConfig(""); err == nil {
		t.Fatal("expected error for relative mount root")
	}
}

func TestParseID(t *testing.T) {
	setCephFSEnv(t)

	cfg, name, err := parseID("sub1")
	if err != nil || cfg.name != "fs1" || name != "sub1" {
		t.Fatalf("unexpected: cfg=%+v name=%q err=%v", cfg, name, err)
	}

	cfg, name, err = parseID("cephfs/fs1/sub1")
	if err != nil || cfg.name != "fs1" || name != "sub1" {
		t.Fatalf("unexpected: cfg=%+v name=%q err=%v", cfg, name, err)
	}

	if _, _, err := parseID("a/b/c"); err == nil {
		t.Fatal("expected error for extra segments")
	}
	if _, _, err := parseID("other/sub1"); err == nil {
		t.Fatal("expected error for mismatched filesystem")
	}
	if _, _, err := parseID("fs1/bad name"); err == nil {
		t.Fatal("expected error for invalid subvolume")
	}
	if _, _, err := parseID("bad name/fs1"); err == nil {
		t.Fatal("expected error for invalid filesystem")
	}
	if _, _, err := parseID("bad name"); err == nil {
		t.Fatal("expected error for invalid single segment")
	}
	t.Setenv("ORION_CEPHFS_NAME", "")
	if _, _, err := parseID("sub1"); err == nil {
		t.Fatal("expected config error")
	}
}

func TestMountCephFSWithoutOptions(t *testing.T) {
	installFakeCommands(t, "mount")
	mountPoint := filepath.Join(t.TempDir(), "mnt")
	cfg := cephFSConfig{monitors: "mon1"}

	if err := mountCephFS(context.Background(), cfg, "/vol", mountPoint, ""); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	requireCall(t, "mount -t ceph mon1:/vol "+mountPoint)

	t.Setenv("ORION_TEST_FAIL_CMDS", "mount")
	if err := mountCephFS(context.Background(), cfg, "/vol", mountPoint, "rw"); err == nil {
		t.Fatal("expected mount failure")
	}
}

func TestSubvolumePath(t *testing.T) {
	installFakeCommands(t, "ceph")
	t.Setenv("ORION_TEST_STDOUT", "  /path  ")
	cfg := cephFSConfig{name: "fs1", group: "g1"}

	path, err := subvolumePath(context.Background(), cfg, "sub1")
	if err != nil || path != "/path" {
		t.Fatalf("unexpected: path=%q err=%v", path, err)
	}
	requireCall(t, "ceph fs subvolume getpath fs1 sub1 --group g1")
}

func TestValidateName(t *testing.T) {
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
	if err := validateName("ação"); err != nil {
		t.Fatalf("unexpected error for unicode letters: %v", err)
	}
}

func TestFirstNonEmptyAndHelpers(t *testing.T) {
	if got := firstNonEmpty("", "", "value"); got != "value" {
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
	if rel.Success || rel.Error.Code != "REL" || rel.Error.Message != "boom" {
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
