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

const fakeZFSScript = `#!/bin/sh
{
	printf '%s' "$(basename "$0")"
	for arg in "$@"; do printf ' %s' "$arg"; done
	printf '\n'
} >> "$FAKE_EXEC_LOG"
if [ -n "$FAKE_EXEC_STDERR" ]; then cat "$FAKE_EXEC_STDERR" >&2; fi
if [ -n "$FAKE_EXEC_EXIT" ]; then exit "$(cat "$FAKE_EXEC_EXIT")"; fi
exit 0
`

type fakeZFS struct {
	t       *testing.T
	logPath string
}

func newFakeZFS(t *testing.T) *fakeZFS {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o750); err != nil {
		t.Fatalf("create fake bin dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bin, "zfs"), []byte(fakeZFSScript), 0o755); err != nil {
		t.Fatalf("write fake zfs: %v", err)
	}
	logPath := filepath.Join(dir, "calls.log")
	if err := os.WriteFile(logPath, nil, 0o600); err != nil {
		t.Fatalf("create call log: %v", err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_EXEC_LOG", logPath)
	t.Setenv("FAKE_EXEC_STDERR", "")
	t.Setenv("FAKE_EXEC_EXIT", "")
	return &fakeZFS{t: t, logPath: logPath}
}

func (f *fakeZFS) fail(t *testing.T, message string) *fakeZFS {
	t.Helper()
	path := filepath.Join(filepath.Dir(f.logPath), "stderr.txt")
	if err := os.WriteFile(path, []byte(message), 0o600); err != nil {
		t.Fatalf("write stderr: %v", err)
	}
	t.Setenv("FAKE_EXEC_STDERR", path)
	exitPath := filepath.Join(filepath.Dir(f.logPath), "exit.txt")
	if err := os.WriteFile(exitPath, []byte("1"), 0o600); err != nil {
		t.Fatalf("write exit code: %v", err)
	}
	t.Setenv("FAKE_EXEC_EXIT", exitPath)
	return f
}

func (f *fakeZFS) calls() []string {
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

func (f *fakeZFS) requireCall(t *testing.T, want string) {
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

func requireResourceError(t *testing.T, resp *plugin.ResourceResponse, message string) {
	t.Helper()
	if resp == nil {
		t.Fatal("nil response")
	}
	if resp.Success || resp.Error == nil {
		t.Fatalf("expected error, got %#v", resp)
	}
	if resp.Error.Code != "EXEC_ERROR" {
		t.Fatalf("expected EXEC_ERROR, got %s", resp.Error.Code)
	}
	if message != "" && !strings.Contains(resp.Error.Message, message) {
		t.Fatalf("expected message containing %q, got %q", message, resp.Error.Message)
	}
}

func resourceRequest(payload string) *plugin.ResourceRequest {
	return &plugin.ResourceRequest{Operation: "test", Payload: []byte(payload)}
}

func TestHandleVolumeCreate(t *testing.T) {
	fake := newFakeZFS(t)
	resp, err := handleVolumeCreate(context.Background(), resourceRequest(`{"name":"vol1","size":10,"compression":"lz4"}`))
	if err != nil {
		t.Fatalf("handleVolumeCreate: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["id"] != "tank/vol1" || result["name"] != "vol1" || result["pool"] != "tank" || result["status"] != "available" {
		t.Fatalf("unexpected result: %#v", result)
	}
	if result["size"].(float64) != 10 {
		t.Fatalf("unexpected size: %#v", result)
	}
	fake.requireCall(t, "zfs create -V 10G -o compression=lz4 tank/vol1")

	fake = newFakeZFS(t)
	resp, err = handleVolumeCreate(context.Background(), resourceRequest(`{"name":"vol2","size":5,"pool":"fast"}`))
	if err != nil {
		t.Fatalf("handleVolumeCreate: %v", err)
	}
	result = requireResourceSuccess(t, resp)
	if result["id"] != "fast/vol2" || result["pool"] != "fast" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "zfs create -V 5G -o compression= fast/vol2")
}

func TestHandleVolumeCreateErrors(t *testing.T) {
	newFakeZFS(t)
	resp, err := handleVolumeCreate(context.Background(), resourceRequest(`{`))
	if err != nil {
		t.Fatalf("handleVolumeCreate: %v", err)
	}
	requireResourceError(t, resp, "")

	resp, err = handleVolumeCreate(context.Background(), resourceRequest(`{"size":10}`))
	if err != nil {
		t.Fatalf("handleVolumeCreate: %v", err)
	}
	requireResourceError(t, resp, "name is required")

	newFakeZFS(t).fail(t, "dataset already exists")
	resp, err = handleVolumeCreate(context.Background(), resourceRequest(`{"name":"vol1","size":1}`))
	if err != nil {
		t.Fatalf("handleVolumeCreate: %v", err)
	}
	requireResourceError(t, resp, "zfs create failed")
}

func TestHandleVolumeDelete(t *testing.T) {
	fake := newFakeZFS(t)
	resp, err := handleVolumeDelete(context.Background(), resourceRequest(`{"id":"tank/vol1"}`))
	if err != nil {
		t.Fatalf("handleVolumeDelete: %v", err)
	}
	if !resp.Success || resp.Error != nil {
		t.Fatalf("unexpected response: %#v", resp)
	}
	fake.requireCall(t, "zfs destroy -f tank/vol1")

	newFakeZFS(t)
	for _, payload := range []string{`{`, `{}`} {
		resp, err = handleVolumeDelete(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleVolumeDelete: %v", err)
		}
		requireResourceError(t, resp, "")
	}

	newFakeZFS(t).fail(t, "dataset busy")
	resp, err = handleVolumeDelete(context.Background(), resourceRequest(`{"id":"tank/vol1"}`))
	if err != nil {
		t.Fatalf("handleVolumeDelete: %v", err)
	}
	requireResourceError(t, resp, "zfs destroy failed")
}

func TestHandleVolumeAttach(t *testing.T) {
	newFakeZFS(t)
	resp, err := handleVolumeAttach(context.Background(), resourceRequest(`{"volume_id":"tank/vol1","instance_id":"instance-1"}`))
	if err != nil {
		t.Fatalf("handleVolumeAttach: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["volume_id"] != "tank/vol1" || result["instance_id"] != "instance-1" {
		t.Fatalf("unexpected result: %#v", result)
	}
	if result["device"] != "/dev/zvol/tank/vol1" || result["status"] != "attached" {
		t.Fatalf("unexpected result: %#v", result)
	}

	resp, err = handleVolumeAttach(context.Background(), resourceRequest(`{`))
	if err != nil {
		t.Fatalf("handleVolumeAttach: %v", err)
	}
	requireResourceError(t, resp, "")
}

func TestHandleVolumeResize(t *testing.T) {
	fake := newFakeZFS(t)
	resp, err := handleVolumeResize(context.Background(), resourceRequest(`{"id":"tank/vol1","size":20}`))
	if err != nil {
		t.Fatalf("handleVolumeResize: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["id"] != "tank/vol1" || result["size"].(float64) != 20 || result["status"] != "available" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "zfs set volsize=20G tank/vol1")

	newFakeZFS(t)
	resp, err = handleVolumeResize(context.Background(), resourceRequest(`{`))
	if err != nil {
		t.Fatalf("handleVolumeResize: %v", err)
	}
	requireResourceError(t, resp, "")

	newFakeZFS(t).fail(t, "invalid size")
	resp, err = handleVolumeResize(context.Background(), resourceRequest(`{"id":"tank/vol1","size":1}`))
	if err != nil {
		t.Fatalf("handleVolumeResize: %v", err)
	}
	requireResourceError(t, resp, "zfs resize failed")
}

func TestHandleVolumeSnapshot(t *testing.T) {
	fake := newFakeZFS(t)
	resp, err := handleVolumeSnapshot(context.Background(), resourceRequest(`{"volume_id":"tank/vol1","snapshot_name":"snap1"}`))
	if err != nil {
		t.Fatalf("handleVolumeSnapshot: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["id"] != "tank/vol1@snap1" || result["volume_id"] != "tank/vol1" || result["name"] != "snap1" || result["status"] != "available" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "zfs snapshot tank/vol1@snap1")

	newFakeZFS(t)
	resp, err = handleVolumeSnapshot(context.Background(), resourceRequest(`{`))
	if err != nil {
		t.Fatalf("handleVolumeSnapshot: %v", err)
	}
	requireResourceError(t, resp, "")

	newFakeZFS(t).fail(t, "dataset does not exist")
	resp, err = handleVolumeSnapshot(context.Background(), resourceRequest(`{"volume_id":"tank/vol1","snapshot_name":"snap1"}`))
	if err != nil {
		t.Fatalf("handleVolumeSnapshot: %v", err)
	}
	requireResourceError(t, resp, "zfs snapshot failed")
}

func TestHandleSnapshotCreate(t *testing.T) {
	fake := newFakeZFS(t)
	resp, err := handleSnapshotCreate(context.Background(), resourceRequest(`{"volume_id":"tank/vol1","name":"daily"}`))
	if err != nil {
		t.Fatalf("handleSnapshotCreate: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["id"] != "tank/vol1@snap-daily" || result["name"] != "daily" || result["status"] != "available" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "zfs snapshot tank/vol1@snap-daily")

	newFakeZFS(t)
	resp, err = handleSnapshotCreate(context.Background(), resourceRequest(`{`))
	if err != nil {
		t.Fatalf("handleSnapshotCreate: %v", err)
	}
	requireResourceError(t, resp, "")

	newFakeZFS(t).fail(t, "out of space")
	resp, err = handleSnapshotCreate(context.Background(), resourceRequest(`{"volume_id":"tank/vol1","name":"daily"}`))
	if err != nil {
		t.Fatalf("handleSnapshotCreate: %v", err)
	}
	requireResourceError(t, resp, "zfs snapshot failed")
}

func TestHandleSnapshotDelete(t *testing.T) {
	fake := newFakeZFS(t)
	resp, err := handleSnapshotDelete(context.Background(), resourceRequest(`{"id":"tank/vol1@snap1"}`))
	if err != nil {
		t.Fatalf("handleSnapshotDelete: %v", err)
	}
	if !resp.Success || resp.Error != nil {
		t.Fatalf("unexpected response: %#v", resp)
	}
	fake.requireCall(t, "zfs destroy tank/vol1@snap1")

	newFakeZFS(t)
	for _, payload := range []string{`{`, `{}`} {
		resp, err = handleSnapshotDelete(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleSnapshotDelete: %v", err)
		}
		requireResourceError(t, resp, "")
	}

	newFakeZFS(t).fail(t, "snapshot not found")
	resp, err = handleSnapshotDelete(context.Background(), resourceRequest(`{"id":"tank/vol1@snap1"}`))
	if err != nil {
		t.Fatalf("handleSnapshotDelete: %v", err)
	}
	requireResourceError(t, resp, "zfs destroy failed")
}

func TestHandleSnapshotRollback(t *testing.T) {
	fake := newFakeZFS(t)
	resp, err := handleSnapshotRollback(context.Background(), resourceRequest(`{"snapshot_id":"tank/vol1@snap1"}`))
	if err != nil {
		t.Fatalf("handleSnapshotRollback: %v", err)
	}
	if !resp.Success || resp.Error != nil {
		t.Fatalf("unexpected response: %#v", resp)
	}
	fake.requireCall(t, "zfs rollback -R tank/vol1@snap1")

	newFakeZFS(t)
	for _, payload := range []string{`{`, `{}`} {
		resp, err = handleSnapshotRollback(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleSnapshotRollback: %v", err)
		}
		requireResourceError(t, resp, "")
	}

	newFakeZFS(t).fail(t, "rollback failed")
	resp, err = handleSnapshotRollback(context.Background(), resourceRequest(`{"snapshot_id":"tank/vol1@snap1"}`))
	if err != nil {
		t.Fatalf("handleSnapshotRollback: %v", err)
	}
	requireResourceError(t, resp, "zfs rollback failed")
}

func TestHandleSnapshotClone(t *testing.T) {
	fake := newFakeZFS(t)
	resp, err := handleSnapshotClone(context.Background(), resourceRequest(`{"snapshot_id":"tank/vol1@snap1"}`))
	if err != nil {
		t.Fatalf("handleSnapshotClone: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["id"] != "tank/vol1-clone-snap1" || result["source_snapshot"] != "tank/vol1@snap1" || result["status"] != "available" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "zfs clone tank/vol1@snap1 tank/vol1-clone-snap1")

	fake = newFakeZFS(t)
	resp, err = handleSnapshotClone(context.Background(), resourceRequest(`{"snapshot_id":"tank/vol1@snap1","clone_name":"custom"}`))
	if err != nil {
		t.Fatalf("handleSnapshotClone: %v", err)
	}
	result = requireResourceSuccess(t, resp)
	if result["id"] != "tank/vol1-clone-custom" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "zfs clone tank/vol1@snap1 tank/vol1-clone-custom")

	newFakeZFS(t)
	resp, err = handleSnapshotClone(context.Background(), resourceRequest(`{`))
	if err != nil {
		t.Fatalf("handleSnapshotClone: %v", err)
	}
	requireResourceError(t, resp, "")

	newFakeZFS(t).fail(t, "clone exists")
	resp, err = handleSnapshotClone(context.Background(), resourceRequest(`{"snapshot_id":"tank/vol1@snap1"}`))
	if err != nil {
		t.Fatalf("handleSnapshotClone: %v", err)
	}
	requireResourceError(t, resp, "zfs clone failed")
}

func TestHandleAttachmentPrepare(t *testing.T) {
	resp, err := handleAttachmentPrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: "tank/vol1", TargetResourceID: "instance-1"})
	if err != nil {
		t.Fatalf("handleAttachmentPrepare: %v", err)
	}
	if resp == nil || !resp.Success || resp.Error != nil {
		t.Fatalf("unexpected response: %#v", resp)
	}
	var result map[string]interface{}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if result["volume_id"] != "tank/vol1" || result["instance_id"] != "instance-1" {
		t.Fatalf("unexpected result: %#v", result)
	}
	if result["mount_point"] != "/mnt/zfs" || result["fs_type"] != "zfs" {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestHandleAttachmentRelease(t *testing.T) {
	resp, err := handleAttachmentRelease(context.Background(), &plugin.RelationshipRequest{SourceResourceID: "tank/vol1", TargetResourceID: "instance-1"})
	if err != nil {
		t.Fatalf("handleAttachmentRelease: %v", err)
	}
	if resp == nil || !resp.Success || resp.Error != nil {
		t.Fatalf("unexpected response: %#v", resp)
	}
}
