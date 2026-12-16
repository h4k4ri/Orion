package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveAndLoadCredentials(t *testing.T) {
	configHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configHome)

	saved := savedCredentials{Token: "tok-123", ProjectID: "proj-1"}
	if err := saveCredentials(saved); err != nil {
		t.Fatalf("save credentials: %v", err)
	}

	path := filepath.Join(configHome, "orion", "credentials.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat credentials: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("credentials permissions = %v, want %v", got, os.FileMode(0o600))
	}

	loaded, err := loadCredentials()
	if err != nil {
		t.Fatalf("load credentials: %v", err)
	}
	if loaded != saved {
		t.Fatalf("loaded credentials = %#v, want %#v", loaded, saved)
	}

	if err := saveCredentials(savedCredentials{Token: "tok-456"}); err != nil {
		t.Fatalf("overwrite credentials: %v", err)
	}
	loaded, err = loadCredentials()
	if err != nil {
		t.Fatalf("reload credentials: %v", err)
	}
	if loaded.Token != "tok-456" || loaded.ProjectID != "" {
		t.Fatalf("reloaded credentials = %#v", loaded)
	}
}

func TestLoadCredentialsMissingFile(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, err := loadCredentials(); err == nil {
		t.Fatal("expected an error when the credentials file is missing")
	}
}

func TestCredentialsPathUnavailable(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")

	if _, err := credentialsPath(); err == nil {
		t.Fatal("expected credentialsPath to fail without a config directory")
	}
	if _, err := loadCredentials(); err == nil {
		t.Fatal("expected loadCredentials to fail without a config directory")
	}
	if err := saveCredentials(savedCredentials{Token: "tok"}); err == nil {
		t.Fatal("expected saveCredentials to fail without a config directory")
	}
}
