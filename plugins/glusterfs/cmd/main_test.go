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

func setGlusterEnv(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("ORION_GLUSTER_SERVER", "srv")
	t.Setenv("ORION_GLUSTER_BRICK_ROOT", root)
	t.Setenv("ORION_GLUSTER_REPLICA", "")
	t.Setenv("ORION_GLUSTER_BRICKS", "")
	t.Setenv("ORION_GLUSTER_TRANSPORT", "")
	return root
}

func TestHandleVolumeCreate(t *testing.T) {
	installFakeCommands(t, "gluster")
	root := setGlusterEnv(t)

	resp, _ := handleVolumeCreate(context.Background(), resourceRequest(`{"name":"vol1","size":10,"type":"distributed"}`))
	requireSuccess(t, resp)
	result := decodeResult(t, resp)
	if result["id"] != "orion_vol1" || result["server"] != "srv" || result["status"] != "created" {
		t.Fatalf("unexpected result: %v", result)
	}
	wantBrick := "srv:" + filepath.Join(root, "orion_vol1")
	requireCall(t, "gluster volume create orion_vol1 transport tcp "+wantBrick+" force")
	requireCall(t, "gluster volume start orion_vol1")
	if info, err := os.Stat(filepath.Join(root, "orion_vol1")); err != nil || !info.IsDir() {
		t.Fatalf("brick directory not created: %v", err)
	}
}

func TestHandleVolumeCreateReplicatedWithBricks(t *testing.T) {
	installFakeCommands(t, "gluster")
	setGlusterEnv(t)
	t.Setenv("ORION_GLUSTER_REPLICA", "2")
	t.Setenv("ORION_GLUSTER_BRICKS", "srv1:/bricks, srv2:/bricks/,")
	t.Setenv("ORION_GLUSTER_TRANSPORT", "rdma")

	resp, _ := handleVolumeCreate(context.Background(), resourceRequest(`{"name":"vol2"}`))
	requireSuccess(t, resp)
	requireCall(t, "gluster volume create orion_vol2 replica 2 transport rdma srv1:/bricks/orion_vol2 srv2:/bricks/orion_vol2 force")
}

