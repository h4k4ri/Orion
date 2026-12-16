package cli

import (
	"io"
	"os"
	"testing"
)

func captureStream(t *testing.T, stream **os.File, fn func() error) (string, error) {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "stream")
	if err != nil {
		t.Fatalf("create capture file: %v", err)
	}
	original := *stream
	*stream = file
	runErr := fn()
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
	return string(data), runErr
}

func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	return captureStream(t, &os.Stdout, fn)
}

func captureStderr(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	return captureStream(t, &os.Stderr, fn)
}

func writeFileForTest(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o600)
}
