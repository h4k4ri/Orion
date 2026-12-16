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
if [ -n "$ORION_TEST_ENV_LOG" ]; then
  printf 'env %s %s\n' "$BAO_ADDR" "$BAO_TOKEN" >> "$ORION_TEST_ENV_LOG"
fi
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
	t.Setenv("ORION_TEST_ENV_LOG", filepath.Join(dir, "env.log"))
	t.Setenv("ORION_TEST_STDOUT", "")
	t.Setenv("ORION_TEST_STDERR", "")
	t.Setenv("ORION_TEST_FAIL_CMDS", "")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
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

func requireEnv(t *testing.T, want string) {
	t.Helper()
	lines := readLines(t, os.Getenv("ORION_TEST_ENV_LOG"))
	if len(lines) == 0 {
		t.Fatal("no command captured the OpenBao environment")
	}
	if lines[0] != want {
		t.Fatalf("env = %q, want %q", lines[0], want)
	}
}

func failBao(t *testing.T, stderr string) {
	t.Helper()
	t.Setenv("ORION_TEST_FAIL_CMDS", "bao")
	t.Setenv("ORION_TEST_STDERR", stderr)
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
	if resp.Error.Code != "OPENBAO_KEYS_ERROR" {
		t.Fatalf("error code = %q, want OPENBAO_KEYS_ERROR", resp.Error.Code)
	}
	if !strings.Contains(resp.Error.Message, message) {
		t.Fatalf("error message = %q, want it to contain %q", resp.Error.Message, message)
	}
}

