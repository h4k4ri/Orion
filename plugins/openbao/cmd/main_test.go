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

const fakeBaoScript = `#!/bin/sh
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
if [ -n "$ORION_TEST_STDOUT" ]; then printf '%s' "$ORION_TEST_STDOUT"; fi
exit 0
`

func installFakeBao(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bao"), []byte(fakeBaoScript), 0o750); err != nil {
		t.Fatalf("write fake bao: %v", err)
	}
	t.Setenv("ORION_TEST_CMD_LOG", filepath.Join(dir, "commands.log"))
	t.Setenv("ORION_TEST_STDIN_LOG", filepath.Join(dir, "stdin.log"))
	t.Setenv("ORION_TEST_STDOUT", "")
	t.Setenv("ORION_TEST_STDERR", "")
	t.Setenv("ORION_TEST_FAIL_CMDS", "")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

func resetBaoState(t *testing.T) {
	t.Helper()
	for _, path := range []string{os.Getenv("ORION_TEST_CMD_LOG"), os.Getenv("ORION_TEST_STDIN_LOG")} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("reset %s: %v", path, err)
		}
	}
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		t.Fatalf("read %s: %v", path, err)
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func requireCall(t *testing.T, want string) {
	t.Helper()
	calls := readLines(t, os.Getenv("ORION_TEST_CMD_LOG"))
	for _, call := range calls {
		if call == want {
			return
		}
	}
	t.Fatalf("missing command %q in %v", want, calls)
}

func requireStdin(t *testing.T, want string) {
	t.Helper()
	data, err := os.ReadFile(os.Getenv("ORION_TEST_STDIN_LOG"))
	if err != nil {
		t.Fatalf("read stdin log: %v", err)
	}
	if string(data) != want {
		t.Fatalf("stdin = %q, want %q", string(data), want)
	}
}

func resourceRequest(payload string) *plugin.ResourceRequest {
	return &plugin.ResourceRequest{Payload: []byte(payload)}
}

func requireSuccess(t *testing.T, resp *plugin.ResourceResponse) map[string]interface{} {
	t.Helper()
	if !resp.Success || resp.Error != nil {
		t.Fatalf("expected success, got error %+v", resp.Error)
	}
	if resp.Result == nil {
		return nil
	}
	var result map[string]interface{}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode result %q: %v", string(resp.Result), err)
	}
	return result
}

func requireFailure(t *testing.T, resp *plugin.ResourceResponse, message string) {
	t.Helper()
	if resp.Success || resp.Error == nil {
		t.Fatalf("expected failure, got success=%v", resp.Success)
	}
	if resp.Error.Code != "OPENBAO_ERROR" {
		t.Fatalf("error code = %q, want OPENBAO_ERROR", resp.Error.Code)
	}
	if !strings.Contains(resp.Error.Message, message) {
		t.Fatalf("error message = %q, want it to contain %q", resp.Error.Message, message)
	}
}

