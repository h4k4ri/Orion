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
    echo "fake failure for $name" >&2
    exit 1
  fi
done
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
	for _, call := range readCalls(t) {
		if call == want {
			return
		}
	}
	t.Fatalf("missing command %q in %v", want, readCalls(t))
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

func TestHandleVolumeCreate(t *testing.T) {
	installFakeCommands(t, "rbd")

	resp, err := handleVolumeCreate(context.Background(), resourceRequest(`{"name":"img1","size":1.5,"pool":"ssd"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	requireSuccess(t, resp)
	result := decodeResult(t, resp)
	if result["id"] != "ssd/img1" || result["pool"] != "ssd" || result["name"] != "img1" || result["status"] != "available" {
		t.Fatalf("unexpected result: %v", result)
	}
	if result["size"] != 1.5 {
		t.Fatalf("expected size 1.5, got %v", result["size"])
	}
	requireCall(t, "rbd --pool ssd create --image-feature layering --image-format 2 --size 1536 img1")
}

func TestHandleVolumeCreateDefaultsPoolFromEnv(t *testing.T) {
	installFakeCommands(t, "rbd")
	t.Setenv("ORION_CEPH_POOL", "backup")

	resp, _ := handleVolumeCreate(context.Background(), resourceRequest(`{"name":"img2","size":2}`))
	requireSuccess(t, resp)
	result := decodeResult(t, resp)
	if result["id"] != "backup/img2" {
		t.Fatalf("expected env pool, got %v", result["id"])
	}
	requireCall(t, "rbd --pool backup create --image-feature layering --image-format 2 --size 2048 img2")
}

func TestHandleVolumeCreatePassesGlobalOptions(t *testing.T) {
	installFakeCommands(t, "rbd")
	t.Setenv("ORION_CEPH_CONF", "/etc/ceph/ceph.conf")
	t.Setenv("ORION_CEPH_USER", "orion")
	t.Setenv("ORION_CEPH_KEYRING", "/etc/ceph/orion.keyring")
	t.Setenv("ORION_CEPH_NAMESPACE", "ns1")

	resp, _ := handleVolumeCreate(context.Background(), resourceRequest(`{"name":"img3","size":1}`))
	requireSuccess(t, resp)
	requireCall(t, "rbd --conf /etc/ceph/ceph.conf --id orion --keyring /etc/ceph/orion.keyring --pool rbd --namespace ns1 create --image-feature layering --image-format 2 --size 1024 img3")
}

func TestHandleVolumeCreateValidation(t *testing.T) {
	installFakeCommands(t, "rbd")

	resp, _ := handleVolumeCreate(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleVolumeCreate(context.Background(), resourceRequest(`{"name":"","size":1}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleVolumeCreate(context.Background(), resourceRequest(`{"name":"bad name","size":1}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleVolumeCreate(context.Background(), resourceRequest(`{"name":"img","size":0}`))
	requireFailure(t, resp, "INVALID_INPUT")
	if !strings.Contains(resp.Error.Message, "size must be positive") {
		t.Fatalf("unexpected message: %s", resp.Error.Message)
	}
	if calls := readCalls(t); len(calls) != 0 {
		t.Fatalf("expected no commands, got %v", calls)
	}
}

func TestHandleVolumeCreateCommandFailure(t *testing.T) {
	installFakeCommands(t, "rbd")
	t.Setenv("ORION_TEST_FAIL_CMDS", "rbd")

	resp, _ := handleVolumeCreate(context.Background(), resourceRequest(`{"name":"img","size":1}`))
	requireFailure(t, resp, "CEPH_CREATE_FAILED")
}

func TestHandleVolumeDelete(t *testing.T) {
	installFakeCommands(t, "rbd")

	resp, _ := handleVolumeDelete(context.Background(), resourceRequest(`{"id":"ssd/img1"}`))
	requireSuccess(t, resp)
	if result := decodeResult(t, resp); result["id"] != "ssd/img1" || result["status"] != "deleted" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "rbd --pool ssd rm img1")

	resp, _ = handleVolumeDelete(context.Background(), resourceRequest(`{"id":"a/b/c"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleVolumeDelete(context.Background(), resourceRequest(`not-json`))
	requireFailure(t, resp, "INVALID_INPUT")
}

func TestHandleVolumeDeleteCommandFailure(t *testing.T) {
	installFakeCommands(t, "rbd")
	t.Setenv("ORION_TEST_FAIL_CMDS", "rbd")

	resp, _ := handleVolumeDelete(context.Background(), resourceRequest(`{"id":"pool/img"}`))
	requireFailure(t, resp, "CEPH_DELETE_FAILED")
}

func TestHandleVolumeAttach(t *testing.T) {
	installFakeCommands(t, "rbd", "mount")
	t.Setenv("ORION_TEST_STDOUT", "  /dev/rbd0  ")
	mountPoint := filepath.Join(t.TempDir(), "mnt")

	resp, _ := handleVolumeAttach(context.Background(), resourceRequest(`{"volume_id":"pool/img","mount_point":"`+mountPoint+`"}`))
	requireSuccess(t, resp)
	result := decodeResult(t, resp)
	if result["device"] != "/dev/rbd0" || result["mount_point"] != mountPoint || result["status"] != "attached" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "rbd --pool pool map img")
	requireCall(t, "mount /dev/rbd0 "+mountPoint)
	if info, err := os.Stat(mountPoint); err != nil || !info.IsDir() {
		t.Fatalf("mount point not created: %v", err)
	}
}

func TestHandleVolumeAttachWithoutMountPoint(t *testing.T) {
	installFakeCommands(t, "rbd")

	resp, _ := handleVolumeAttach(context.Background(), resourceRequest(`{"volume_id":"img"}`))
	requireSuccess(t, resp)
	result := decodeResult(t, resp)
	if _, ok := result["mount_point"]; ok {
		t.Fatalf("unexpected mount_point in %v", result)
	}
	requireCall(t, "rbd --pool rbd map img")
}

func TestHandleVolumeAttachFailures(t *testing.T) {
	installFakeCommands(t, "rbd", "mount")

	resp, _ := handleVolumeAttach(context.Background(), resourceRequest(`{"volume_id":"pool/img","mount_point":""}`))
	requireSuccess(t, resp)

	resp, _ = handleVolumeAttach(context.Background(), resourceRequest(`{"volume_id":"a/b/c"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleVolumeAttach(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_TEST_FAIL_CMDS", "rbd")
	resp, _ = handleVolumeAttach(context.Background(), resourceRequest(`{"volume_id":"pool/img"}`))
	requireFailure(t, resp, "CEPH_MAP_FAILED")

	t.Setenv("ORION_TEST_FAIL_CMDS", "mount")
	resp, _ = handleVolumeAttach(context.Background(), resourceRequest(`{"volume_id":"pool/img","mount_point":"`+filepath.Join(t.TempDir(), "m")+`"}`))
	requireFailure(t, resp, "CEPH_MOUNT_FAILED")
}

func TestHandleVolumeDetach(t *testing.T) {
	installFakeCommands(t, "rbd", "umount")

	resp, _ := handleVolumeDetach(context.Background(), resourceRequest(`{"mount_point":"/mnt/x","volume_id":"pool/img","device":"/dev/rbd3"}`))
	requireSuccess(t, resp)
	requireCall(t, "umount /mnt/x")
	requireCall(t, "rbd --pool pool unmap /dev/rbd3")

	resetCalls(t)
	resp, _ = handleVolumeDetach(context.Background(), resourceRequest(`{"volume_id":"pool/img"}`))
	requireSuccess(t, resp)
	requireCall(t, "rbd --pool pool unmap img")
}

func TestHandleVolumeDetachFailures(t *testing.T) {
	installFakeCommands(t, "rbd", "umount")

	t.Setenv("ORION_TEST_FAIL_CMDS", "umount")
	resp, _ := handleVolumeDetach(context.Background(), resourceRequest(`{"mount_point":"/mnt/x","volume_id":"pool/img"}`))
	requireFailure(t, resp, "CEPH_UNMOUNT_FAILED")

	t.Setenv("ORION_TEST_FAIL_CMDS", "")
	resp, _ = handleVolumeDetach(context.Background(), resourceRequest(`{"volume_id":"a/b/c"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleVolumeDetach(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_TEST_FAIL_CMDS", "rbd")
	resp, _ = handleVolumeDetach(context.Background(), resourceRequest(`{"volume_id":"pool/img"}`))
	requireFailure(t, resp, "CEPH_UNMAP_FAILED")
}

func TestHandleVolumeResize(t *testing.T) {
	installFakeCommands(t, "rbd")

	resp, _ := handleVolumeResize(context.Background(), resourceRequest(`{"id":"pool/img","size":2}`))
	requireSuccess(t, resp)
	if result := decodeResult(t, resp); result["size"] != float64(2) || result["id"] != "pool/img" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "rbd --pool pool resize --size 2048 img")

	resp, _ = handleVolumeResize(context.Background(), resourceRequest(`{"id":"pool/img","size":0}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleVolumeResize(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleVolumeResize(context.Background(), resourceRequest(`{"id":"bad/x/y","size":1}`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_TEST_FAIL_CMDS", "rbd")
	resp, _ = handleVolumeResize(context.Background(), resourceRequest(`{"id":"pool/img","size":1}`))
	requireFailure(t, resp, "CEPH_RESIZE_FAILED")
}

func TestHandleSnapshotCreate(t *testing.T) {
	installFakeCommands(t, "rbd")

	resp, _ := handleSnapshotCreate(context.Background(), resourceRequest(`{"volume_id":"pool/img","name":"snap1"}`))
	requireSuccess(t, resp)
	result := decodeResult(t, resp)
	if result["id"] != "pool/img@snap1" || result["volume_id"] != "pool/img" || result["status"] != "available" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "rbd --pool pool snap create img@snap1")

	resp, _ = handleSnapshotCreate(context.Background(), resourceRequest(`{"volume_id":"pool/img","name":""}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleSnapshotCreate(context.Background(), resourceRequest(`{"volume_id":"a/b/c","name":"snap"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleSnapshotCreate(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_TEST_FAIL_CMDS", "rbd")
	resp, _ = handleSnapshotCreate(context.Background(), resourceRequest(`{"volume_id":"pool/img","name":"snap"}`))
	requireFailure(t, resp, "CEPH_SNAPSHOT_FAILED")
}

func TestHandleSnapshotDelete(t *testing.T) {
	installFakeCommands(t, "rbd")

	resp, _ := handleSnapshotDelete(context.Background(), resourceRequest(`{"id":"pool/img"}`))
	requireSuccess(t, resp)
	if result := decodeResult(t, resp); result["status"] != "deleted" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "rbd --pool pool snap rm img")

	resp, _ = handleSnapshotDelete(context.Background(), resourceRequest(`{"id":""}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleSnapshotDelete(context.Background(), resourceRequest(`{"id":"pool/img@snap1"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleSnapshotDelete(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_TEST_FAIL_CMDS", "rbd")
	resp, _ = handleSnapshotDelete(context.Background(), resourceRequest(`{"id":"pool/img"}`))
	requireFailure(t, resp, "CEPH_SNAPSHOT_DELETE_FAILED")
}

func TestHandleSnapshotClone(t *testing.T) {
	installFakeCommands(t, "rbd")

	resp, _ := handleSnapshotClone(context.Background(), resourceRequest(`{"snapshot_id":"pool/img","clone_name":"clone1"}`))
	requireSuccess(t, resp)
	result := decodeResult(t, resp)
	if result["id"] != "pool/clone1" || result["source_snapshot"] != "pool/img" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "rbd --pool pool clone img clone1")

	resp, _ = handleSnapshotClone(context.Background(), resourceRequest(`{"snapshot_id":"pool/img","clone_name":""}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleSnapshotClone(context.Background(), resourceRequest(`{"snapshot_id":"a/b/c","clone_name":"clone"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleSnapshotClone(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_TEST_FAIL_CMDS", "rbd")
	resp, _ = handleSnapshotClone(context.Background(), resourceRequest(`{"snapshot_id":"pool/img","clone_name":"clone"}`))
	requireFailure(t, resp, "CEPH_CLONE_FAILED")
}

func TestHandleSnapshotRollback(t *testing.T) {
	installFakeCommands(t, "rbd")

	resp, _ := handleSnapshotRollback(context.Background(), resourceRequest(`{"snapshot_id":"pool/img"}`))
	requireSuccess(t, resp)
	if result := decodeResult(t, resp); result["status"] != "rolled_back" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "rbd --pool pool snap rollback img")

	resp, _ = handleSnapshotRollback(context.Background(), resourceRequest(`{"snapshot_id":"bad"}`))
	requireSuccess(t, resp)

	resp, _ = handleSnapshotRollback(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleSnapshotRollback(context.Background(), resourceRequest(`{"snapshot_id":"a/b/c"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_TEST_FAIL_CMDS", "rbd")
	resp, _ = handleSnapshotRollback(context.Background(), resourceRequest(`{"snapshot_id":"pool/img"}`))
	requireFailure(t, resp, "CEPH_ROLLBACK_FAILED")
}

func TestHandleAttachmentPrepare(t *testing.T) {
	installFakeCommands(t, "rbd")
	t.Setenv("ORION_CEPH_POOL", "pool9")

	resp, err := handleAttachmentPrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: "img", TargetResourceID: "inst-1"})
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
	if result["protocol"] != "rbd" || result["pool"] != "pool9" || result["instance_id"] != "inst-1" {
		t.Fatalf("unexpected result: %v", result)
	}

	resp, _ = handleAttachmentPrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: "a/b/c"})
	if resp.Success || resp.Error == nil || resp.Error.Code != "INVALID_INPUT" {
		t.Fatalf("expected INVALID_INPUT, got %+v", resp)
	}
}

func TestHandleAttachmentRelease(t *testing.T) {
	installFakeCommands(t, "rbd")

	resp, _ := handleAttachmentRelease(context.Background(), &plugin.RelationshipRequest{})
	if !resp.Success {
		t.Fatalf("expected success, got %+v", resp.Error)
	}
	if calls := readCalls(t); len(calls) != 0 {
		t.Fatalf("expected no commands, got %v", calls)
	}

	resp, _ = handleAttachmentRelease(context.Background(), &plugin.RelationshipRequest{Payload: []byte(`{"device":"/dev/rbd1"}`)})
	if !resp.Success {
		t.Fatalf("expected success, got %+v", resp.Error)
	}
	requireCall(t, "rbd --pool rbd unmap /dev/rbd1")

	t.Setenv("ORION_TEST_FAIL_CMDS", "rbd")
	resp, _ = handleAttachmentRelease(context.Background(), &plugin.RelationshipRequest{Payload: []byte(`{"device":"/dev/rbd1"}`)})
	if resp.Success || resp.Error == nil || resp.Error.Code != "CEPH_UNMAP_FAILED" {
		t.Fatalf("expected CEPH_UNMAP_FAILED, got %+v", resp)
	}
}

func TestParseImageID(t *testing.T) {
	t.Setenv("ORION_CEPH_POOL", "envpool")

	cfg, image, err := parseImageID("img")
	if err != nil || cfg.pool != "envpool" || image != "img" {
		t.Fatalf("unexpected: cfg=%+v image=%q err=%v", cfg, image, err)
	}

	cfg, image, err = parseImageID("pool/img")
	if err != nil || cfg.pool != "pool" || image != "img" {
		t.Fatalf("unexpected: cfg=%+v image=%q err=%v", cfg, image, err)
	}

	if _, _, err := parseImageID("a/b/c"); err == nil {
		t.Fatal("expected error for extra segments")
	}
	if _, _, err := parseImageID("/img"); err == nil {
		t.Fatal("expected error for empty pool")
	}
	if _, _, err := parseImageID("pool/bad name"); err == nil {
		t.Fatal("expected error for invalid image name")
	}
	if _, _, err := parseImageID("bad name/img"); err == nil {
		t.Fatal("expected error for invalid pool name")
	}
	if _, _, err := parseImageID(""); err == nil {
		t.Fatal("expected error for empty id")
	}
}

func TestValidateNameAndSizeMiB(t *testing.T) {
	if err := validateName("valid-name_1.2"); err != nil {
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

	if got := sizeMiB(1); got != "1024" {
		t.Fatalf("sizeMiB(1) = %s", got)
	}
	if got := sizeMiB(0.5); got != "512" {
		t.Fatalf("sizeMiB(0.5) = %s", got)
	}
	if got := sizeMiB(0.001); got != "2" {
		t.Fatalf("sizeMiB(0.001) = %s", got)
	}
}

func TestRunMountWithOptions(t *testing.T) {
	installFakeCommands(t, "mount")
	mountPoint := filepath.Join(t.TempDir(), "mnt")

	if err := runMount(context.Background(), "/dev/rbd0", mountPoint, "rw,noatime"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	requireCall(t, "mount -o rw,noatime /dev/rbd0 "+mountPoint)
}

func TestRunMountMkdirFailure(t *testing.T) {
	installFakeCommands(t, "mount")
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runMount(context.Background(), "/dev/rbd0", file, ""); err == nil {
		t.Fatal("expected mkdir error")
	}
}

func TestRunCommandFailureIncludesOutput(t *testing.T) {
	installFakeCommands(t, "broken")
	t.Setenv("ORION_TEST_FAIL_CMDS", "broken")

	_, err := runCommand(context.Background(), "broken", "arg1")
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "broken arg1") || !strings.Contains(err.Error(), "fake failure") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestEnvOr(t *testing.T) {
	t.Setenv("ORION_TEST_ENV", "value")
	if got := envOr("ORION_TEST_ENV", "fallback"); got != "value" {
		t.Fatalf("got %q", got)
	}
	if got := envOr("ORION_TEST_ENV_MISSING", "fallback"); got != "fallback" {
		t.Fatalf("got %q", got)
	}
}

func TestLoadCephConfig(t *testing.T) {
	t.Setenv("ORION_CEPH_POOL", "")
	t.Setenv("ORION_CEPH_CONF", "conf")
	t.Setenv("ORION_CEPH_USER", "user")
	t.Setenv("ORION_CEPH_KEYRING", "keyring")
	t.Setenv("ORION_CEPH_NAMESPACE", "ns")

	cfg := loadCephConfig("")
	if cfg.pool != "rbd" || cfg.namespace != "ns" || cfg.conf != "conf" || cfg.user != "user" || cfg.keyring != "keyring" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if cfg := loadCephConfig("override"); cfg.pool != "override" {
		t.Fatalf("expected override pool, got %+v", cfg)
	}
}

func TestResponseHelpers(t *testing.T) {
	resp := success(map[string]string{"k": "v"})
	requireSuccess(t, resp)
	if string(resp.Result) != `{"k":"v"}` {
		t.Fatalf("unexpected result: %s", resp.Result)
	}
	fail := errorResponse("CODE", errors.New("boom"))
	if fail.Success || fail.Error.Code != "CODE" || fail.Error.Message != "boom" {
		t.Fatalf("unexpected failure: %+v", fail)
	}
	if err := decode([]byte(`{"a":1}`), &map[string]int{}); err != nil {
		t.Fatalf("unexpected decode error: %v", err)
	}
	if err := decode([]byte(`{`), &map[string]int{}); err == nil {
		t.Fatal("expected decode error")
	}
}