func TestHandleKeyGenerate(t *testing.T) {
	installFakeBao(t)
	t.Setenv("BAO_ADDR", "https://inherited:8200")
	t.Setenv("BAO_TOKEN", "")

	resp, err := handleKeyGenerate(context.Background(), resourceRequest(`{"name":"app","type":"rsa-2048","bits":4096}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	result := requireSuccess(t, resp)
	if result["id"] != "app-4096" || result["type"] != "rsa-2048" || result["bits"] != float64(4096) || result["status"] != "created" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "bao write transit/keys/app -f")
	requireEnv(t, "env https://inherited:8200 root")
}

func TestHandleKeyGenerateDefaults(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleKeyGenerate(context.Background(), resourceRequest(`{"name":"app"}`))
	result := requireSuccess(t, resp)
	if result["id"] != "app-256" || result["type"] != "aes256-gcm96" || result["algorithm"] != "aes256-gcm96" {
		t.Fatalf("unexpected result: %v", result)
	}
}

func TestHandleKeyGenerateUsesEnvironment(t *testing.T) {
	installFakeBao(t)
	t.Setenv("BAO_ADDR", "https://bao.internal:8200")
	t.Setenv("BAO_TOKEN", "s3cret")

	if resp, _ := handleKeyGenerate(context.Background(), resourceRequest(`{"name":"app"}`)); !resp.Success {
		t.Fatalf("generate failed: %+v", resp.Error)
	}
	requireEnv(t, "env https://bao.internal:8200 s3cret")
}

func TestHandleKeyGenerateErrors(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleKeyGenerate(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")

	resp, _ = handleKeyGenerate(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "name is required")

	failBao(t, "sealed")
	resp, _ = handleKeyGenerate(context.Background(), resourceRequest(`{"name":"app"}`))
	requireFailure(t, resp, "sealed")
}

func TestHandleKeyEncrypt(t *testing.T) {
	installFakeBao(t)
	t.Setenv("ORION_TEST_STDOUT", "vault:v1:ciphertext")

	resp, err := handleKeyEncrypt(context.Background(), resourceRequest(`{"key_name":"app","plaintext":"hello"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	result := requireSuccess(t, resp)
	if result["ciphertext"] != "vault:v1:ciphertext" || result["algorithm"] != "aes-gcm" || result["key_name"] != "app" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "bao write transit/encrypt/app")
	requireStdin(t, `{"plaintext": "hello"}`)
}

func TestHandleKeyEncryptErrors(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleKeyEncrypt(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")

	resp, _ = handleKeyEncrypt(context.Background(), resourceRequest(`{"key_name":"app"}`))
	requireFailure(t, resp, "key_name and plaintext are required")

	failBao(t, "key not found")
	resp, _ = handleKeyEncrypt(context.Background(), resourceRequest(`{"key_name":"app","plaintext":"x"}`))
	requireFailure(t, resp, "key not found")
}

func TestHandleKeyDecrypt(t *testing.T) {
	installFakeBao(t)
	t.Setenv("ORION_TEST_STDOUT", "hello")

	resp, _ := handleKeyDecrypt(context.Background(), resourceRequest(`{"key_name":"app","ciphertext":"vault:v1:x"}`))
	result := requireSuccess(t, resp)
	if result["plaintext"] != "hello" || result["key_name"] != "app" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "bao write transit/decrypt/app")
	requireStdin(t, `{"ciphertext": "vault:v1:x"}`)
}

func TestHandleKeyDecryptErrors(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleKeyDecrypt(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")

	resp, _ = handleKeyDecrypt(context.Background(), resourceRequest(`{"key_name":"app"}`))
	requireFailure(t, resp, "key_name and ciphertext are required")

	failBao(t, "invalid ciphertext")
	resp, _ = handleKeyDecrypt(context.Background(), resourceRequest(`{"key_name":"app","ciphertext":"x"}`))
	requireFailure(t, resp, "invalid ciphertext")
}

func TestHandleKeySign(t *testing.T) {
	installFakeBao(t)
	t.Setenv("ORION_TEST_STDOUT", "vault:v1:signature")

	resp, _ := handleKeySign(context.Background(), resourceRequest(`{"key_name":"app","hashed_data":"abc"}`))
	result := requireSuccess(t, resp)
	if result["signature"] != "vault:v1:signature" || result["algorithm"] != "sha2-256" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "bao write transit/sign/app")
	requireStdin(t, `{"input": "abc"}`)
}

func TestHandleKeySignCustomAlgorithm(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleKeySign(context.Background(), resourceRequest(`{"key_name":"app","hashed_data":"abc","algorithm":"sha2-512"}`))
	result := requireSuccess(t, resp)
	if result["algorithm"] != "sha2-512" {
		t.Fatalf("algorithm = %v, want sha2-512", result["algorithm"])
	}
}

func TestHandleKeySignErrors(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleKeySign(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")

	resp, _ = handleKeySign(context.Background(), resourceRequest(`{"key_name":"app"}`))
	requireFailure(t, resp, "key_name and hashed_data are required")

	failBao(t, "sign denied")
	resp, _ = handleKeySign(context.Background(), resourceRequest(`{"key_name":"app","hashed_data":"abc"}`))
	requireFailure(t, resp, "sign denied")
}

func TestHandleKeyVerify(t *testing.T) {
	installFakeBao(t)
	t.Setenv("ORION_TEST_STDOUT", "signature valid")

	resp, _ := handleKeyVerify(context.Background(), resourceRequest(`{"key_name":"app","hashed_data":"abc","signature":"sig","algorithm":"sha2-256"}`))
	result := requireSuccess(t, resp)
	if result["valid"] != true {
		t.Fatalf("valid = %v, want true", result["valid"])
	}
	requireCall(t, "bao write transit/verify/app")
	requireStdin(t, `{"input": "abc", "signature": "sig"}`)
}

func TestHandleKeyVerifyInvalidSignature(t *testing.T) {
	installFakeBao(t)
	t.Setenv("ORION_TEST_STDOUT", "signature mismatch")

	resp, _ := handleKeyVerify(context.Background(), resourceRequest(`{"key_name":"app","hashed_data":"abc","signature":"sig"}`))
	result := requireSuccess(t, resp)
	if result["valid"] != false {
		t.Fatalf("valid = %v, want false", result["valid"])
	}
}

func TestHandleKeyVerifyErrors(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleKeyVerify(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")

	resp, _ = handleKeyVerify(context.Background(), resourceRequest(`{"key_name":"app","hashed_data":"abc"}`))
	requireFailure(t, resp, "key_name, hashed_data, and signature are required")

	failBao(t, "verify denied")
	resp, _ = handleKeyVerify(context.Background(), resourceRequest(`{"key_name":"app","hashed_data":"abc","signature":"sig"}`))
	requireFailure(t, resp, "verify denied")
}

func TestHandleKeyExport(t *testing.T) {
	installFakeBao(t)
	t.Setenv("ORION_TEST_STDOUT", "exported-key")

	resp, _ := handleKeyExport(context.Background(), resourceRequest(`{"name":"app","version":2}`))
	result := requireSuccess(t, resp)
	if result["id"] != "app-v2" || result["version"] != float64(2) || result["key"] != "exported-key" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "bao read transit/export/key/app/2")
}

func TestHandleKeyExportErrors(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleKeyExport(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")

	resp, _ = handleKeyExport(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "name is required")

	failBao(t, "export denied")
	resp, _ = handleKeyExport(context.Background(), resourceRequest(`{"name":"app","version":1}`))
	requireFailure(t, resp, "export denied")
}

func TestHandleKeyImport(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleKeyImport(context.Background(), resourceRequest(`{"name":"app","type":"rsa-2048","key_material":"material"}`))
	result := requireSuccess(t, resp)
	if result["type"] != "rsa-2048" || result["status"] != "imported" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "bao write transit/keys/app/import")
	requireStdin(t, `{"type": "rsa-2048", "key_material": "material"}`)
}

func TestHandleKeyImportDefaultsType(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleKeyImport(context.Background(), resourceRequest(`{"name":"app","key_material":"material"}`))
	result := requireSuccess(t, resp)
	if result["type"] != "aes256-gcm96" {
		t.Fatalf("type = %v, want default", result["type"])
	}
	requireStdin(t, `{"type": "aes256-gcm96", "key_material": "material"}`)
}

func TestHandleKeyImportErrors(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleKeyImport(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")

	resp, _ = handleKeyImport(context.Background(), resourceRequest(`{"name":"app"}`))
	requireFailure(t, resp, "name and key_material are required")

	failBao(t, "import denied")
	resp, _ = handleKeyImport(context.Background(), resourceRequest(`{"name":"app","key_material":"m"}`))
	requireFailure(t, resp, "import denied")
}

func TestHandleKeyRotate(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleKeyRotate(context.Background(), resourceRequest(`{"name":"app"}`))
	result := requireSuccess(t, resp)
	if result["status"] != "rotated" || result["id"] != "app" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "bao write transit/keys/app/rotate")
}

func TestHandleKeyRotateErrors(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleKeyRotate(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")

	resp, _ = handleKeyRotate(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "name is required")

	failBao(t, "rotate denied")
	resp, _ = handleKeyRotate(context.Background(), resourceRequest(`{"name":"app"}`))
	requireFailure(t, resp, "rotate denied")
}

func TestHandleKeyList(t *testing.T) {
	installFakeBao(t)
	t.Setenv("ORION_TEST_STDOUT", "app\ndb\n")

	resp, _ := handleKeyList(context.Background(), &plugin.ResourceRequest{})
	result := requireSuccess(t, resp)
	if result["keys"] != "app\ndb\n" {
		t.Fatalf("keys = %q, want raw output", result["keys"])
	}
	requireCall(t, "bao list transit/keys")
}

func TestHandleKeyListError(t *testing.T) {
	installFakeBao(t)
	failBao(t, "list denied")

	resp, _ := handleKeyList(context.Background(), &plugin.ResourceRequest{})
	requireFailure(t, resp, "list denied")
}

func TestHandleCertGenerate(t *testing.T) {
	installFakeBao(t)
	t.Setenv("ORION_TEST_STDOUT", "CERTIFICATE")

	resp, _ := handleCertGenerate(context.Background(), resourceRequest(`{"name":"web","common_name":"app.example"}`))
	result := requireSuccess(t, resp)
	if result["id"] != "web-app.example" || result["ttl"] != "8760h" || result["certificate"] != "CERTIFICATE" || result["status"] != "issued" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "bao write pki/keys/web/generate")
	requireStdin(t, `{"common_name": "app.example", "ttl": "8760h"}`)
}

func TestHandleCertGenerateWithSANs(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleCertGenerate(context.Background(), resourceRequest(`{"name":"web","common_name":"app.example","ttl":"720h","alt_names":"a.example,b.example","ip_sans":"10.0.0.1"}`))
	result := requireSuccess(t, resp)
	if result["ttl"] != "720h" {
		t.Fatalf("ttl = %v, want 720h", result["ttl"])
	}
	requireStdin(t, `{"common_name": "app.example", "ttl": "720h", "alt_names": "a.example,b.example", "ip_sans": "10.0.0.1"}`)
}

func TestHandleCertGenerateErrors(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleCertGenerate(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")

	resp, _ = handleCertGenerate(context.Background(), resourceRequest(`{"name":"web"}`))
	requireFailure(t, resp, "name and common_name are required")

	failBao(t, "pki sealed")
	resp, _ = handleCertGenerate(context.Background(), resourceRequest(`{"name":"web","common_name":"app.example"}`))
	requireFailure(t, resp, "pki sealed")
}

func TestHandleCertSignCSR(t *testing.T) {
	installFakeBao(t)
	t.Setenv("ORION_TEST_STDOUT", "SIGNED")

	resp, _ := handleCertSignCSR(context.Background(), resourceRequest(`{"csr":"CSR","common_name":"app.example"}`))
	result := requireSuccess(t, resp)
	if result["id"] != "signed-app.example" || result["ttl"] != "8760h" || result["certificate"] != "SIGNED" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "bao write pki/root/sign-intermediate")
	requireStdin(t, `{"csr": "CSR", "ttl": "8760h"}`)
}

func TestHandleCertSignCSRErrors(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleCertSignCSR(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")

	resp, _ = handleCertSignCSR(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "csr is required")

	failBao(t, "sign denied")
	resp, _ = handleCertSignCSR(context.Background(), resourceRequest(`{"csr":"CSR"}`))
	requireFailure(t, resp, "sign denied")
}

func TestHandleCertGet(t *testing.T) {
	installFakeBao(t)
	t.Setenv("ORION_TEST_STDOUT", "CERT")

	resp, _ := handleCertGet(context.Background(), resourceRequest(`{"serial_number":"01:ab"}`))
	result := requireSuccess(t, resp)
	if result["serial_number"] != "01:ab" || result["certificate"] != "CERT" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "bao read pki/cert/01:ab")
}

func TestHandleCertGetErrors(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleCertGet(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")

	resp, _ = handleCertGet(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "serial_number is required")

	failBao(t, "not found")
	resp, _ = handleCertGet(context.Background(), resourceRequest(`{"serial_number":"01"}`))
	requireFailure(t, resp, "not found")
}

func TestHandleCertList(t *testing.T) {
	installFakeBao(t)
	t.Setenv("ORION_TEST_STDOUT", "01\n02\n")

	resp, _ := handleCertList(context.Background(), &plugin.ResourceRequest{})
	result := requireSuccess(t, resp)
	if result["certificates"] != "01\n02\n" {
		t.Fatalf("certificates = %q, want raw output", result["certificates"])
	}
	requireCall(t, "bao list pki/certs")
}

func TestHandleCertListError(t *testing.T) {
	installFakeBao(t)
	failBao(t, "list denied")

	resp, _ := handleCertList(context.Background(), &plugin.ResourceRequest{})
	requireFailure(t, resp, "list denied")
}

func TestHandleCertRevoke(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleCertRevoke(context.Background(), resourceRequest(`{"serial_number":"01"}`))
	result := requireSuccess(t, resp)
	if result["reason"] != "unspecified" || result["status"] != "revoked" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "bao write pki/revoke")
	requireStdin(t, `{"serial_number": "01", "reason": "unspecified"}`)
}

func TestHandleCertRevokeCustomReason(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleCertRevoke(context.Background(), resourceRequest(`{"serial_number":"01","reason":"keyCompromise"}`))
	result := requireSuccess(t, resp)
	if result["reason"] != "keyCompromise" {
		t.Fatalf("reason = %v, want keyCompromise", result["reason"])
	}
	requireStdin(t, `{"serial_number": "01", "reason": "keyCompromise"}`)
}

func TestHandleCertRevokeErrors(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleCertRevoke(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")

	resp, _ = handleCertRevoke(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "serial_number is required")

	failBao(t, "revoke denied")
	resp, _ = handleCertRevoke(context.Background(), resourceRequest(`{"serial_number":"01"}`))
	requireFailure(t, resp, "revoke denied")
}

func TestHandleCertImportPEM(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleCertImportPEM(context.Background(), resourceRequest(`{"name":"web","certificate":"PEM","private_key":"KEY"}`))
	result := requireSuccess(t, resp)
	if result["status"] != "imported" || result["id"] != "web" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "bao write pki/certs/web")
	requireStdin(t, `{"certificate": "PEM", "private_key": "KEY"}`)
}

func TestHandleCertImportPEMWithoutKey(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleCertImportPEM(context.Background(), resourceRequest(`{"name":"web","certificate":"PEM"}`))
	requireSuccess(t, resp)
	requireStdin(t, `{"certificate": "PEM"}`)
}

func TestHandleCertImportPEMErrors(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleCertImportPEM(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")

	resp, _ = handleCertImportPEM(context.Background(), resourceRequest(`{"name":"web"}`))
	requireFailure(t, resp, "name and certificate are required")

	failBao(t, "import denied")
	resp, _ = handleCertImportPEM(context.Background(), resourceRequest(`{"name":"web","certificate":"PEM"}`))
	requireFailure(t, resp, "import denied")
}

func TestHandleCertImportPKCS12(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleCertImportPKCS12(context.Background(), resourceRequest(`{"name":"web","pkcs12_data":"DATA","password":"pw"}`))
	result := requireSuccess(t, resp)
	if result["status"] != "imported" || result["name"] != "web" {
		t.Fatalf("unexpected result: %v", result)
	}
	requireCall(t, "bao write transit/decrypt/web")
	requireStdin(t, `{"pkcs12_data": "DATA"}`)
}

func TestHandleCertImportPKCS12ToleratesCommandFailure(t *testing.T) {
	installFakeBao(t)
	failBao(t, "pkcs12 unsupported")

	resp, _ := handleCertImportPKCS12(context.Background(), resourceRequest(`{"name":"web","pkcs12_data":"DATA"}`))
	result := requireSuccess(t, resp)
	if result["status"] != "imported" {
		t.Fatalf("unexpected result: %v", result)
	}
}

func TestHandleCertImportPKCS12Errors(t *testing.T) {
	installFakeBao(t)

	resp, _ := handleCertImportPKCS12(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")

	resp, _ = handleCertImportPKCS12(context.Background(), resourceRequest(`{"name":"web"}`))
	requireFailure(t, resp, "name and pkcs12_data are required")
}

func TestGetEnvOr(t *testing.T) {
	t.Setenv("ORION_TEST_ENV_VALUE", "")
	if got := getEnvOr("ORION_TEST_ENV_VALUE", "fallback"); got != "fallback" {
		t.Fatalf("getEnvOr without value = %q, want fallback", got)
	}

	t.Setenv("ORION_TEST_ENV_VALUE", "set")
	if got := getEnvOr("ORION_TEST_ENV_VALUE", "fallback"); got != "set" {
		t.Fatalf("getEnvOr with value = %q, want set", got)
	}
}

func TestErrorResponseAndMarshal(t *testing.T) {
	resp := errorResponse(errors.New("boom"))
	if resp.Success || resp.Error == nil || resp.Error.Code != "OPENBAO_KEYS_ERROR" || resp.Error.Message != "boom" {
		t.Fatalf("errorResponse = %+v", resp)
	}

	if got := string(marshal(map[string]string{"a": "b"})); got != `{"a":"b"}` {
		t.Fatalf("marshal = %s", got)
	}
}
