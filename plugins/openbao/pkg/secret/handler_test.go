package secret

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/horizon/orion/sdk/go/plugin"
)

type recordedRequest struct {
	method      string
	path        string
	token       string
	namespace   string
	contentType string
	body        string
}

func configureOpenBao(t *testing.T, address string) {
	t.Helper()
	t.Setenv("ORION_OPENBAO_ADDR", address)
	t.Setenv("ORION_OPENBAO_TOKEN", "test-token")
	t.Setenv("ORION_OPENBAO_MOUNT", "")
	t.Setenv("ORION_OPENBAO_NAMESPACE", "")
	t.Setenv("ORION_OPENBAO_TLS_SKIP_VERIFY", "")
}

func newOpenBaoServer(t *testing.T, status int, response string) (*httptest.Server, *recordedRequest) {
	t.Helper()
	recorded := &recordedRequest{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		recorded.method = r.Method
		recorded.path = r.URL.RequestURI()
		recorded.token = r.Header.Get("X-Vault-Token")
		recorded.namespace = r.Header.Get("X-Vault-Namespace")
		recorded.contentType = r.Header.Get("Content-Type")
		recorded.body = string(body)
		w.WriteHeader(status)
		if response != "" {
			if _, err := w.Write([]byte(response)); err != nil {
				t.Errorf("write response: %v", err)
			}
		}
	}))
	t.Cleanup(server.Close)
	return server, recorded
}

func decodeSecret(t *testing.T, resp *plugin.ResourceResponse) Secret {
	t.Helper()
	if !resp.Success || resp.Error != nil {
		t.Fatalf("expected success, got error %+v", resp.Error)
	}
	var secret Secret
	if err := json.Unmarshal(resp.Result, &secret); err != nil {
		t.Fatalf("decode secret %q: %v", string(resp.Result), err)
	}
	return secret
}

func requireFailure(t *testing.T, resp *plugin.ResourceResponse, code string) string {
	t.Helper()
	if resp.Success || resp.Error == nil {
		t.Fatalf("expected failure %s, got success=%v", code, resp.Success)
	}
	if resp.Error.Code != code {
		t.Fatalf("error code = %q, want %q (%s)", resp.Error.Code, code, resp.Error.Message)
	}
	return resp.Error.Message
}

func resourceRequest(payload string) *plugin.ResourceRequest {
	return &plugin.ResourceRequest{Payload: []byte(payload)}
}

func TestNewClientRequiresAddress(t *testing.T) {
	t.Setenv("ORION_OPENBAO_ADDR", "")
	t.Setenv("ORION_OPENBAO_TOKEN", "token")

	_, err := newClient()
	if err == nil || !strings.Contains(err.Error(), "ORION_OPENBAO_ADDR is required") {
		t.Fatalf("error = %v, want missing address", err)
	}
}

func TestNewClientRequiresToken(t *testing.T) {
	t.Setenv("ORION_OPENBAO_ADDR", "http://127.0.0.1:8200")
	t.Setenv("ORION_OPENBAO_TOKEN", "")

	_, err := newClient()
	if err == nil || !strings.Contains(err.Error(), "ORION_OPENBAO_TOKEN is required") {
		t.Fatalf("error = %v, want missing token", err)
	}
}

func TestNewClientDefaults(t *testing.T) {
	t.Setenv("ORION_OPENBAO_ADDR", "http://127.0.0.1:8200/")
	t.Setenv("ORION_OPENBAO_TOKEN", "token")
	t.Setenv("ORION_OPENBAO_MOUNT", "")
	t.Setenv("ORION_OPENBAO_TLS_SKIP_VERIFY", "")

	client, err := newClient()
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	if client.baseURL != "http://127.0.0.1:8200" {
		t.Fatalf("baseURL = %q, want trimmed address", client.baseURL)
	}
	if client.mount != "secret" {
		t.Fatalf("mount = %q, want secret", client.mount)
	}
}

