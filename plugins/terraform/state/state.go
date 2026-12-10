// Package state stores the saved infrastructure state document of each
// workspace.
//
// The store is in memory by default and can be persisted as a single JSON
// file (ORION_TERRAFORM_STATE_DIR, default ~/.orion/terraform/state.json).
// Documents are JSON, so the file on disk stays human readable and each
// write is published atomically.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// DirEnv points at the state file (when it ends with .json) or at the
// directory holding state.json.
const DirEnv = "ORION_TERRAFORM_STATE_DIR"

// ErrNotJSON is returned when a document that is not valid JSON is stored.
var ErrNotJSON = errors.New("state: document is not valid JSON")

// Store holds one state document per workspace. It is safe for concurrent
// use. A Store with an empty path is memory only and never touches disk.
type Store struct {
	mu      sync.Mutex
	path    string
	docs    map[string]json.RawMessage
	loaded  bool
	loadErr error
}

// NewMemory returns a store that keeps everything in memory.
func NewMemory() *Store {
	return &Store{docs: make(map[string]json.RawMessage)}
}

// NewFile returns a store persisted at path. The file is read lazily on the
// first access and created on the first write.
func NewFile(path string) *Store {
	return &Store{path: path, docs: make(map[string]json.RawMessage)}
}

// DefaultPath is the default state file: ~/.orion/terraform/state.json.
func DefaultPath() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".orion", "terraform", "state.json")
	}
	return filepath.Join(".orion", "terraform", "state.json")
}

// NewFromEnv selects the store from ORION_TERRAFORM_STATE_DIR: a path ending
// in .json is the state file itself, any other value is the directory
// containing state.json. Without the variable the default path is used.
func NewFromEnv() *Store {
	value := strings.TrimSpace(os.Getenv(DirEnv))
	if value == "" {
		return NewFile(DefaultPath())
	}
	if strings.HasSuffix(value, ".json") {
		return NewFile(value)
	}
	return NewFile(filepath.Join(value, "state.json"))
}

// Path reports where the store persists, or "" for a memory store.
func (s *Store) Path() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.path
}

// Get returns the saved state document of the workspace and whether one
// exists. The returned slice is a copy owned by the caller.
func (s *Store) Get(workspace string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	doc, ok := s.docs[workspace]
	if !ok {
		return nil, false
	}
	return append([]byte(nil), doc...), true
}

// Has reports whether the workspace has a saved state document.
func (s *Store) Has(workspace string) bool {
	_, ok := s.Get(workspace)
	return ok
}

// Put stores the state document of the workspace, replacing the previous
// one, and persists the file when the store has a path.
func (s *Store) Put(workspace string, doc []byte) error {
	if workspace == "" {
		return errors.New("state: workspace is required")
	}
	if !json.Valid(doc) {
		return ErrNotJSON
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	if s.loadErr != nil {
		return fmt.Errorf("state: refusing to modify unreadable store %s: %w", s.path, s.loadErr)
	}
	s.docs[workspace] = append(json.RawMessage(nil), doc...)
	return s.persistLocked()
}

// Clear removes the state document of the workspace and persists the file
// when the store has a path.
func (s *Store) Clear(workspace string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	if s.loadErr != nil {
		return fmt.Errorf("state: refusing to modify unreadable store %s: %w", s.path, s.loadErr)
	}
	delete(s.docs, workspace)
	return s.persistLocked()
}

// loadLocked reads the file once, on the first access. A missing file is an
// empty store; a malformed file is an error kept for the next operation.
func (s *Store) loadLocked() {
	if s.loaded {
		return
	}
	s.loaded = true
	if s.path == "" {
		return
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return // missing file: empty store
	}
	var docs map[string]json.RawMessage
	if err := json.Unmarshal(raw, &docs); err != nil || docs == nil {
		if err != nil {
			s.loadErr = fmt.Errorf("state: parse %s: %w", s.path, err)
		}
		return // leave the store empty rather than overwriting the file
	}
	s.docs = docs
}

// persistLocked rewrites the state file atomically so a reader never sees a
// half-written document.
func (s *Store) persistLocked() error {
	if s.path == "" {
		return nil
	}
	raw, err := json.MarshalIndent(s.docs, "", "  ")
	if err != nil {
		return fmt.Errorf("state: encode store: %w", err)
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("state: create directory %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".state-*.tmp")
	if err != nil {
		return fmt.Errorf("state: create temporary file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("state: set file permissions: %w", err)
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return fmt.Errorf("state: write file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("state: close file: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		return fmt.Errorf("state: publish file: %w", err)
	}
	return nil
}
