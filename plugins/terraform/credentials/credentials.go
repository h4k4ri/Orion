// Package credentials passes the environment of each workspace to the
// runner without ever persisting it.
//
// The values live in memory only: today they come from the operator request,
// and in a later phase they will be read from the platform secret manager.
// They must never be written to disk, never logged and never returned to a
// caller, so this package exposes no accessor that yields the raw values to
// anything but the runner environment hook.
package credentials

import (
	"sort"
	"sync"
)

// Store holds the workspace → environment mapping in memory. It is safe for
// concurrent use.
type Store struct {
	mu  sync.Mutex
	env map[string]map[string]string
}

// New returns an empty credential store.
func New() *Store {
	return &Store{env: make(map[string]map[string]string)}
}

// Set replaces the environment of the workspace. The map is copied, so the
// caller can reuse or clear its own copy afterwards.
func (s *Store) Set(workspace string, values map[string]string) {
	if workspace == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := make(map[string]string, len(values))
	for key, value := range values {
		copied[key] = value
	}
	s.env[workspace] = copied
}

// Delete drops the environment of the workspace.
func (s *Store) Delete(workspace string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.env, workspace)
}

// Env returns the "KEY=VALUE" entries of the workspace in a stable order.
// The result is handed straight to the child process environment; callers
// must not log it.
func (s *Store) Env(workspace string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	values := s.env[workspace]
	if len(values) == 0 {
		return nil
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, key+"="+values[key])
	}
	return out
}

// Has reports whether the workspace carries credentials.
func (s *Store) Has(workspace string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.env[workspace]
	return ok
}
