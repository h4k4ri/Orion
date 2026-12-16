package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func setOrionEnv(t *testing.T, url string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, key := range []string{
		"ORION_API_URL",
		"ORION_IDENTITY_URL",
		"ORION_PLACEMENT_URL",
		"ORION_IMAGE_URL",
		"ORION_NETWORK_URL",
		"ORION_NODE_AGENT_URL",
		"ORION_NETWORK_HOST_AGENT_URL",
		"ORION_VOLUME_URL",
		"ORION_VOLUME_HOST_AGENT_URL",
		"ORION_TOKEN",
	} {
		t.Setenv(key, url)
	}
	t.Setenv("ORION_TOKEN", "")
}

func setArgs(t *testing.T, args ...string) {
	t.Helper()
	original := os.Args
	t.Cleanup(func() { os.Args = original })
	os.Args = args
}

func captureStream(t *testing.T, stream **os.File, fn func()) string {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "stream")
	if err != nil {
		t.Fatalf("create capture file: %v", err)
	}
	original := *stream
	*stream = file
	fn()
	*stream = original
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		t.Fatalf("rewind capture file: %v", err)
	}
	data, err := io.ReadAll(file)
	if err != nil {
		t.Fatalf("read capture file: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close capture file: %v", err)
	}
	return string(data)
}

func TestRunCommandSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			t.Errorf("path = %q, want /healthz", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	}))
	defer srv.Close()

	setOrionEnv(t, srv.URL)
	setArgs(t, "orion", "health", "check")

	var code int
	stdout := captureStream(t, &os.Stdout, func() { code = run() })
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if !strings.Contains(stdout, "[HEALTH]") || !strings.Contains(stdout, "ok") {
		t.Fatalf("unexpected stdout: %s", stdout)
	}
}

func TestRunCommandError(t *testing.T) {
	setOrionEnv(t, "http://127.0.0.1:1")
	setArgs(t, "orion", "token", "validate")

	var code int
	stderr := captureStream(t, &os.Stderr, func() { code = run() })
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr, "missing --token or ORION_TOKEN") {
		t.Fatalf("unexpected stderr: %s", stderr)
	}
}
