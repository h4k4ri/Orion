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

const fakeResticScript = `#!/bin/sh
{
	printf '%s' "$(basename "$0")"
	for arg in "$@"; do printf ' %s' "$arg"; done
	printf '\n'
} >> "$FAKE_EXEC_LOG"
if [ -n "$FAKE_EXEC_ENV" ]; then env > "$FAKE_EXEC_ENV"; fi
if [ -n "$FAKE_EXEC_STDIN" ]; then cat > "$FAKE_EXEC_STDIN"; else cat > /dev/null; fi
if [ -n "$FAKE_EXEC_STDOUT" ]; then cat "$FAKE_EXEC_STDOUT"; fi
if [ -n "$FAKE_EXEC_STDERR" ]; then cat "$FAKE_EXEC_STDERR" >&2; fi
if [ -n "$FAKE_EXEC_EXIT" ]; then exit "$(cat "$FAKE_EXEC_EXIT")"; fi
exit 0
`

type fakeRestic struct {
	t       *testing.T
	logPath string
}

func newFakeRestic(t *testing.T) *fakeRestic {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "restic")
	if err := os.WriteFile(path, []byte(fakeResticScript), 0o755); err != nil {
		t.Fatalf("write fake restic: %v", err)
	}
	logPath := filepath.Join(dir, "calls.log")
	if err := os.WriteFile(logPath, nil, 0o600); err != nil {
		t.Fatalf("create call log: %v", err)
	}
	previous := resticPath
	resticPath = path
	t.Cleanup(func() { resticPath = previous })
	t.Setenv("FAKE_EXEC_LOG", logPath)
	t.Setenv("FAKE_EXEC_ENV", "")
	t.Setenv("FAKE_EXEC_STDIN", "")
	t.Setenv("FAKE_EXEC_STDOUT", "")
	t.Setenv("FAKE_EXEC_STDERR", "")
	t.Setenv("FAKE_EXEC_EXIT", "")
	return &fakeRestic{t: t, logPath: logPath}
}

func (f *fakeRestic) option(name, content string) *fakeRestic {
	f.t.Helper()
	path := filepath.Join(filepath.Dir(f.logPath), name+".txt")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		f.t.Fatalf("write fake option %s: %v", name, err)
	}
	f.t.Setenv("FAKE_EXEC_"+name, path)
	return f
}

func (f *fakeRestic) capture(name string) string {
	f.t.Helper()
	path := filepath.Join(filepath.Dir(f.logPath), name+".capture")
	f.t.Setenv("FAKE_EXEC_"+name, path)
	return path
}

func (f *fakeRestic) calls() []string {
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

func (f *fakeRestic) requireCall(t *testing.T, want string) {
	t.Helper()
	for _, call := range f.calls() {
		if call == want {
			return
		}
	}
	t.Fatalf("missing command %q in calls %v", want, f.calls())
}

func (f *fakeRestic) requireEnv(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read captured env: %v", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if line == want {
			return
		}
	}
	t.Fatalf("missing env %q", want)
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
	if resp.Error.Code != "BACKUP_ERROR" {
		t.Fatalf("expected BACKUP_ERROR, got %s", resp.Error.Code)
	}
	if message != "" && !strings.Contains(resp.Error.Message, message) {
		t.Fatalf("expected message containing %q, got %q", message, resp.Error.Message)
	}
}

func resourceRequest(payload string) *plugin.ResourceRequest {
	return &plugin.ResourceRequest{Operation: "test", Payload: []byte(payload)}
}

func setupBackupEnv(t *testing.T) {
	t.Helper()
	t.Setenv("RESTIC_REPOSITORY", "")
	t.Setenv("RESTIC_PASSWORD", "")
}

