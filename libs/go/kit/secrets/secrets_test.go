package secrets

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnvProviderGet(t *testing.T) {
	t.Setenv("ORION_TEST_SECRET", "s3cr3t")
	value, err := (EnvProvider{}).Get("env://ORION_TEST_SECRET")
	if err != nil {
		t.Fatal(err)
	}
	if value != "s3cr3t" {
		t.Fatalf("unexpected value: %q", value)
	}
}

func TestEnvProviderRejectsInvalidReferences(t *testing.T) {
	cases := []struct {
		name string
		ref  string
	}{
		{name: "empty", ref: "env://"},
		{name: "without scheme", ref: "ORION_TEST_SECRET"},
		{name: "unset variable", ref: "env://ORION_TEST_SECRET_UNSET"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ORION_TEST_SECRET_UNSET", "")
			os.Unsetenv("ORION_TEST_SECRET_UNSET")
			value, err := (EnvProvider{}).Get(tc.ref)
			if err == nil {
				t.Fatalf("expected error, got %q", value)
			}
			if value != "" {
				t.Fatalf("expected empty value, got %q", value)
			}
		})
	}
}

func TestFileProviderGet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("  file-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	value, err := (FileProvider{}).Get("file://" + path)
	if err != nil {
		t.Fatal(err)
	}
	if value != "file-secret" {
		t.Fatalf("unexpected value: %q", value)
	}
}

func TestFileProviderErrors(t *testing.T) {
	cases := []struct {
		name string
		ref  string
		want string
	}{
		{name: "empty reference", ref: "file://", want: "invalid file secret reference"},
		{name: "without scheme", ref: "/tmp/secret", want: "invalid file secret reference"},
		{name: "missing file", ref: "file://" + filepath.Join(t.TempDir(), "absent"), want: "read secret file"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			value, err := (FileProvider{}).Get(tc.ref)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q error, got %q (%v)", tc.want, value, err)
			}
			if !errors.Is(err, os.ErrNotExist) && tc.name == "missing file" {
				t.Fatalf("expected wrapped not-exist error, got %v", err)
			}
		})
	}
}

func TestResolveDispatchesByScheme(t *testing.T) {
	t.Setenv("ORION_TEST_RESOLVE", "env-value")
	if value, err := Resolve("env://ORION_TEST_RESOLVE"); err != nil || value != "env-value" {
		t.Fatalf("unexpected env resolution: %q (%v)", value, err)
	}
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("file-value"), 0o600); err != nil {
		t.Fatal(err)
	}
	if value, err := Resolve("file://" + path); err != nil || value != "file-value" {
		t.Fatalf("unexpected file resolution: %q (%v)", value, err)
	}
	if value, err := Resolve("vault://secret"); err == nil || value != "" {
		t.Fatalf("expected unsupported reference error, got %q (%v)", value, err)
	}
}
