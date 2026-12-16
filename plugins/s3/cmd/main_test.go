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
	t.Setenv("FAKE_EXEC_STDIN", "")
	t.Setenv("FAKE_EXEC_STDOUT", "")
	t.Setenv("FAKE_EXEC_STDERR", "")
	t.Setenv("FAKE_EXEC_EXIT", "")
	t.Setenv("FAKE_EXEC_FAIL_AT", "")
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

func (f *fakeCLI) capture(name string) string {
	f.t.Helper()
	path := filepath.Join(filepath.Dir(f.logPath), name+".capture")
	f.t.Setenv("FAKE_EXEC_"+name, path)
	return path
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

func requireResourceError(t *testing.T, resp *plugin.ResourceResponse) {
	t.Helper()
	if resp == nil {
		t.Fatal("nil response")
	}
	if resp.Success || resp.Error == nil {
		t.Fatalf("expected error, got %#v", resp)
	}
	if resp.Error.Code != "S3_ERROR" {
		t.Fatalf("expected S3_ERROR, got %s", resp.Error.Code)
	}
	if resp.Error.Message == "" {
		t.Fatal("expected error message")
	}
}

func resourceRequest(payload string) *plugin.ResourceRequest {
	return &plugin.ResourceRequest{Operation: "test", Payload: []byte(payload)}
}

func setupS3Env(t *testing.T) {
	t.Helper()
	t.Setenv("ORION_S3_ALIAS", "")
	t.Setenv("ORION_S3_ENDPOINT", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
}

func TestEnsureAlias(t *testing.T) {
	setupS3Env(t)
	fake := newFakeCLI(t, "mc")

	alias, err := ensureAlias(context.Background(), "", "")
	if err != nil || alias != "myminio" {
		t.Fatalf("unexpected default alias: %q %v", alias, err)
	}
	if len(fake.calls()) != 0 {
		t.Fatalf("expected no mc calls, got %v", fake.calls())
	}

	alias, err = ensureAlias(context.Background(), "https://s3.example.com:9000", "")
	if err != nil || alias != "orion-s3-example-com" {
		t.Fatalf("unexpected derived alias: %q %v", alias, err)
	}
	fake.requireCall(t, "mc alias set orion-s3-example-com https://s3.example.com:9000 minioadmin minioadmin")

	alias, err = ensureAlias(context.Background(), "http://10.0.0.1:9000", "custom")
	if err != nil || alias != "custom" {
		t.Fatalf("unexpected requested alias: %q %v", alias, err)
	}
	fake.requireCall(t, "mc alias set custom http://10.0.0.1:9000 minioadmin minioadmin")
}

func TestEnsureAliasEnvironment(t *testing.T) {
	setupS3Env(t)
	t.Setenv("ORION_S3_ALIAS", "envalias")
	t.Setenv("ORION_S3_ENDPOINT", "https://env.example.com")
	t.Setenv("AWS_ACCESS_KEY_ID", "key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret")
	fake := newFakeCLI(t, "mc")
	alias, err := ensureAlias(context.Background(), "", "")
	if err != nil || alias != "orion-env-example-com" {
		t.Fatalf("unexpected alias: %q %v", alias, err)
	}
	fake.requireCall(t, "mc alias set orion-env-example-com https://env.example.com key secret")
}

func TestEnsureAliasFailureAndInvalidEndpoint(t *testing.T) {
	setupS3Env(t)
	newFakeCLI(t, "mc").option("EXIT", "1")
	if _, err := ensureAlias(context.Background(), "https://s3.example.com", ""); err == nil {
		t.Fatal("expected alias set failure")
	}

	setupS3Env(t)
	fake := newFakeCLI(t, "mc")
	alias, err := ensureAlias(context.Background(), "://bad-url", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if alias != "myminio" {
		t.Fatalf("expected fallback alias, got %q", alias)
	}
	fake.requireCall(t, "mc alias set myminio ://bad-url minioadmin minioadmin")
}

func TestStorageAliasAndHelpers(t *testing.T) {
	setupS3Env(t)
	newFakeCLI(t, "mc")
	alias, err := storageAlias(context.Background(), nil)
	if err != nil || alias != "myminio" {
		t.Fatalf("unexpected alias: %q %v", alias, err)
	}
	alias, err = storageAlias(context.Background(), map[string]interface{}{"alias": "explicit"})
	if err != nil || alias != "explicit" {
		t.Fatalf("unexpected alias: %q %v", alias, err)
	}
	if got := stringValue(42); got != "" {
		t.Fatalf("stringValue = %q", got)
	}
	if got := stringValue("text"); got != "text" {
		t.Fatalf("stringValue = %q", got)
	}
	t.Setenv("ORION_TEST_ENV", "value")
	if got := getEnvOr("ORION_TEST_ENV", "fallback"); got != "value" {
		t.Fatalf("getEnvOr = %q", got)
	}
	t.Setenv("ORION_TEST_ENV", "")
	if got := getEnvOr("ORION_TEST_ENV", "fallback"); got != "fallback" {
		t.Fatalf("getEnvOr = %q", got)
	}
}

func TestHandleBucketCreate(t *testing.T) {
	setupS3Env(t)
	fake := newFakeCLI(t, "mc")
	resp, err := handleBucketCreate(context.Background(), resourceRequest(`{"name":"bucket1"}`))
	if err != nil {
		t.Fatalf("handleBucketCreate: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["id"] != "myminio/bucket1" || result["name"] != "bucket1" || result["status"] != "created" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "mc mb myminio/bucket1")

	fake = newFakeCLI(t, "mc")
	resp, err = handleBucketCreate(context.Background(), resourceRequest(`{"name":"bucket2","region":"us-east-1"}`))
	if err != nil {
		t.Fatalf("handleBucketCreate: %v", err)
	}
	result = requireResourceSuccess(t, resp)
	if result["region"] != "us-east-1" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "mc mb myminio/bucket2 --region us-east-1")
}

func TestHandleBucketCreateWithEndpoint(t *testing.T) {
	setupS3Env(t)
	fake := newFakeCLI(t, "mc")
	resp, err := handleBucketCreate(context.Background(), resourceRequest(`{"name":"bucket1","endpoint":"https://s3.example.com"}`))
	if err != nil {
		t.Fatalf("handleBucketCreate: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["id"] != "orion-s3-example-com/bucket1" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "mc alias set orion-s3-example-com https://s3.example.com minioadmin minioadmin")
	fake.requireCall(t, "mc mb orion-s3-example-com/bucket1")
}

func TestHandleBucketCreateErrors(t *testing.T) {
	setupS3Env(t)
	newFakeCLI(t, "mc")
	resp, err := handleBucketCreate(context.Background(), resourceRequest(`{`))
	if err != nil {
		t.Fatalf("handleBucketCreate: %v", err)
	}
	requireResourceError(t, resp)

	resp, err = handleBucketCreate(context.Background(), resourceRequest(`{}`))
	if err != nil {
		t.Fatalf("handleBucketCreate: %v", err)
	}
	requireResourceError(t, resp)

	newFakeCLI(t, "mc").option("EXIT", "1")
	resp, err = handleBucketCreate(context.Background(), resourceRequest(`{"name":"bucket1"}`))
	if err != nil {
		t.Fatalf("handleBucketCreate: %v", err)
	}
	requireResourceError(t, resp)

	newFakeCLI(t, "mc").option("FAIL_AT", "2")
	resp, err = handleBucketCreate(context.Background(), resourceRequest(`{"name":"bucket1","endpoint":"https://s3.example.com"}`))
	if err != nil {
		t.Fatalf("handleBucketCreate: %v", err)
	}
	requireResourceError(t, resp)
}

func TestHandleBucketDelete(t *testing.T) {
	setupS3Env(t)
	fake := newFakeCLI(t, "mc")
	resp, err := handleBucketDelete(context.Background(), resourceRequest(`{"id":"myminio/bucket1"}`))
	if err != nil {
		t.Fatalf("handleBucketDelete: %v", err)
	}
	if !resp.Success || resp.Error != nil || len(resp.Result) != 0 {
		t.Fatalf("unexpected response: %#v", resp)
	}
	fake.requireCall(t, "mc rb myminio/bucket1 --force")

	for _, payload := range []string{`{`, `{}`} {
		resp, err = handleBucketDelete(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleBucketDelete: %v", err)
		}
		requireResourceError(t, resp)
	}

	newFakeCLI(t, "mc").option("EXIT", "1")
	resp, err = handleBucketDelete(context.Background(), resourceRequest(`{"id":"myminio/bucket1"}`))
	if err != nil {
		t.Fatalf("handleBucketDelete: %v", err)
	}
	requireResourceError(t, resp)
}

func TestHandleBucketList(t *testing.T) {
	setupS3Env(t)
	fake := newFakeCLI(t, "mc").option("STDOUT", "[2026-01-01 10:00:00 UTC]   1.2KiB myminio/bucket1\n[2026-01-02 11:00:00 UTC]   2.0KiB myminio/bucket2\nnoise\n")
	resp, err := handleBucketList(context.Background(), resourceRequest(`{}`))
	if err != nil {
		t.Fatalf("handleBucketList: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	buckets, _ := result["buckets"].([]interface{})
	if len(buckets) != 2 {
		t.Fatalf("unexpected buckets: %#v", result["buckets"])
	}
	first, _ := buckets[0].(map[string]interface{})
	if first["name"] != "bucket1" || first["size"] != "UTC]" || first["created"] != "[2026-01-01" {
		t.Fatalf("unexpected bucket: %#v", first)
	}
	fake.requireCall(t, "mc ls myminio/")

	resp, err = handleBucketList(context.Background(), &plugin.ResourceRequest{})
	if err != nil {
		t.Fatalf("handleBucketList: %v", err)
	}
	requireResourceSuccess(t, resp)

	resp, err = handleBucketList(context.Background(), resourceRequest(`{`))
	if err != nil {
		t.Fatalf("handleBucketList: %v", err)
	}
	requireResourceError(t, resp)

	newFakeCLI(t, "mc").option("EXIT", "1")
	resp, err = handleBucketList(context.Background(), resourceRequest(`{}`))
	if err != nil {
		t.Fatalf("handleBucketList: %v", err)
	}
	requireResourceError(t, resp)
}

func TestHandleObjectPut(t *testing.T) {
	setupS3Env(t)
	fake := newFakeCLI(t, "mc")
	body := fake.capture("STDIN")
	resp, err := handleObjectPut(context.Background(), resourceRequest(`{"bucket":"bucket1","key":"dir/obj.txt","body":"hello"}`))
	if err != nil {
		t.Fatalf("handleObjectPut: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["id"] != "bucket1/dir/obj.txt" || result["bucket"] != "bucket1" || result["key"] != "dir/obj.txt" || result["status"] != "uploaded" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "mc cp /dev/stdin myminio/bucket1/dir/obj.txt")
	data, err := os.ReadFile(body)
	if err != nil {
		t.Fatalf("read captured stdin: %v", err)
	}
	if string(data) != "hello" {
		t.Fatalf("unexpected stdin %q", data)
	}

	fake = newFakeCLI(t, "mc")
	resp, err = handleObjectPut(context.Background(), resourceRequest(`{"bucket":"bucket1","key":"obj.bin","source_file":"/tmp/obj.bin","storage_class":"STANDARD_IA","content_type":"application/octet-stream"}`))
	if err != nil {
		t.Fatalf("handleObjectPut: %v", err)
	}
	requireResourceSuccess(t, resp)
	fake.requireCall(t, "mc cp --attr x-amz-storage-class=STANDARD_IA --attr Content-Type=application/octet-stream /tmp/obj.bin myminio/bucket1/obj.bin")
}

func TestHandleObjectPutErrors(t *testing.T) {
	setupS3Env(t)
	newFakeCLI(t, "mc")
	for _, payload := range []string{`{`, `{"bucket":"bucket1"}`, `{"key":"obj"}`} {
		resp, err := handleObjectPut(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleObjectPut: %v", err)
		}
		requireResourceError(t, resp)
	}

	newFakeCLI(t, "mc").option("EXIT", "1")
	resp, err := handleObjectPut(context.Background(), resourceRequest(`{"bucket":"bucket1","key":"obj"}`))
	if err != nil {
		t.Fatalf("handleObjectPut: %v", err)
	}
	requireResourceError(t, resp)

	newFakeCLI(t, "mc").option("FAIL_AT", "1")
	resp, err = handleObjectPut(context.Background(), resourceRequest(`{"bucket":"bucket1","key":"obj","endpoint":"https://s3.example.com"}`))
	if err != nil {
		t.Fatalf("handleObjectPut: %v", err)
	}
	requireResourceError(t, resp)
}

func TestHandleObjectGet(t *testing.T) {
	setupS3Env(t)
	fake := newFakeCLI(t, "mc").option("STDOUT", "payload")
	resp, err := handleObjectGet(context.Background(), resourceRequest(`{"bucket":"bucket1","key":"obj"}`))
	if err != nil {
		t.Fatalf("handleObjectGet: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["bucket"] != "bucket1" || result["key"] != "obj" || result["data"] != "payload" || result["size"].(float64) != 7 {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "mc cat myminio/bucket1/obj")

	fake = newFakeCLI(t, "mc")
	resp, err = handleObjectGet(context.Background(), resourceRequest(`{"bucket":"bucket1","key":"obj","dest_file":"/tmp/out.bin"}`))
	if err != nil {
		t.Fatalf("handleObjectGet: %v", err)
	}
	requireResourceSuccess(t, resp)
	fake.requireCall(t, "mc cp myminio/bucket1/obj /tmp/out.bin")
}

func TestHandleObjectGetErrors(t *testing.T) {
	setupS3Env(t)
	newFakeCLI(t, "mc")
	for _, payload := range []string{`{`, `{"bucket":"bucket1"}`} {
		resp, err := handleObjectGet(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleObjectGet: %v", err)
		}
		requireResourceError(t, resp)
	}

	newFakeCLI(t, "mc").option("EXIT", "1")
	resp, err := handleObjectGet(context.Background(), resourceRequest(`{"bucket":"bucket1","key":"obj"}`))
	if err != nil {
		t.Fatalf("handleObjectGet: %v", err)
	}
	requireResourceError(t, resp)
}

func TestHandleObjectDelete(t *testing.T) {
	setupS3Env(t)
	fake := newFakeCLI(t, "mc")
	resp, err := handleObjectDelete(context.Background(), resourceRequest(`{"bucket":"bucket1","key":"obj","version_id":"v1"}`))
	if err != nil {
		t.Fatalf("handleObjectDelete: %v", err)
	}
	if !resp.Success || resp.Error != nil {
		t.Fatalf("unexpected response: %#v", resp)
	}
	fake.requireCall(t, "mc rm myminio/bucket1/obj?versionId=v1")

	fake = newFakeCLI(t, "mc")
	if _, err := handleObjectDelete(context.Background(), resourceRequest(`{"bucket":"bucket1","key":"obj"}`)); err != nil {
		t.Fatalf("handleObjectDelete: %v", err)
	}
	fake.requireCall(t, "mc rm myminio/bucket1/obj")

	newFakeCLI(t, "mc")
	for _, payload := range []string{`{`, `{"bucket":"bucket1"}`} {
		resp, err := handleObjectDelete(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleObjectDelete: %v", err)
		}
		requireResourceError(t, resp)
	}

	newFakeCLI(t, "mc").option("EXIT", "1")
	resp, err = handleObjectDelete(context.Background(), resourceRequest(`{"bucket":"bucket1","key":"obj"}`))
	if err != nil {
		t.Fatalf("handleObjectDelete: %v", err)
	}
	requireResourceError(t, resp)
}

func TestHandleObjectList(t *testing.T) {
	setupS3Env(t)
	fake := newFakeCLI(t, "mc").option("STDOUT", "[2026-01-01 10:00:00 UTC]   1.2KiB myminio/bucket1/dir/obj1\n[2026-01-02 11:00:00 UTC]   2.0KiB myminio/bucket1/obj2\nnoise\n")
	resp, err := handleObjectList(context.Background(), resourceRequest(`{"bucket":"bucket1"}`))
	if err != nil {
		t.Fatalf("handleObjectList: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	objects, _ := result["objects"].([]interface{})
	if len(objects) != 2 {
		t.Fatalf("unexpected objects: %#v", result["objects"])
	}
	first, _ := objects[0].(map[string]interface{})
	if first["key"] != "dir/obj1" || first["size"] != "UTC]" || first["last_modified"] != "[2026-01-01 10:00:00" {
		t.Fatalf("unexpected object: %#v", first)
	}
	fake.requireCall(t, "mc ls myminio/bucket1")

	fake = newFakeCLI(t, "mc")
	resp, err = handleObjectList(context.Background(), resourceRequest(`{"bucket":"bucket1","prefix":"dir/"}`))
	if err != nil {
		t.Fatalf("handleObjectList: %v", err)
	}
	requireResourceSuccess(t, resp)
	fake.requireCall(t, "mc ls myminio/bucket1/dir/")
}

func TestHandleObjectListErrors(t *testing.T) {
	setupS3Env(t)
	newFakeCLI(t, "mc")
	for _, payload := range []string{`{`, `{}`} {
		resp, err := handleObjectList(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleObjectList: %v", err)
		}
		requireResourceError(t, resp)
	}

	newFakeCLI(t, "mc").option("EXIT", "1")
	resp, err := handleObjectList(context.Background(), resourceRequest(`{"bucket":"bucket1"}`))
	if err != nil {
		t.Fatalf("handleObjectList: %v", err)
	}
	requireResourceError(t, resp)
}

func TestHandleObjectCopy(t *testing.T) {
	setupS3Env(t)
	fake := newFakeCLI(t, "mc")
	resp, err := handleObjectCopy(context.Background(), resourceRequest(`{"src_bucket":"b1","src_key":"a","dst_bucket":"b2","dst_key":"b"}`))
	if err != nil {
		t.Fatalf("handleObjectCopy: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["id"] != "b2/b" || result["src_bucket"] != "b1" || result["dst_key"] != "b" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "mc cp myminio/b1/a myminio/b2/b")

	newFakeCLI(t, "mc")
	for _, payload := range []string{`{`, `{"src_bucket":"b1"}`, `{"src_bucket":"b1","src_key":"a","dst_bucket":"b2"}`} {
		resp, err := handleObjectCopy(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleObjectCopy: %v", err)
		}
		requireResourceError(t, resp)
	}

	newFakeCLI(t, "mc").option("EXIT", "1")
	resp, err = handleObjectCopy(context.Background(), resourceRequest(`{"src_bucket":"b1","src_key":"a","dst_bucket":"b2","dst_key":"b"}`))
	if err != nil {
		t.Fatalf("handleObjectCopy: %v", err)
	}
	requireResourceError(t, resp)
}

func TestHandleObjectMetadata(t *testing.T) {
	setupS3Env(t)
	fake := newFakeCLI(t, "mc").option("STDOUT", "Name        : bucket1/obj\nSize        : 1.2KiB\nContent-Type: text/plain\ninvalid line\n")
	resp, err := handleObjectMetadata(context.Background(), resourceRequest(`{"bucket":"bucket1","key":"obj"}`))
	if err != nil {
		t.Fatalf("handleObjectMetadata: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	metadata, _ := result["metadata"].(map[string]interface{})
	if metadata["Name"] != "bucket1/obj" || metadata["Size"] != "1.2KiB" || metadata["Content-Type"] != "text/plain" {
		t.Fatalf("unexpected metadata: %#v", metadata)
	}
	fake.requireCall(t, "mc stat myminio/bucket1/obj")

	newFakeCLI(t, "mc")
	for _, payload := range []string{`{`, `{"bucket":"bucket1"}`} {
		resp, err := handleObjectMetadata(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleObjectMetadata: %v", err)
		}
		requireResourceError(t, resp)
	}

	newFakeCLI(t, "mc").option("EXIT", "1")
	resp, err = handleObjectMetadata(context.Background(), resourceRequest(`{"bucket":"bucket1","key":"obj"}`))
	if err != nil {
		t.Fatalf("handleObjectMetadata: %v", err)
	}
	requireResourceError(t, resp)
}

func TestHandleSetVersioning(t *testing.T) {
	setupS3Env(t)
	fake := newFakeCLI(t, "mc")
	resp, err := handleSetVersioning(context.Background(), resourceRequest(`{"bucket":"bucket1","enabled":true}`))
	if err != nil {
		t.Fatalf("handleSetVersioning: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["bucket"] != "bucket1" || result["enabled"] != true {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "mc version enable myminio/bucket1")

	fake = newFakeCLI(t, "mc")
	if _, err := handleSetVersioning(context.Background(), resourceRequest(`{"bucket":"bucket1","enabled":false}`)); err != nil {
		t.Fatalf("handleSetVersioning: %v", err)
	}
	fake.requireCall(t, "mc version suspend myminio/bucket1")

	newFakeCLI(t, "mc")
	for _, payload := range []string{`{`, `{}`} {
		resp, err := handleSetVersioning(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleSetVersioning: %v", err)
		}
		requireResourceError(t, resp)
	}

	newFakeCLI(t, "mc").option("EXIT", "1")
	resp, err = handleSetVersioning(context.Background(), resourceRequest(`{"bucket":"bucket1","enabled":true}`))
	if err != nil {
		t.Fatalf("handleSetVersioning: %v", err)
	}
	requireResourceError(t, resp)
}

func TestHandleSetLifecycle(t *testing.T) {
	setupS3Env(t)
	fake := newFakeCLI(t, "mc")
	stdin := fake.capture("STDIN")
	resp, err := handleSetLifecycle(context.Background(), resourceRequest(`{"bucket":"bucket1","rules":[{"ID":"expire","Status":"Enabled","Expiration":{"Days":30}}]}`))
	if err != nil {
		t.Fatalf("handleSetLifecycle: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["bucket"] != "bucket1" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "mc ilm import myminio/bucket1")
	data, err := os.ReadFile(stdin)
	if err != nil {
		t.Fatalf("read stdin: %v", err)
	}
	var rules struct {
		Rules []map[string]interface{} `json:"Rules"`
	}
	if err := json.Unmarshal(data, &rules); err != nil || len(rules.Rules) != 1 || rules.Rules[0]["ID"] != "expire" {
		t.Fatalf("unexpected lifecycle payload %q: %v", data, err)
	}

	configuration := `{"Rules":[{"ID":"explicit","Status":"Enabled"}]}`
	newFakeCLI(t, "mc")
	resp, err = handleSetLifecycle(context.Background(), resourceRequest(`{"bucket":"bucket1","configuration":`+configuration+`}`))
	if err != nil {
		t.Fatalf("handleSetLifecycle: %v", err)
	}
	result = requireResourceSuccess(t, resp)
	configurationResult, _ := result["configuration"].(map[string]interface{})
	rulesResult, _ := configurationResult["Rules"].([]interface{})
	if len(rulesResult) != 1 {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestHandleSetLifecycleErrors(t *testing.T) {
	setupS3Env(t)
	newFakeCLI(t, "mc")
	for _, payload := range []string{`{`, `{}`} {
		resp, err := handleSetLifecycle(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleSetLifecycle: %v", err)
		}
		requireResourceError(t, resp)
	}

	newFakeCLI(t, "mc").option("EXIT", "1")
	resp, err := handleSetLifecycle(context.Background(), resourceRequest(`{"bucket":"bucket1","rules":[]}`))
	if err != nil {
		t.Fatalf("handleSetLifecycle: %v", err)
	}
	requireResourceError(t, resp)
}

func TestHandleSetCORS(t *testing.T) {
	setupS3Env(t)
	t.Setenv("TMPDIR", t.TempDir())
	fake := newFakeCLI(t, "mc")
	resp, err := handleSetCORS(context.Background(), resourceRequest(`{"bucket":"bucket1","configuration":{"CORSRules":[{"AllowedOrigins":["*"]}]}}`))
	if err != nil {
		t.Fatalf("handleSetCORS: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["bucket"] != "bucket1" {
		t.Fatalf("unexpected result: %#v", result)
	}
	calls := fake.calls()
	if len(calls) != 1 || !strings.HasPrefix(calls[0], "mc cors set myminio/bucket1 /") {
		t.Fatalf("unexpected calls: %v", calls)
	}
}

func TestHandleSetCORSErrors(t *testing.T) {
	setupS3Env(t)
	newFakeCLI(t, "mc")
	for _, payload := range []string{`{`, `{"bucket":"bucket1"}`, `{"configuration":{"CORSRules":[]}}`} {
		resp, err := handleSetCORS(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleSetCORS: %v", err)
		}
		requireResourceError(t, resp)
	}

	newFakeCLI(t, "mc").option("EXIT", "1")
	resp, err := handleSetCORS(context.Background(), resourceRequest(`{"bucket":"bucket1","configuration":{"CORSRules":[]}}`))
	if err != nil {
		t.Fatalf("handleSetCORS: %v", err)
	}
	requireResourceError(t, resp)
}

func TestHandleSetEncryption(t *testing.T) {
	setupS3Env(t)
	fake := newFakeCLI(t, "mc")
	resp, err := handleSetEncryption(context.Background(), resourceRequest(`{"bucket":"bucket1"}`))
	if err != nil {
		t.Fatalf("handleSetEncryption: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["bucket"] != "bucket1" || result["enabled"] != true {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "mc encrypt set sse-s3 myminio/bucket1")

	fake = newFakeCLI(t, "mc")
	resp, err = handleSetEncryption(context.Background(), resourceRequest(`{"bucket":"bucket1","mode":"SSE-KMS","key":"arn:key"}`))
	if err != nil {
		t.Fatalf("handleSetEncryption: %v", err)
	}
	result = requireResourceSuccess(t, resp)
	if result["mode"] != "SSE-KMS" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "mc encrypt set sse-kms arn:key myminio/bucket1")

	fake = newFakeCLI(t, "mc")
	resp, err = handleSetEncryption(context.Background(), resourceRequest(`{"bucket":"bucket1","enabled":false}`))
	if err != nil {
		t.Fatalf("handleSetEncryption: %v", err)
	}
	result = requireResourceSuccess(t, resp)
	if result["enabled"] != false {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "mc encrypt clear myminio/bucket1")
}

func TestHandleSetEncryptionErrors(t *testing.T) {
	setupS3Env(t)
	newFakeCLI(t, "mc")
	for _, payload := range []string{`{`, `{}`} {
		resp, err := handleSetEncryption(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleSetEncryption: %v", err)
		}
		requireResourceError(t, resp)
	}

	newFakeCLI(t, "mc").option("EXIT", "1")
	resp, err := handleSetEncryption(context.Background(), resourceRequest(`{"bucket":"bucket1"}`))
	if err != nil {
		t.Fatalf("handleSetEncryption: %v", err)
	}
	requireResourceError(t, resp)
}