func TestHandleBackupInit(t *testing.T) {
	setupBackupEnv(t)
	fake := newFakeRestic(t)
	envPath := fake.capture("ENV")

	resp, err := handleBackupInit(context.Background(), resourceRequest(`{"repository":"s3:https://minio/backup","password":"secret"}`))
	if err != nil {
		t.Fatalf("handleBackupInit: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["repository"] != "s3:https://minio/backup" || result["status"] != "initialized" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "restic init")
	fake.requireEnv(t, envPath, "RESTIC_REPOSITORY=s3:https://minio/backup")
	fake.requireEnv(t, envPath, "RESTIC_PASSWORD=secret")
}

func TestHandleBackupInitDefaults(t *testing.T) {
	setupBackupEnv(t)
	fake := newFakeRestic(t)
	envPath := fake.capture("ENV")

	resp, err := handleBackupInit(context.Background(), resourceRequest(`{"repository":"/var/backups"}`))
	if err != nil {
		t.Fatalf("handleBackupInit: %v", err)
	}
	requireResourceSuccess(t, resp)
	fake.requireEnv(t, envPath, "RESTIC_PASSWORD=backup-password")

	t.Setenv("RESTIC_PASSWORD", "from-env")
	newFakeRestic(t)
	envPath = fake.capture("ENV")
	resp, err = handleBackupInit(context.Background(), resourceRequest(`{"repository":"/var/backups"}`))
	if err != nil {
		t.Fatalf("handleBackupInit: %v", err)
	}
	requireResourceSuccess(t, resp)
	fake.requireEnv(t, envPath, "RESTIC_PASSWORD=from-env")
}

func TestHandleBackupInitAlreadyInitialized(t *testing.T) {
	setupBackupEnv(t)
	newFakeRestic(t).option("STDERR", "Fatal: repository already initialized\n").option("EXIT", "1")
	resp, err := handleBackupInit(context.Background(), resourceRequest(`{"repository":"/var/backups"}`))
	if err != nil {
		t.Fatalf("handleBackupInit: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["status"] != "already_initialized" {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestHandleBackupInitErrors(t *testing.T) {
	setupBackupEnv(t)
	newFakeRestic(t)
	resp, err := handleBackupInit(context.Background(), resourceRequest(`{`))
	if err != nil {
		t.Fatalf("handleBackupInit: %v", err)
	}
	requireResourceError(t, resp, "")

	resp, err = handleBackupInit(context.Background(), resourceRequest(`{}`))
	if err != nil {
		t.Fatalf("handleBackupInit: %v", err)
	}
	requireResourceError(t, resp, "repository is required")

	newFakeRestic(t).option("STDERR", "permission denied").option("EXIT", "1")
	resp, err = handleBackupInit(context.Background(), resourceRequest(`{"repository":"/var/backups"}`))
	if err != nil {
		t.Fatalf("handleBackupInit: %v", err)
	}
	requireResourceError(t, resp, "permission denied")
}

func TestHandleBackupCreate(t *testing.T) {
	setupBackupEnv(t)
	fake := newFakeRestic(t).option("STDOUT", `{"snapshot_id":"abc123"}`)
	envPath := fake.capture("ENV")

	resp, err := handleBackupCreate(context.Background(), resourceRequest(`{"paths":["/data","/etc"],"repository":"/var/backups","password":"secret","tags":["daily","prod"],"host":"host1"}`))
	if err != nil {
		t.Fatalf("handleBackupCreate: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["id"] != "abc123" || result["snapshot_id"] != "abc123" || result["status"] != "created" {
		t.Fatalf("unexpected result: %#v", result)
	}
	if result["host"] != "host1" || result["repository"] != "/var/backups" {
		t.Fatalf("unexpected result: %#v", result)
	}
	paths, _ := result["paths"].([]interface{})
	if len(paths) != 2 || paths[0] != "/data" || paths[1] != "/etc" {
		t.Fatalf("unexpected paths: %#v", result["paths"])
	}
	fake.requireCall(t, "restic backup --tag daily --tag prod --host host1 --json /data /etc")
	fake.requireEnv(t, envPath, "RESTIC_REPOSITORY=/var/backups")
	fake.requireEnv(t, envPath, "RESTIC_PASSWORD=secret")
}

func TestHandleBackupCreateDefaults(t *testing.T) {
	setupBackupEnv(t)
	hostname, err := os.Hostname()
	if err != nil {
		t.Fatalf("hostname: %v", err)
	}
	t.Setenv("RESTIC_REPOSITORY", "/srv/restic")
	t.Setenv("RESTIC_PASSWORD", "envpass")
	fake := newFakeRestic(t).option("STDOUT", "not-json")
	envPath := fake.capture("ENV")

	resp, err := handleBackupCreate(context.Background(), resourceRequest(`{"paths":["/data"]}`))
	if err != nil {
		t.Fatalf("handleBackupCreate: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["repository"] != "/srv/restic" || result["host"] != hostname || result["snapshot_id"] != "" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "restic backup --host "+hostname+" --json /data")
	fake.requireEnv(t, envPath, "RESTIC_REPOSITORY=/srv/restic")
	fake.requireEnv(t, envPath, "RESTIC_PASSWORD=envpass")
}

func TestHandleBackupCreateErrors(t *testing.T) {
	setupBackupEnv(t)
	newFakeRestic(t)
	resp, err := handleBackupCreate(context.Background(), resourceRequest(`{`))
	if err != nil {
		t.Fatalf("handleBackupCreate: %v", err)
	}
	requireResourceError(t, resp, "")

	resp, err = handleBackupCreate(context.Background(), resourceRequest(`{"paths":[]}`))
	if err != nil {
		t.Fatalf("handleBackupCreate: %v", err)
	}
	requireResourceError(t, resp, "paths are required")

	newFakeRestic(t).option("STDERR", "repository locked").option("EXIT", "1")
	resp, err = handleBackupCreate(context.Background(), resourceRequest(`{"paths":["/data"]}`))
	if err != nil {
		t.Fatalf("handleBackupCreate: %v", err)
	}
	requireResourceError(t, resp, "repository locked")
}

func TestHandleBackupRestore(t *testing.T) {
	setupBackupEnv(t)
	fake := newFakeRestic(t)
	envPath := fake.capture("ENV")

	resp, err := handleBackupRestore(context.Background(), resourceRequest(`{"snapshot_id":"abc","target":"/restore","repository":"/repo","password":"pw"}`))
	if err != nil {
		t.Fatalf("handleBackupRestore: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["id"] != "abc" || result["target"] != "/restore" || result["repository"] != "/repo" || result["status"] != "restored" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "restic restore abc --target /restore --json")
	fake.requireEnv(t, envPath, "RESTIC_REPOSITORY=/repo")
	fake.requireEnv(t, envPath, "RESTIC_PASSWORD=pw")
}

func TestHandleBackupRestoreErrors(t *testing.T) {
	setupBackupEnv(t)
	newFakeRestic(t)
	resp, err := handleBackupRestore(context.Background(), resourceRequest(`{`))
	if err != nil {
		t.Fatalf("handleBackupRestore: %v", err)
	}
	requireResourceError(t, resp, "")

	resp, err = handleBackupRestore(context.Background(), resourceRequest(`{"target":"/restore"}`))
	if err != nil {
		t.Fatalf("handleBackupRestore: %v", err)
	}
	requireResourceError(t, resp, "snapshot_id is required")

	resp, err = handleBackupRestore(context.Background(), resourceRequest(`{"snapshot_id":"abc"}`))
	if err != nil {
		t.Fatalf("handleBackupRestore: %v", err)
	}
	requireResourceError(t, resp, "target is required")

	newFakeRestic(t).option("EXIT", "1")
	resp, err = handleBackupRestore(context.Background(), resourceRequest(`{"snapshot_id":"abc","target":"/restore"}`))
	if err != nil {
		t.Fatalf("handleBackupRestore: %v", err)
	}
	requireResourceError(t, resp, "")
}

func TestHandleBackupSnapshots(t *testing.T) {
	setupBackupEnv(t)
	fake := newFakeRestic(t).option("STDOUT", `[{"id":"s1","hostname":"host1"},{"id":"s2","hostname":"host2"}]`)
	resp, err := handleBackupSnapshots(context.Background(), resourceRequest(`{"repository":"/repo","password":"pw","host":"host1","path":"/data","latest":true}`))
	if err != nil {
		t.Fatalf("handleBackupSnapshots: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["count"].(float64) != 2 || result["repository"] != "/repo" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "restic snapshots --json --latest 1 --host host1 --path /data")

	fake = newFakeRestic(t).option("STDOUT", "[]")
	resp, err = handleBackupSnapshots(context.Background(), resourceRequest(`{"repository":"/repo"}`))
	if err != nil {
		t.Fatalf("handleBackupSnapshots: %v", err)
	}
	requireResourceSuccess(t, resp)
	fake.requireCall(t, "restic snapshots --json")
}

func TestHandleBackupSnapshotsErrors(t *testing.T) {
	setupBackupEnv(t)
	newFakeRestic(t)
	resp, err := handleBackupSnapshots(context.Background(), resourceRequest(`{`))
	if err != nil {
		t.Fatalf("handleBackupSnapshots: %v", err)
	}
	requireResourceError(t, resp, "")

	newFakeRestic(t).option("STDOUT", "not-json")
	resp, err = handleBackupSnapshots(context.Background(), resourceRequest(`{}`))
	if err != nil {
		t.Fatalf("handleBackupSnapshots: %v", err)
	}
	requireResourceError(t, resp, "failed to parse snapshots")

	newFakeRestic(t).option("EXIT", "1")
	resp, err = handleBackupSnapshots(context.Background(), resourceRequest(`{}`))
	if err != nil {
		t.Fatalf("handleBackupSnapshots: %v", err)
	}
	requireResourceError(t, resp, "")
}

func TestHandleBackupForgetSnapshot(t *testing.T) {
	setupBackupEnv(t)
	fake := newFakeRestic(t).option("STDOUT", `[{"id":"gone"}]`)
	resp, err := handleBackupForget(context.Background(), resourceRequest(`{"snapshot_id":"snap1","repository":"/repo"}`))
	if err != nil {
		t.Fatalf("handleBackupForget: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["count"].(float64) != 1 || result["status"] != "forgot" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "restic forget --json snap1")
}

func TestHandleBackupForgetRetention(t *testing.T) {
	setupBackupEnv(t)
	fake := newFakeRestic(t).option("STDOUT", "not-json")
	resp, err := handleBackupForget(context.Background(), resourceRequest(`{"repository":"/repo","keep_last":3,"keep_daily":7,"keep_weekly":4,"keep_monthly":12,"keep_tags":["a","b"]}`))
	if err != nil {
		t.Fatalf("handleBackupForget: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["count"].(float64) != 0 {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "restic forget --json --keep-last 3 --keep-daily 7 --keep-weekly 4 --keep-monthly 12 --keep-tag a --keep-tag b")

	fake = newFakeRestic(t)
	if _, err := handleBackupForget(context.Background(), resourceRequest(`{}`)); err != nil {
		t.Fatalf("handleBackupForget: %v", err)
	}
	fake.requireCall(t, "restic forget --json")
}

func TestHandleBackupForgetErrors(t *testing.T) {
	setupBackupEnv(t)
	newFakeRestic(t)
	resp, err := handleBackupForget(context.Background(), resourceRequest(`{`))
	if err != nil {
		t.Fatalf("handleBackupForget: %v", err)
	}
	requireResourceError(t, resp, "")

	newFakeRestic(t).option("EXIT", "1")
	resp, err = handleBackupForget(context.Background(), resourceRequest(`{}`))
	if err != nil {
		t.Fatalf("handleBackupForget: %v", err)
	}
	requireResourceError(t, resp, "")
}

func TestHandleBackupPrune(t *testing.T) {
	setupBackupEnv(t)
	fake := newFakeRestic(t)
	resp, err := handleBackupPrune(context.Background(), resourceRequest(`{"repository":"/repo"}`))
	if err != nil {
		t.Fatalf("handleBackupPrune: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["repository"] != "/repo" || result["status"] != "pruned" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "restic prune --json")

	newFakeRestic(t)
	resp, err = handleBackupPrune(context.Background(), resourceRequest(`{`))
	if err != nil {
		t.Fatalf("handleBackupPrune: %v", err)
	}
	requireResourceError(t, resp, "")

	newFakeRestic(t).option("EXIT", "1")
	resp, err = handleBackupPrune(context.Background(), resourceRequest(`{}`))
	if err != nil {
		t.Fatalf("handleBackupPrune: %v", err)
	}
	requireResourceError(t, resp, "")
}

func TestHandleBackupCheck(t *testing.T) {
	setupBackupEnv(t)
	fake := newFakeRestic(t).option("STDOUT", "no errors were found\n")
	resp, err := handleBackupCheck(context.Background(), resourceRequest(`{"repository":"/repo","read_data":true}`))
	if err != nil {
		t.Fatalf("handleBackupCheck: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["status"] != "checked" || result["output"] != "no errors were found\n" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "restic check --json --read-data")

	fake = newFakeRestic(t)
	if _, err := handleBackupCheck(context.Background(), resourceRequest(`{}`)); err != nil {
		t.Fatalf("handleBackupCheck: %v", err)
	}
	fake.requireCall(t, "restic check --json")

	newFakeRestic(t)
	resp, err = handleBackupCheck(context.Background(), resourceRequest(`{`))
	if err != nil {
		t.Fatalf("handleBackupCheck: %v", err)
	}
	requireResourceError(t, resp, "")

	newFakeRestic(t).option("EXIT", "1")
	resp, err = handleBackupCheck(context.Background(), resourceRequest(`{}`))
	if err != nil {
		t.Fatalf("handleBackupCheck: %v", err)
	}
	requireResourceError(t, resp, "")
}

func TestHandleBackupMount(t *testing.T) {
	setupBackupEnv(t)
	newFakeRestic(t)
	resp, err := handleBackupMount(context.Background(), resourceRequest(`{"mount_point":"/mnt/restic","repository":"/repo","snapshot_id":"snap1"}`))
	if err != nil {
		t.Fatalf("handleBackupMount: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["mount_point"] != "/mnt/restic" || result["snapshot_id"] != "snap1" || result["status"] != "mounting" {
		t.Fatalf("unexpected result: %#v", result)
	}

	resp, err = handleBackupMount(context.Background(), resourceRequest(`{"mount_point":"/mnt/restic"}`))
	if err != nil {
		t.Fatalf("handleBackupMount: %v", err)
	}
	requireResourceSuccess(t, resp)
}

func TestHandleBackupMountErrors(t *testing.T) {
	setupBackupEnv(t)
	newFakeRestic(t)
	resp, err := handleBackupMount(context.Background(), resourceRequest(`{`))
	if err != nil {
		t.Fatalf("handleBackupMount: %v", err)
	}
	requireResourceError(t, resp, "")

	resp, err = handleBackupMount(context.Background(), resourceRequest(`{}`))
	if err != nil {
		t.Fatalf("handleBackupMount: %v", err)
	}
	requireResourceError(t, resp, "mount_point is required")
}

func TestHandleBackupCat(t *testing.T) {
	setupBackupEnv(t)
	fake := newFakeRestic(t).option("STDOUT", `{"id":"snap1","paths":["/data"]}`)
	resp, err := handleBackupCat(context.Background(), resourceRequest(`{"snapshot_id":"snap1","repository":"/repo"}`))
	if err != nil {
		t.Fatalf("handleBackupCat: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["id"] != "snap1" || result["repository"] != "/repo" {
		t.Fatalf("unexpected result: %#v", result)
	}
	snapshot, _ := result["snapshot"].(map[string]interface{})
	if snapshot["id"] != "snap1" {
		t.Fatalf("unexpected snapshot: %#v", result["snapshot"])
	}
	fake.requireCall(t, "restic cat snapshots snap1")

	newFakeRestic(t)
	resp, err = handleBackupCat(context.Background(), resourceRequest(`{`))
	if err != nil {
		t.Fatalf("handleBackupCat: %v", err)
	}
	requireResourceError(t, resp, "")

	resp, err = handleBackupCat(context.Background(), resourceRequest(`{}`))
	if err != nil {
		t.Fatalf("handleBackupCat: %v", err)
	}
	requireResourceError(t, resp, "snapshot_id is required")

	newFakeRestic(t).option("EXIT", "1")
	resp, err = handleBackupCat(context.Background(), resourceRequest(`{"snapshot_id":"snap1"}`))
	if err != nil {
		t.Fatalf("handleBackupCat: %v", err)
	}
	requireResourceError(t, resp, "")
}
