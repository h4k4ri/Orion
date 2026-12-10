// Package workspaces tracks the automation stacks and their workspaces: a
// stack holds the desired specification, its workspaces hold the state, and
// exactly one workspace per stack is the active one.
package workspaces

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// Store errors.
var (
	ErrStackExists       = errors.New("stack already exists")
	ErrStackNotFound     = errors.New("stack not found")
	ErrWorkspaceExists   = errors.New("workspace already exists")
	ErrWorkspaceNotFound = errors.New("workspace not found")
	ErrWorkspaceNotEmpty = errors.New("workspace still has state; use force to delete it")
)

// StateChecker reports the saved state of a workspace. *state.Store
// satisfies it; a nil checker means "no state ever".
type StateChecker interface {
	Get(workspace string) ([]byte, bool)
}

// Stack is an infrastructure-as-code stack: a named desired specification
// that owns a set of workspaces.
type Stack struct {
	Name      string    `json:"name"`
	Spec      string    `json:"spec"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Store holds stacks and workspaces in memory. It is safe for concurrent
// use.
type Store struct {
	mu      sync.Mutex
	state   StateChecker
	stacks  map[string]*Stack
	members map[string]map[string]struct{}
	active  map[string]string
}

// New returns a store that consults state to decide whether a workspace can
// be deleted. state may be nil, which makes every workspace deletable.
func New(state StateChecker) *Store {
	return &Store{
		state:   state,
		stacks:  make(map[string]*Stack),
		members: make(map[string]map[string]struct{}),
		active:  make(map[string]string),
	}
}

// CreateStack records a stack with its desired specification.
func (s *Store) CreateStack(name, spec string) (Stack, error) {
	if name == "" {
		return Stack{}, errors.New("stack name is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.stacks[name]; exists {
		return Stack{}, fmt.Errorf("%w: %s", ErrStackExists, name)
	}
	now := time.Now().UTC()
	s.stacks[name] = &Stack{Name: name, Spec: spec, CreatedAt: now, UpdatedAt: now}
	s.members[name] = make(map[string]struct{})
	return s.stacks[name].snapshot(), nil
}

// UpdateStack replaces the desired specification of an existing stack.
func (s *Store) UpdateStack(name, spec string) (Stack, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stack, ok := s.stacks[name]
	if !ok {
		return Stack{}, fmt.Errorf("%w: %s", ErrStackNotFound, name)
	}
	stack.Spec = spec
	stack.UpdatedAt = time.Now().UTC()
	return stack.snapshot(), nil
}

// DeleteStack removes a stack together with its workspaces and active
// pointer. State documents are left untouched: the state package owns them.
func (s *Store) DeleteStack(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.stacks[name]; !ok {
		return fmt.Errorf("%w: %s", ErrStackNotFound, name)
	}
	delete(s.stacks, name)
	delete(s.members, name)
	delete(s.active, name)
	return nil
}

// GetStack returns a copy of the stack record.
func (s *Store) GetStack(name string) (Stack, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stack, ok := s.stacks[name]
	if !ok {
		return Stack{}, false
	}
	return stack.snapshot(), true
}

// Desired returns the desired specification of the stack as bytes, which is
// what the drift detector compares with the saved state.
func (s *Store) Desired(name string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stack, ok := s.stacks[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrStackNotFound, name)
	}
	return []byte(stack.Spec), nil
}

// Create adds a workspace to the stack and makes it the active workspace of
// that stack.
func (s *Store) Create(stack, workspace string) error {
	if stack == "" || workspace == "" {
		return errors.New("stack and workspace are required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.stacks[stack]; !ok {
		return fmt.Errorf("%w: %s", ErrStackNotFound, stack)
	}
	if _, exists := s.members[stack][workspace]; exists {
		return fmt.Errorf("%w: %s/%s", ErrWorkspaceExists, stack, workspace)
	}
	s.members[stack][workspace] = struct{}{}
	s.active[stack] = workspace
	return nil
}

// Select switches the active workspace of the stack.
func (s *Store) Select(stack, workspace string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.stacks[stack]; !ok {
		return fmt.Errorf("%w: %s", ErrStackNotFound, stack)
	}
	if _, ok := s.members[stack][workspace]; !ok {
		return fmt.Errorf("%w: %s/%s", ErrWorkspaceNotFound, stack, workspace)
	}
	s.active[stack] = workspace
	return nil
}

// Delete removes a workspace from the stack. A workspace that still holds
// state is only deleted when force is set. Deleting the active workspace
// clears the active pointer of the stack.
func (s *Store) Delete(stack, workspace string, force bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.stacks[stack]; !ok {
		return fmt.Errorf("%w: %s", ErrStackNotFound, stack)
	}
	if _, ok := s.members[stack][workspace]; !ok {
		return fmt.Errorf("%w: %s/%s", ErrWorkspaceNotFound, stack, workspace)
	}
	if !force && s.state != nil {
		if _, hasState := s.state.Get(workspace); hasState {
			return fmt.Errorf("%w: %s", ErrWorkspaceNotEmpty, workspace)
		}
	}
	delete(s.members[stack], workspace)
	if s.active[stack] == workspace {
		delete(s.active, stack)
	}
	return nil
}

// Active returns the active workspace of the stack.
func (s *Store) Active(stack string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	workspace, ok := s.active[stack]
	return workspace, ok
}

// Has reports whether the workspace belongs to the stack.
func (s *Store) Has(stack, workspace string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.members[stack][workspace]
	return ok
}

// Workspaces lists the workspaces of the stack in alphabetical order.
func (s *Store) Workspaces(stack string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.members[stack]))
	for workspace := range s.members[stack] {
		out = append(out, workspace)
	}
	sort.Strings(out)
	return out
}

// snapshot copies a stack record so callers cannot mutate the store.
func (st Stack) snapshot() Stack {
	return st
}