func TestNewClientCustomMountAndTLS(t *testing.T) {
	t.Setenv("ORION_OPENBAO_ADDR", "https://bao.local:8200")
	t.Setenv("ORION_OPENBAO_TOKEN", "token")
	t.Setenv("ORION_OPENBAO_MOUNT", "/kv/")
	t.Setenv("ORION_OPENBAO_TLS_SKIP_VERIFY", "true")

	client, err := newClient()
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	if client.mount != "kv" {
		t.Fatalf("mount = %q, want kv", client.mount)
	}
	if client.client.Transport == nil {
		t.Fatal("transport not configured")
	}
	transport, ok := client.client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport type = %T, want *http.Transport", client.client.Transport)
	}
	if transport.TLSClientConfig == nil || !transport.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("TLS skip verify was not applied to the transport")
	}
}

func TestCreate(t *testing.T) {
	server, recorded := newOpenBaoServer(t, http.StatusOK, `{"data":{"metadata":{"version":1,"created_time":"2026-12-16T10:00:00Z","updated_time":"2026-12-16T10:01:00Z"}}}`)
	configureOpenBao(t, server.URL)

	resp, err := Create(context.Background(), resourceRequest(`{"name":"team/app","value":"s3cret","metadata":{"owner":"ops"}}`))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	secret := decodeSecret(t, resp)
	if secret.ID != "team/app" || secret.Name != "team/app" || secret.Value != "s3cret" {
		t.Fatalf("unexpected secret: %+v", secret)
	}
	if secret.Metadata["owner"] != "ops" {
		t.Fatalf("metadata = %v, want owner=ops", secret.Metadata)
	}
	if secret.CreatedAt != "2026-12-16T10:00:00Z" || secret.UpdatedAt != "2026-12-16T10:01:00Z" {
		t.Fatalf("timestamps = %q/%q", secret.CreatedAt, secret.UpdatedAt)
	}
	if recorded.method != http.MethodPost || recorded.path != "/v1/secret/data/team/app" {
		t.Fatalf("request = %s %s, want POST data path", recorded.method, recorded.path)
	}
	if recorded.token != "test-token" || recorded.contentType != "application/json" {
		t.Fatalf("headers = token %q content-type %q", recorded.token, recorded.contentType)
	}
	var body struct {
		Data map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal([]byte(recorded.body), &body); err != nil {
		t.Fatalf("decode request body %q: %v", recorded.body, err)
	}
	if body.Data["value"] != "s3cret" {
		t.Fatalf("request body = %v, want value s3cret", body.Data)
	}
}

func TestCreateWithoutMetadata(t *testing.T) {
	server, recorded := newOpenBaoServer(t, http.StatusOK, `{"data":{"metadata":{"version":1}}}`)
	configureOpenBao(t, server.URL)

	resp, _ := Create(context.Background(), resourceRequest(`{"name":"plain","value":"v"}`))
	secret := decodeSecret(t, resp)
	if secret.Value != "v" || len(secret.Metadata) != 0 {
		t.Fatalf("unexpected secret: %+v", secret)
	}
	if strings.Contains(recorded.body, "metadata") {
		t.Fatalf("request body = %q, want no metadata key", recorded.body)
	}
}

func TestCreateAcceptsEmptyResponseBody(t *testing.T) {
	server, _ := newOpenBaoServer(t, http.StatusNoContent, "")
	configureOpenBao(t, server.URL)

	resp, _ := Create(context.Background(), resourceRequest(`{"name":"empty","value":"v"}`))
	secret := decodeSecret(t, resp)
	if secret.ID != "empty" || secret.Value != "v" || secret.CreatedAt != "" {
		t.Fatalf("unexpected secret: %+v", secret)
	}
}

func TestCreateUsesCustomMount(t *testing.T) {
	server, recorded := newOpenBaoServer(t, http.StatusOK, `{}`)
	configureOpenBao(t, server.URL)
	t.Setenv("ORION_OPENBAO_MOUNT", "kv")

	if resp, _ := Create(context.Background(), resourceRequest(`{"name":"nested/app","value":"v"}`)); !resp.Success {
		t.Fatalf("create failed: %+v", resp.Error)
	}
	if recorded.path != "/v1/kv/data/nested/app" {
		t.Fatalf("path = %q, want custom mount", recorded.path)
	}
}

func TestCreateErrors(t *testing.T) {
	server, _ := newOpenBaoServer(t, http.StatusForbidden, "permission denied")
	configureOpenBao(t, server.URL)

	resp, _ := Create(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = Create(context.Background(), resourceRequest(`{"value":"v"}`))
	if message := requireFailure(t, resp, "INVALID_INPUT"); !strings.Contains(message, "name is required") {
		t.Fatalf("message = %q, want name is required", message)
	}

	resp, _ = Create(context.Background(), resourceRequest(`{"name":"../escape","value":"v"}`))
	if message := requireFailure(t, resp, "INVALID_INPUT"); !strings.Contains(message, "invalid secret name") {
		t.Fatalf("message = %q, want invalid name", message)
	}

	resp, _ = Create(context.Background(), resourceRequest(`{"name":"team/app","value":"v"}`))
	if message := requireFailure(t, resp, "OPENBAO_WRITE_FAILED"); !strings.Contains(message, "status 403: permission denied") {
		t.Fatalf("message = %q, want status detail", message)
	}

	t.Setenv("ORION_OPENBAO_ADDR", "")
	resp, _ = Create(context.Background(), resourceRequest(`{"name":"team/app","value":"v"}`))
	requireFailure(t, resp, "OPENBAO_CONFIG_ERROR")
}

func TestRead(t *testing.T) {
	server, recorded := newOpenBaoServer(t, http.StatusOK, `{"data":{"data":{"value":"s3cret"},"metadata":{"version":3,"created_time":"c1","updated_time":"u1"}}}`)
	configureOpenBao(t, server.URL)

	resp, err := Read(context.Background(), resourceRequest(`{"id":"team/app","version":2}`))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	secret := decodeSecret(t, resp)
	if secret.ID != "team/app" || secret.Value != "s3cret" || secret.CreatedAt != "c1" || secret.UpdatedAt != "u1" {
		t.Fatalf("unexpected secret: %+v", secret)
	}
	if recorded.method != http.MethodGet || recorded.path != "/v1/secret/data/team/app?version=2" {
		t.Fatalf("request = %s %s, want GET with version", recorded.method, recorded.path)
	}
	if recorded.contentType != "" {
		t.Fatalf("content-type = %q, want none for bodyless request", recorded.contentType)
	}
}

func TestReadWithoutVersion(t *testing.T) {
	server, recorded := newOpenBaoServer(t, http.StatusOK, `{"data":{"data":{"value":"v"}}}`)
	configureOpenBao(t, server.URL)

	resp, _ := Read(context.Background(), resourceRequest(`{"id":"app"}`))
	if secret := decodeSecret(t, resp); secret.Value != "v" {
		t.Fatalf("unexpected secret: %+v", secret)
	}
	if recorded.path != "/v1/secret/data/app" {
		t.Fatalf("path = %q, want no version query", recorded.path)
	}
}

func TestReadErrors(t *testing.T) {
	server, _ := newOpenBaoServer(t, http.StatusInternalServerError, "boom")
	configureOpenBao(t, server.URL)

	resp, _ := Read(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = Read(context.Background(), resourceRequest(`{"id":"../escape"}`))
	if message := requireFailure(t, resp, "INVALID_INPUT"); !strings.Contains(message, "invalid secret name") {
		t.Fatalf("message = %q, want invalid name", message)
	}

	resp, _ = Read(context.Background(), resourceRequest(`{"id":"app"}`))
	if message := requireFailure(t, resp, "OPENBAO_READ_FAILED"); !strings.Contains(message, "status 500: boom") {
		t.Fatalf("message = %q, want status detail", message)
	}

	t.Setenv("ORION_OPENBAO_ADDR", "")
	resp, _ = Read(context.Background(), resourceRequest(`{"id":"app"}`))
	requireFailure(t, resp, "OPENBAO_CONFIG_ERROR")
}

func TestReadDecodeError(t *testing.T) {
	server, _ := newOpenBaoServer(t, http.StatusOK, "not-json")
	configureOpenBao(t, server.URL)

	resp, _ := Read(context.Background(), resourceRequest(`{"id":"app"}`))
	if message := requireFailure(t, resp, "OPENBAO_READ_FAILED"); !strings.Contains(message, "decode OpenBao response") {
		t.Fatalf("message = %q, want decode error", message)
	}
}

func TestUpdate(t *testing.T) {
	server, recorded := newOpenBaoServer(t, http.StatusOK, `{"data":{"metadata":{"version":2}}}`)
	configureOpenBao(t, server.URL)

	resp, err := Update(context.Background(), resourceRequest(`{"id":"team/app","value":"new","metadata":{"owner":"ops"}}`))
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	secret := decodeSecret(t, resp)
	if secret.ID != "team/app" || secret.Value != "new" {
		t.Fatalf("unexpected secret: %+v", secret)
	}
	if recorded.method != http.MethodPost || recorded.path != "/v1/secret/data/team/app" {
		t.Fatalf("request = %s %s, want POST data path", recorded.method, recorded.path)
	}
}

func TestUpdateErrors(t *testing.T) {
	server, _ := newOpenBaoServer(t, http.StatusBadGateway, "unavailable")
	configureOpenBao(t, server.URL)

	resp, _ := Update(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = Update(context.Background(), resourceRequest(`{"id":"../escape","value":"v"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = Update(context.Background(), resourceRequest(`{"id":"team/app","value":"v"}`))
	if message := requireFailure(t, resp, "OPENBAO_WRITE_FAILED"); !strings.Contains(message, "status 502") {
		t.Fatalf("message = %q, want status detail", message)
	}
}

func TestDelete(t *testing.T) {
	server, recorded := newOpenBaoServer(t, http.StatusNoContent, "")
	configureOpenBao(t, server.URL)
	t.Setenv("ORION_OPENBAO_NAMESPACE", "team-ns")

	resp, err := Delete(context.Background(), resourceRequest(`{"id":"team/app"}`))
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if !resp.Success || resp.Result == nil {
		t.Fatalf("unexpected response: %+v", resp)
	}
	var result map[string]string
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if result["status"] != "deleted" || result["id"] != "team/app" {
		t.Fatalf("unexpected result: %v", result)
	}
	if recorded.method != http.MethodDelete || recorded.path != "/v1/secret/metadata/team/app" {
		t.Fatalf("request = %s %s, want DELETE metadata path", recorded.method, recorded.path)
	}
	if recorded.namespace != "team-ns" {
		t.Fatalf("namespace header = %q, want team-ns", recorded.namespace)
	}
}

func TestDeleteErrors(t *testing.T) {
	server, _ := newOpenBaoServer(t, http.StatusForbidden, "denied")
	configureOpenBao(t, server.URL)

	resp, _ := Delete(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = Delete(context.Background(), resourceRequest(`{"id":"../escape"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = Delete(context.Background(), resourceRequest(`{"id":"team/app"}`))
	if message := requireFailure(t, resp, "OPENBAO_DELETE_FAILED"); !strings.Contains(message, "status 403: denied") {
		t.Fatalf("message = %q, want status detail", message)
	}

	t.Setenv("ORION_OPENBAO_ADDR", "")
	resp, _ = Delete(context.Background(), resourceRequest(`{"id":"team/app"}`))
	requireFailure(t, resp, "OPENBAO_CONFIG_ERROR")
}

func TestDeleteWithoutID(t *testing.T) {
	server, recorded := newOpenBaoServer(t, http.StatusNoContent, "")
	configureOpenBao(t, server.URL)

	resp, _ := Delete(context.Background(), resourceRequest(`{}`))
	if !resp.Success {
		t.Fatalf("delete root failed: %+v", resp.Error)
	}
	if recorded.path != "/v1/secret/metadata" {
		t.Fatalf("path = %q, want mount metadata root", recorded.path)
	}
}

func TestList(t *testing.T) {
	server, recorded := newOpenBaoServer(t, http.StatusOK, `{"data":{"keys":["app","db"]}}`)
	configureOpenBao(t, server.URL)

	resp, err := List(context.Background(), resourceRequest(`{"path":"team"}`))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if !resp.Success {
		t.Fatalf("list failed: %+v", resp.Error)
	}
	var secrets []Secret
	if err := json.Unmarshal(resp.Result, &secrets); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if len(secrets) != 2 || secrets[0].ID != "team/app" || secrets[1].Name != "team/db" {
		t.Fatalf("unexpected secrets: %+v", secrets)
	}
	if recorded.method != http.MethodGet || recorded.path != "/v1/secret/metadata/team?list=true" {
		t.Fatalf("request = %s %s, want list metadata path", recorded.method, recorded.path)
	}
}

func TestListRoot(t *testing.T) {
	server, recorded := newOpenBaoServer(t, http.StatusOK, `{"data":{"keys":["a"]}}`)
	configureOpenBao(t, server.URL)

	resp, _ := List(context.Background(), &plugin.ResourceRequest{})
	var secrets []Secret
	if err := json.Unmarshal(resp.Result, &secrets); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if len(secrets) != 1 || secrets[0].ID != "a" {
		t.Fatalf("unexpected secrets: %+v", secrets)
	}
	if recorded.path != "/v1/secret/metadata?list=true" {
		t.Fatalf("path = %q, want metadata root", recorded.path)
	}
}

func TestListErrors(t *testing.T) {
	server, _ := newOpenBaoServer(t, http.StatusForbidden, "denied")
	configureOpenBao(t, server.URL)

	resp, _ := List(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = List(context.Background(), resourceRequest(`{"path":"a/../b"}`))
	requireFailure(t, resp, "INVALID_INPUT")

	resp, _ = List(context.Background(), resourceRequest(`{"path":"team"}`))
	if message := requireFailure(t, resp, "OPENBAO_LIST_FAILED"); !strings.Contains(message, "status 403: denied") {
		t.Fatalf("message = %q, want status detail", message)
	}

	t.Setenv("ORION_OPENBAO_ADDR", "")
	resp, _ = List(context.Background(), &plugin.ResourceRequest{})
	requireFailure(t, resp, "OPENBAO_CONFIG_ERROR")
}

func TestNormalizeName(t *testing.T) {
	valid := []struct {
		input string
		want  string
	}{
		{"app", "app"},
		{"/app/", "app"},
		{"team/app", "team/app"},
		{"team//", "team"},
		{"a b", "a b"},
	}
	for _, tc := range valid {
		got, err := normalizeName(tc.input)
		if err != nil || got != tc.want {
			t.Fatalf("normalizeName(%q) = %q/%v, want %q", tc.input, got, err, tc.want)
		}
	}

	for _, input := range []string{"", "/", ".", "..", "a?b", "a#b", "team//app", "team/../app", "team/./app"} {
		if got, err := normalizeName(input); err == nil {
			t.Fatalf("normalizeName(%q) = %q, want error", input, got)
		}
	}
}

func TestEscapedPath(t *testing.T) {
	if got := escapedPath("team/my app/v1"); got != "team/my%20app/v1" {
		t.Fatalf("escapedPath = %q, want per-segment escaping", got)
	}
	if got := escapedPath("plain"); got != "plain" {
		t.Fatalf("escapedPath = %q, want plain", got)
	}
}

func TestPaths(t *testing.T) {
	client := &baoClient{mount: "secret"}
	path, err := client.dataPath("team/app")
	if err != nil || path != "/v1/secret/data/team/app" {
		t.Fatalf("dataPath = %q/%v", path, err)
	}
	if _, err := client.dataPath("."); err == nil {
		t.Fatal("dataPath accepted an invalid name")
	}

	metadata, err := client.metadataPath("team/app")
	if err != nil || metadata != "/v1/secret/metadata/team/app" {
		t.Fatalf("metadataPath = %q/%v", metadata, err)
	}
	root, err := client.metadataPath("/")
	if err != nil || root != "/v1/secret/metadata" {
		t.Fatalf("metadataPath root = %q/%v", root, err)
	}
	if _, err := client.metadataPath(".."); err == nil {
		t.Fatal("metadataPath accepted an invalid name")
	}
}

func TestDoMarshalError(t *testing.T) {
	client := &baoClient{baseURL: "http://127.0.0.1:1", token: "t", mount: "secret", client: http.DefaultClient}

	err := client.do(context.Background(), http.MethodPost, "/v1/secret/data/app", make(chan int), nil)
	if err == nil {
		t.Fatal("expected marshal error for unsupported payload")
	}
}

func TestDoRequestError(t *testing.T) {
	client := &baoClient{baseURL: "://bad", token: "t", mount: "secret", client: http.DefaultClient}

	err := client.do(context.Background(), http.MethodGet, "/v1/secret/data/app", nil, nil)
	if err == nil {
		t.Fatal("expected request construction error for malformed base URL")
	}
}

func TestDoTransportError(t *testing.T) {
	client := &baoClient{baseURL: "http://127.0.0.1:1", token: "t", mount: "secret", client: http.DefaultClient}

	err := client.do(context.Background(), http.MethodGet, "/v1/secret/data/app", nil, nil)
	if err == nil {
		t.Fatal("expected transport error for closed port")
	}
}

func TestSecretFromKV(t *testing.T) {
	metadata := kvMetadata{Version: 1, CreatedTime: "c1", UpdatedTime: "u1"}

	nested := secretFromKV("app", map[string]interface{}{
		"value":    "v",
		"metadata": map[string]interface{}{"owner": "ops", "count": 1},
	}, metadata)
	if nested.Value != "v" || nested.Metadata["owner"] != "ops" {
		t.Fatalf("unexpected secret: %+v", nested)
	}
	if _, ok := nested.Metadata["count"]; ok {
		t.Fatalf("non-string metadata leaked into result: %+v", nested.Metadata)
	}
	if nested.CreatedAt != "c1" || nested.UpdatedAt != "u1" {
		t.Fatalf("timestamps = %q/%q", nested.CreatedAt, nested.UpdatedAt)
	}

	typed := secretFromKV("app", map[string]interface{}{
		"metadata": map[string]string{"owner": "ops"},
	}, kvMetadata{})
	if typed.Metadata["owner"] != "ops" {
		t.Fatalf("typed metadata not mapped: %+v", typed.Metadata)
	}

	empty := secretFromKV("app", map[string]interface{}{}, kvMetadata{})
	if empty.Value != "" || len(empty.Metadata) != 0 {
		t.Fatalf("empty secret = %+v", empty)
	}
}

func TestResponseHelpers(t *testing.T) {
	resp := success(map[string]string{"a": "b"})
	if !resp.Success || resp.Error != nil || string(resp.Result) != `{"a":"b"}` {
		t.Fatalf("success = %+v", resp)
	}

	failed := failure("CODE", fmt.Errorf("boom"))
	if failed.Success || failed.Error == nil || failed.Error.Code != "CODE" || failed.Error.Message != "boom" {
		t.Fatalf("failure = %+v", failed)
	}

	if got := string(marshal(map[string]int{"n": 1})); got != `{"n":1}` {
		t.Fatalf("marshal = %s", got)
	}
}