func TestHandleVolumeCreateFailures(t *testing.T) {
	installFakeCommands(t, "gluster")
	setGlusterEnv(t)
	ctx := context.Background()

	resp, _ := handleVolumeCreate(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleVolumeCreate(ctx, resourceRequest(`{"name":""}`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_GLUSTER_SERVER", "")
	resp, _ = handleVolumeCreate(ctx, resourceRequest(`{"name":"vol"}`))
	requireFailure(t, resp, "GLUSTER_CONFIG_ERROR")

	setGlusterEnv(t)
	t.Setenv("ORION_GLUSTER_REPLICA", "2")
	resp, _ = handleVolumeCreate(ctx, resourceRequest(`{"name":"vol"}`))
	requireFailure(t, resp, "GLUSTER_CONFIG_ERROR")
	if !strings.Contains(resp.Error.Message, "ORION_GLUSTER_BRICKS") {
		t.Fatalf("unexpected message: %s", resp.Error.Message)
	}

	setGlusterEnv(t)
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ORION_GLUSTER_BRICK_ROOT", file)
	resp, _ = handleVolumeCreate(ctx, resourceRequest(`{"name":"vol"}`))
	requireFailure(t, resp, "GLUSTER_CREATE_FAILED")

	setGlusterEnv(t)
	t.Setenv("ORION_TEST_FAIL_MATCH", "volume create")
	resp, _ = handleVolumeCreate(ctx, resourceRequest(`{"name":"vol"}`))
	requireFailure(t, resp, "GLUSTER_CREATE_FAILED")

	setGlusterEnv(t)
	t.Setenv("ORION_TEST_FAIL_MATCH", "volume start")
	resp, _ = handleVolumeCreate(ctx, resourceRequest(`{"name":"vol"}`))
	requireFailure(t, resp, "GLUSTER_START_FAILED")
}

func TestHandleVolumeDelete(t *testing.T) {
	installFakeCommands(t, "gluster")
	setGlusterEnv(t)
	ctx := context.Background()

	resp, _ := handleVolumeDelete(ctx, resourceRequest(`{"id":"orion_vol1"}`))
	requireSuccess(t, resp)
	if result := decodeResult(t, resp); result["id"] != "orion_vol1" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "gluster volume stop orion_vol1 force")
	requireCall(t, "gluster volume delete orion_vol1")

	resp, _ = handleVolumeDelete(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleVolumeDelete(ctx, resourceRequest(`{"id":"bad name"}`))
	requireFailure(t, resp, "INVALID_INPUT")
}

func TestHandleVolumeDeleteIgnoresNotStarted(t *testing.T) {
	installFakeCommands(t, "gluster")
	setGlusterEnv(t)

	t.Setenv("ORION_TEST_FAIL_MATCH", "volume stop")
	t.Setenv("ORION_TEST_FAIL_OUTPUT", "volume orion_vol1 is not started")

	resp, _ := handleVolumeDelete(context.Background(), resourceRequest(`{"id":"vol1"}`))
	requireSuccess(t, resp)
	requireCall(t, "gluster volume delete orion_vol1")
}

func TestHandleVolumeDeleteFailures(t *testing.T) {
	installFakeCommands(t, "gluster")
	setGlusterEnv(t)
	ctx := context.Background()

	t.Setenv("ORION_TEST_FAIL_MATCH", "volume stop")
	resp, _ := handleVolumeDelete(ctx, resourceRequest(`{"id":"vol1"}`))
	requireFailure(t, resp, "GLUSTER_STOP_FAILED")

	t.Setenv("ORION_TEST_FAIL_MATCH", "volume delete")
	resp, _ = handleVolumeDelete(ctx, resourceRequest(`{"id":"vol1"}`))
	requireFailure(t, resp, "GLUSTER_DELETE_FAILED")
}

func TestHandleVolumeAttach(t *testing.T) {
	installFakeCommands(t, "mount")
	setGlusterEnv(t)
	ctx := context.Background()
	mountPoint := filepath.Join(t.TempDir(), "mnt")

	resp, _ := handleVolumeAttach(ctx, resourceRequest(`{"volume_id":"vol1","mount_point":"`+mountPoint+`"}`))
	requireSuccess(t, resp)
	requireCall(t, "mount -t glusterfs srv:orion_vol1 "+mountPoint)

	resetCalls(t)
	resp, _ = handleVolumeAttach(ctx, resourceRequest(`{"volume_id":"vol1","mount_point":"`+mountPoint+`","mount_options":"backup-volfile-servers=srv2"}`))
	requireSuccess(t, resp)
	requireCall(t, "mount -t glusterfs -o backup-volfile-servers=srv2 srv:orion_vol1 "+mountPoint)
}

func TestHandleVolumeAttachFailures(t *testing.T) {
	installFakeCommands(t, "mount")
	setGlusterEnv(t)
	ctx := context.Background()

	resp, _ := handleVolumeAttach(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleVolumeAttach(ctx, resourceRequest(`{"volume_id":"vol1"}`))
	requireFailure(t, resp, "INVALID_INPUT")
	if !strings.Contains(resp.Error.Message, "mount_point is required") {
		t.Fatalf("unexpected message: %s", resp.Error.Message)
	}

	t.Setenv("ORION_GLUSTER_SERVER", "")
	resp, _ = handleVolumeAttach(ctx, resourceRequest(`{"volume_id":"vol1","mount_point":"/mnt"}`))
	requireFailure(t, resp, "GLUSTER_CONFIG_ERROR")

	setGlusterEnv(t)
	resp, _ = handleVolumeAttach(ctx, resourceRequest(`{"volume_id":"bad/name","mount_point":"/mnt"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	resp, _ = handleVolumeAttach(ctx, resourceRequest(`{"volume_id":"vol1","mount_point":"`+file+`"}`))
	requireFailure(t, resp, "GLUSTER_MOUNT_FAILED")

	t.Setenv("ORION_TEST_FAIL_CMDS", "mount")
	resp, _ = handleVolumeAttach(ctx, resourceRequest(`{"volume_id":"vol1","mount_point":"`+filepath.Join(t.TempDir(), "m")+`"}`))
	requireFailure(t, resp, "GLUSTER_MOUNT_FAILED")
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
	requireFailure(t, resp, "GLUSTER_UNMOUNT_FAILED")
}

func TestHandleVolumeResize(t *testing.T) {
	installFakeCommands(t, "gluster")
	setGlusterEnv(t)
	ctx := context.Background()

	resp, _ := handleVolumeResize(ctx, resourceRequest(`{"id":"vol1","size":5}`))
	requireSuccess(t, resp)
	if result := decodeResult(t, resp); result["size"] != float64(5) {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "gluster volume quota orion_vol1 limit-usage / 5GB")

	resp, _ = handleVolumeResize(ctx, resourceRequest(`{"id":"vol1","size":0}`))
	requireFailure(t, resp, "INVALID_INPUT")
	if !strings.Contains(resp.Error.Message, "size must be positive") {
		t.Fatalf("unexpected message: %s", resp.Error.Message)
	}

	resp, _ = handleVolumeResize(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleVolumeResize(ctx, resourceRequest(`{"id":"bad name","size":1}`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_TEST_FAIL_CMDS", "gluster")
	resp, _ = handleVolumeResize(ctx, resourceRequest(`{"id":"vol1","size":1}`))
	requireFailure(t, resp, "GLUSTER_RESIZE_FAILED")
}

func TestHandleSnapshotCreate(t *testing.T) {
	installFakeCommands(t, "gluster")
	ctx := context.Background()

	resp, _ := handleSnapshotCreate(ctx, resourceRequest(`{"volume_id":"vol1","name":"snap1"}`))
	requireSuccess(t, resp)
	result := decodeResult(t, resp)
	if result["id"] != "orion_vol1-snap1" || result["volume_id"] != "orion_vol1" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "gluster snapshot create orion_vol1-snap1 orion_vol1 no-timestamp")

	resp, _ = handleSnapshotCreate(ctx, resourceRequest(`{"volume_id":"vol1","name":""}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleSnapshotCreate(ctx, resourceRequest(`{"volume_id":"bad name","name":"snap"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleSnapshotCreate(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_TEST_FAIL_CMDS", "gluster")
	resp, _ = handleSnapshotCreate(ctx, resourceRequest(`{"volume_id":"vol1","name":"snap"}`))
	requireFailure(t, resp, "GLUSTER_SNAPSHOT_FAILED")
}

func TestHandleSnapshotDeleteAndRestore(t *testing.T) {
	installFakeCommands(t, "gluster")
	ctx := context.Background()

	resp, _ := handleSnapshotDelete(ctx, resourceRequest(`{"id":"orion_vol1-snap1"}`))
	requireSuccess(t, resp)
	requireCall(t, "gluster snapshot delete orion_vol1-snap1")

	resp, _ = handleSnapshotRestore(ctx, resourceRequest(`{"snapshot_id":"orion_vol1-snap1"}`))
	requireSuccess(t, resp)
	if result := decodeResult(t, resp); result["status"] != "restored" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "gluster snapshot restore orion_vol1-snap1")

	resp, _ = handleSnapshotDelete(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleSnapshotDelete(ctx, resourceRequest(`{"id":"bad name"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleSnapshotRestore(ctx, resourceRequest(`{"snapshot_id":""}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = handleSnapshotRestore(ctx, resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	t.Setenv("ORION_TEST_FAIL_CMDS", "gluster")
	resp, _ = handleSnapshotDelete(ctx, resourceRequest(`{"id":"snap"}`))
	requireFailure(t, resp, "GLUSTER_SNAPSHOT_DELETE_FAILED")

	resp, _ = handleSnapshotRestore(ctx, resourceRequest(`{"snapshot_id":"snap"}`))
	requireFailure(t, resp, "GLUSTER_RESTORE_FAILED")
}

func TestHandleAttachmentPrepare(t *testing.T) {
	installFakeCommands(t, "gluster")
	setGlusterEnv(t)

	resp, _ := handleAttachmentPrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: "vol1", TargetResourceID: "inst-1"})
	if !resp.Success {
		t.Fatalf("expected success, got %+v", resp.Error)
	}
	var result map[string]string
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if result["protocol"] != "glusterfs" || result["server"] != "srv" || result["volume"] != "orion_vol1" || result["instance_id"] != "inst-1" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "gluster volume info orion_vol1")
}

func TestHandleAttachmentPrepareFailures(t *testing.T) {
	installFakeCommands(t, "gluster")
	setGlusterEnv(t)

	t.Setenv("ORION_GLUSTER_SERVER", "")
	resp, _ := handleAttachmentPrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: "vol1"})
	if resp.Success || resp.Error.Code != "GLUSTER_CONFIG_ERROR" {
		t.Fatalf("expected GLUSTER_CONFIG_ERROR, got %+v", resp)
	}

	setGlusterEnv(t)
	resp, _ = handleAttachmentPrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: "bad name"})
	if resp.Success || resp.Error.Code != "INVALID_INPUT" {
		t.Fatalf("expected INVALID_INPUT, got %+v", resp)
	}

	t.Setenv("ORION_TEST_FAIL_CMDS", "gluster")
	resp, _ = handleAttachmentPrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: "vol1"})
	if resp.Success || resp.Error.Code != "GLUSTER_VOLUME_NOT_FOUND" {
		t.Fatalf("expected GLUSTER_VOLUME_NOT_FOUND, got %+v", resp)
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
	if resp.Success || resp.Error.Code != "GLUSTER_UNMOUNT_FAILED" {
		t.Fatalf("expected GLUSTER_UNMOUNT_FAILED, got %+v", resp)
	}
}

func TestLoadGlusterConfig(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ORION_GLUSTER_SERVER", "srv")
	t.Setenv("ORION_GLUSTER_BRICK_ROOT", root+"/")
	t.Setenv("ORION_GLUSTER_REPLICA", "3")
	t.Setenv("ORION_GLUSTER_BRICKS", "srv1:/b1,, srv2:/b2 ,srv3:/b3")
	t.Setenv("ORION_GLUSTER_TRANSPORT", "")

	cfg, err := loadGlusterConfig()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.server != "srv" || cfg.brickRoot != filepath.Clean(root) || cfg.replica != 3 || cfg.transport != "tcp" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if len(cfg.bricks) != 3 || cfg.bricks[0] != "srv1:/b1" || cfg.bricks[2] != "srv3:/b3" {
		t.Fatalf("unexpected bricks: %v", cfg.bricks)
	}

	t.Setenv("ORION_GLUSTER_SERVER", "")
	if _, err := loadGlusterConfig(); err == nil {
		t.Fatal("expected error for missing server")
	}

	t.Setenv("ORION_GLUSTER_SERVER", "srv")
	t.Setenv("ORION_GLUSTER_BRICK_ROOT", "relative")
	if _, err := loadGlusterConfig(); err == nil {
		t.Fatal("expected error for relative brick root")
	}

	t.Setenv("ORION_GLUSTER_BRICK_ROOT", root)
	t.Setenv("ORION_GLUSTER_REPLICA", "abc")
	if _, err := loadGlusterConfig(); err == nil {
		t.Fatal("expected error for non numeric replica")
	}

	t.Setenv("ORION_GLUSTER_REPLICA", "0")
	if _, err := loadGlusterConfig(); err == nil {
		t.Fatal("expected error for zero replica")
	}
}

func TestBricksFor(t *testing.T) {
	if bricks, err := (glusterConfig{server: "srv"}).bricksFor("vol", "/brick"); err != nil || len(bricks) != 1 || bricks[0] != "srv:/brick" {
		t.Fatalf("unexpected: %v %v", bricks, err)
	}

	if _, err := (glusterConfig{server: "srv", replica: 2}).bricksFor("vol", "/brick"); err == nil {
		t.Fatal("expected error for missing bricks with replica")
	}

	if _, err := (glusterConfig{server: "srv", replica: 3, bricks: []string{"srv1:/b1"}}).bricksFor("vol", "/brick"); err == nil {
		t.Fatal("expected error for insufficient bricks")
	}

	if _, err := (glusterConfig{server: "srv", replica: 1, bricks: []string{"nopath"}}).bricksFor("vol", "/brick"); err == nil {
		t.Fatal("expected error for brick without host")
	}

	bricks, err := (glusterConfig{server: "srv", replica: 2, bricks: []string{"srv1:/b1/", "srv2:/b2"}}).bricksFor("vol", "/brick")
	if err != nil || len(bricks) != 2 || bricks[0] != "srv1:/b1/vol" || bricks[1] != "srv2:/b2/vol" {
		t.Fatalf("unexpected: %v %v", bricks, err)
	}
}

func TestVolumeNameAndParse(t *testing.T) {
	if got := volumeName("vol"); got != "orion_vol" {
		t.Fatalf("got %q", got)
	}

	if got, err := parseVolumeName("orion_vol"); err != nil || got != "orion_vol" {
		t.Fatalf("unexpected: %q %v", got, err)
	}
	if got, err := parseVolumeName("vol"); err != nil || got != "orion_vol" {
		t.Fatalf("unexpected: %q %v", got, err)
	}
	if _, err := parseVolumeName("bad name"); err == nil {
		t.Fatal("expected error for invalid name")
	}
	if _, err := parseVolumeName(""); err == nil {
		t.Fatal("expected error for empty name")
	}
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
	if err := validateName("bad/name"); err == nil {
		t.Fatal("expected error for slash")
	}
}

func TestHelpers(t *testing.T) {
	installFakeCommands(t, "broken")
	t.Setenv("ORION_TEST_FAIL_CMDS", "broken")

	_, err := runCommand(context.Background(), "broken", "arg")
	if err == nil || !strings.Contains(err.Error(), "broken arg") {
		t.Fatalf("unexpected error: %v", err)
	}

	output, err := runCommand(context.Background(), "true")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if output != "" {
		t.Fatalf("unexpected output: %q", output)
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
