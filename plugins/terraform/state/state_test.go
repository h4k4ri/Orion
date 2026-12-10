package state

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestMemoryStorePutGetClear(t *testing.T) {
	s := NewMemory()
	if _, ok := s.Get("prod"); ok {
		t.Fatal("empty store reported a document")
	}
	if s.Has("prod") {
		t.Fatal("Has = true for an empty store")
	}

	doc := []byte(`{"version":4}`)
	if err := s.Put("prod", doc); err != nil {
		t.Fatalf("Put: %v", err)
	}
	got, ok := s.Get("prod")
	if !ok {
		t.Fatal("Get did not find the stored document")
	}
	if string(got) != string(doc) {
		t.Errorf("Get = %q, want %q", got, doc)
	}

	// The returned slice is a copy: mutating it cannot corrupt the store.
	got[0] = 'X'
	again, _ := s.Get("prod")
	if string(again) != string(doc) {
		t.Errorf("store was mutated through the returned slice: %q", again)
	}

	if err := s.Clear("prod"); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if _, ok := s.Get("prod"); ok {
		t.Fatal("document survived Clear")
	}
}

func TestPutRejectsNonJSONDocument(t *testing.T) {
	s := NewMemory()
	if err := s.Put("prod", []byte("not json")); !errors.Is(err, ErrNotJSON) {
		t.Errorf("Put error = %v, want ErrNotJSON", err)
	}
	if err := s.Put("", []byte(`{}`)); err == nil {
		t.Error("Put accepted an empty workspace")
	}
}

func TestFileStorePersistsAcrossInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "state.json")
	s := NewFile(path)
	if err := s.Put("prod", []byte(`{"serial":7}`)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := s.Put("dev", []byte(`{"serial":1}`)); err != nil {
		t.Fatalf("Put: %v", err)
	}

	doc := []byte(`{"serial":7}`)
	if err := s.Put("prod", doc); err != nil {
		t.Fatalf("Put: %v", err)
	}
	reopened := NewFile(path)
	got, ok := reopened.Get("prod")
	if !ok {
		t.Fatal("reopened Get did not find the stored document")
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(got, &decoded); err != nil {
		t.Fatalf("persisted document is not JSON: %v", err)
	}
	if decoded["serial"] != float64(7) {
		t.Errorf("reopened Get(prod) = %s, want {\"serial\":7}", got)
	}
	if err := reopened.Clear("dev"); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	again := NewFile(path)
	if _, ok := again.Get("dev"); ok {
		t.Error("cleared document survived a restart")
	}
	if _, ok := again.Get("prod"); !ok {
		t.Error("kept document did not survive a restart")
	}
}

func TestNewFromEnvSelectsStateFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(DirEnv, dir)
	if got := NewFromEnv().Path(); got != filepath.Join(dir, "state.json") {
		t.Errorf("Path = %q, want the state.json inside %s", got, dir)
	}

	file := filepath.Join(dir, "custom.json")
	t.Setenv(DirEnv, file)
	if got := NewFromEnv().Path(); got != file {
		t.Errorf("Path = %q, want %q", got, file)
	}

	t.Setenv(DirEnv, "")
	want := DefaultPath()
	if got := NewFromEnv().Path(); got != want {
		t.Errorf("Path = %q, want default %q", got, want)
	}
}

func TestCorruptedFileIsNeverOverwritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte("{corrupted"), 0o600); err != nil {
		t.Fatalf("write corrupted file: %v", err)
	}
	s := NewFile(path)

	if _, ok := s.Get("prod"); ok {
		t.Error("corrupted store reported a document")
	}
	if err := s.Put("prod", []byte(`{}`)); err == nil {
		t.Fatal("Put overwrote a store it could not read")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read file: %v", err)
	}
	if string(raw) != "{corrupted" {
		t.Errorf("file was rewritten to %q", raw)
	}
}