func TestHandleSecretCreate(t *testing.T) {
	installFakeBao(t)

	resp, err := handleSecretCreate(context.Background(), resourceRequest(`{"path":"team/app","secret":{"user":"u","pass":"p"}}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	result := requireSuccess(t, resp)
	if result["path"] != "secret/team/app" || result["status"] != "created" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "bao write -f team/app")
	requireStdin(t, `{"pass":"p","user":"u"}`)
}

func TestHandleSecretCreateErrors(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleSecretCreate(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")

	resp, _ = handleSecretCreate(context.Background(), resourceRequest(`{"secret":{"a":"b"}}`))
	requireFailure(t, resp, "path is required")

	resp, _ = handleSecretCreate(context.Background(), resourceRequest(`{"path":"team/app"}`))
	requireFailure(t, resp, "secret is required")

	t.Setenv("ORION_TEST_FAIL_CMDS", "bao")
	t.Setenv("ORION_TEST_STDERR", "sealed")
	resp, _ = handleSecretCreate(context.Background(), resourceRequest(`{"path":"team/app","secret":{"a":"b"}}`))
	requireFailure(t, resp, "bao write failed")
}

func TestHandleSecretRead(t *testing.T) {
	installFakeBao(t)
	t.Setenv("ORION_TEST_STDOUT", `{"user":"u","pass":"p"}`)

	resp, err := handleSecretRead(context.Background(), resourceRequest(`{"path":"team/app"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	result := requireSuccess(t, resp)
	if result["path"] != "secret/team/app" {
		t.Fatalf("path = %v, want secret/team/app", result["path"])
	}
	secret, ok := result["secret"].(map[string]interface{})
	if !ok || secret["user"] != "u" || secret["pass"] != "p" {
		t.Fatalf("secret = %v, want decoded payload", result["secret"])
	}
	requireCall(t, "bao read -field=data -format=json secret/team/app")
}

func TestHandleSecretReadPrefixedPath(t *testing.T) {
	installFakeBao(t)
	t.Setenv("ORION_TEST_STDOUT", `{"user":"u"}`)

	resp, _ := handleSecretRead(context.Background(), resourceRequest(`{"path":"secret/team/app"}`))
	result := requireSuccess(t, resp)
	if result["path"] != "secret/team/app" {
		t.Fatalf("path = %v, want original path", result["path"])
	}
	requireCall(t, "bao read -field=data -format=json secret/team/app")
}

func TestHandleSecretReadNonJSONResponse(t *testing.T) {
	installFakeBao(t)
	t.Setenv("ORION_TEST_STDOUT", "raw output")

	resp, _ := handleSecretRead(context.Background(), resourceRequest(`{"path":"app"}`))
	result := requireSuccess(t, resp)
	secret, ok := result["secret"].(map[string]interface{})
	if !ok || secret["data"] != "raw output" {
		t.Fatalf("secret = %v, want raw output fallback", result["secret"])
	}
}

func TestHandleSecretReadErrors(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleSecretRead(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")

	resp, _ = handleSecretRead(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "path is required")

	t.Setenv("ORION_TEST_FAIL_CMDS", "bao")
	resp, _ = handleSecretRead(context.Background(), resourceRequest(`{"path":"app"}`))
	requireFailure(t, resp, "bao read failed")
}

func TestHandleSecretUpdate(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleSecretUpdate(context.Background(), resourceRequest(`{"path":"team/app","secret":{"user":"u"}}`))
	result := requireSuccess(t, resp)
	if result["path"] != "team/app" || result["status"] != "updated" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "bao write team/app")
	requireStdin(t, `{"user":"u"}`)
}

func TestHandleSecretUpdateWithoutSecret(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleSecretUpdate(context.Background(), resourceRequest(`{"path":"team/app"}`))
	requireSuccess(t, resp)
	requireStdin(t, "null")
}

func TestHandleSecretUpdateErrors(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleSecretUpdate(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")

	resp, _ = handleSecretUpdate(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "path is required")

	t.Setenv("ORION_TEST_FAIL_CMDS", "bao")
	resp, _ = handleSecretUpdate(context.Background(), resourceRequest(`{"path":"team/app","secret":{"a":"b"}}`))
	requireFailure(t, resp, "bao write failed")
}

func TestHandleSecretDelete(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleSecretDelete(context.Background(), resourceRequest(`{"path":"team/app"}`))
	if !resp.Success || resp.Result != nil {
		t.Fatalf("unexpected response: %+v", resp)
	}
	requireCall(t, "bao delete team/app")
}

func TestHandleSecretDeleteErrors(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleSecretDelete(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")

	resp, _ = handleSecretDelete(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "path is required")

	t.Setenv("ORION_TEST_FAIL_CMDS", "bao")
	t.Setenv("ORION_TEST_STDERR", "denied")
	resp, _ = handleSecretDelete(context.Background(), resourceRequest(`{"path":"team/app"}`))
	requireFailure(t, resp, "bao delete failed")
}

func TestHandleSecretList(t *testing.T) {
	installFakeBao(t)
	t.Setenv("ORION_TEST_STDOUT", `["app","db"]`)

	resp, _ := handleSecretList(context.Background(), resourceRequest(`{"path":"team"}`))
	result := requireSuccess(t, resp)
	keys, ok := result["keys"].([]interface{})
	if !ok || len(keys) != 2 || keys[0] != "app" || keys[1] != "db" {
		t.Fatalf("keys = %v, want decoded list", result["keys"])
	}
	if result["path"] != "team" {
		t.Fatalf("path = %v, want team", result["path"])
	}
	requireCall(t, "bao list -format=json team")
}

func TestHandleSecretListDefaultsPath(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleSecretList(context.Background(), resourceRequest(`{}`))
	result := requireSuccess(t, resp)
	if result["path"] != "secret/" {
		t.Fatalf("path = %v, want secret/", result["path"])
	}
	requireCall(t, "bao list -format=json secret/")
}

func TestHandleSecretListNonJSONResponse(t *testing.T) {
	installFakeBao(t)
	t.Setenv("ORION_TEST_STDOUT", "team/app\nteam/db\n")

	resp, _ := handleSecretList(context.Background(), resourceRequest(`{"path":"team"}`))
	result := requireSuccess(t, resp)
	keys, ok := result["keys"].([]interface{})
	if !ok || len(keys) != 2 || keys[1] != "team/db" {
		t.Fatalf("keys = %v, want lines fallback", result["keys"])
	}
}

func TestHandleSecretListErrors(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleSecretList(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")

	t.Setenv("ORION_TEST_FAIL_CMDS", "bao")
	resp, _ = handleSecretList(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "bao list failed")
}

func TestErrorResponseAndMarshal(t *testing.T) {
	resp := errorResponse(errors.New("boom"))
	if resp.Success || resp.Error == nil || resp.Error.Code != "OPENBAO_ERROR" || resp.Error.Message != "boom" {
		t.Fatalf("errorResponse = %+v", resp)
	}

	if got := string(marshal(map[string]string{"a": "b"})); got != `{"a":"b"}` {
		t.Fatalf("marshal = %s", got)
	}
}
