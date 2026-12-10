package workspaces

import (
	"errors"
	"testing"
)

// fakeState reports a saved state for the listed workspaces.
type fakeState struct{ withState map[string]bool }

func (f *fakeState) Get(workspace string) ([]byte, bool) {
	if f.withState[workspace] {
		return []byte(`{"version":4}`), true
	}
	return nil, false
}

func TestStackLifecycle(t *testing.T) {
	s := New(&fakeState{})

	if _, err := s.CreateStack("", ""); err == nil {
		t.Error("CreateStack accepted an empty name")
	}
	stack, err := s.CreateStack("network", `{"cidr":"10.0.0.0/16"}`)
	if err != nil {
		t.Fatalf("CreateStack: %v", err)
	}
	if stack.Name != "network" || stack.Spec != `{"cidr":"10.0.0.0/16"}` {
		t.Errorf("stack = %+v", stack)
	}
	if _, err := s.CreateStack("network", "again"); !errors.Is(err, ErrStackExists) {
		t.Errorf("duplicate CreateStack error = %v, want ErrStackExists", err)
	}

	desired, err := s.Desired("network")
	if err != nil {
		t.Fatalf("Desired: %v", err)
	}
	if string(desired) != `{"cidr":"10.0.0.0/16"}` {
		t.Errorf("Desired = %q", desired)
	}
	if _, err := s.Desired("missing"); !errors.Is(err, ErrStackNotFound) {
		t.Errorf("Desired(missing) error = %v, want ErrStackNotFound", err)
	}

	updated, err := s.UpdateStack("network", `{"cidr":"10.1.0.0/16"}`)
	if err != nil {
		t.Fatalf("UpdateStack: %v", err)
	}
	if updated.Spec != `{"cidr":"10.1.0.0/16"}` {
		t.Errorf("Spec after update = %q", updated.Spec)
	}
	if _, err := s.UpdateStack("missing", "spec"); !errors.Is(err, ErrStackNotFound) {
		t.Errorf("UpdateStack(missing) error = %v, want ErrStackNotFound", err)
	}

	if err := s.DeleteStack("missing"); !errors.Is(err, ErrStackNotFound) {
		t.Errorf("DeleteStack(missing) error = %v, want ErrStackNotFound", err)
	}
	if err := s.DeleteStack("network"); err != nil {
		t.Fatalf("DeleteStack: %v", err)
	}
	if _, ok := s.GetStack("network"); ok {
		t.Error("stack survived DeleteStack")
	}
}

func TestWorkspaceCreateSelectAndDelete(t *testing.T) {
	s := New(&fakeState{withState: map[string]bool{"prod": true}})
	if _, err := s.CreateStack("network", "spec"); err != nil {
		t.Fatalf("CreateStack: %v", err)
	}

	if err := s.Create("missing", "prod"); !errors.Is(err, ErrStackNotFound) {
		t.Errorf("Create in missing stack error = %v, want ErrStackNotFound", err)
	}
	if err := s.Create("network", "prod"); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := s.Create("network", "prod"); !errors.Is(err, ErrWorkspaceExists) {
		t.Errorf("duplicate Create error = %v, want ErrWorkspaceExists", err)
	}
	if active, _ := s.Active("network"); active != "prod" {
		t.Errorf("Active = %q, want prod (create activates the workspace)", active)
	}

	if err := s.Create("network", "dev"); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if active, _ := s.Active("network"); active != "dev" {
		t.Errorf("Active = %q, want dev", active)
	}
	if err := s.Select("network", "prod"); err != nil {
		t.Fatalf("Select: %v", err)
	}
	if active, _ := s.Active("network"); active != "prod" {
		t.Errorf("Active after Select = %q, want prod", active)
	}
	if err := s.Select("network", "staging"); !errors.Is(err, ErrWorkspaceNotFound) {
		t.Errorf("Select(missing) error = %v, want ErrWorkspaceNotFound", err)
	}
	if !s.Has("network", "prod") {
		t.Error("Has(network, prod) = false, want true")
	}
	if got := s.Workspaces("network"); len(got) != 2 || got[0] != "dev" || got[1] != "prod" {
		t.Errorf("Workspaces() = %v, want [dev prod]", got)
	}

	// prod still holds state: deleting it without force is refused.
	if err := s.Delete("network", "prod", false); !errors.Is(err, ErrWorkspaceNotEmpty) {
		t.Errorf("Delete with state error = %v, want ErrWorkspaceNotEmpty", err)
	}
	if err := s.Delete("network", "prod", true); err != nil {
		t.Fatalf("Delete(force): %v", err)
	}
	if s.Has("network", "prod") {
		t.Error("workspace survived Delete")
	}
	if active, ok := s.Active("network"); ok {
		t.Errorf("Active = %q after deleting the active workspace, want unset", active)
	}
	if err := s.Delete("network", "prod", false); !errors.Is(err, ErrWorkspaceNotFound) {
		t.Errorf("second Delete error = %v, want ErrWorkspaceNotFound", err)
	}

	// dev has no state: it is deletable without force.
	if err := s.Delete("network", "dev", false); err != nil {
		t.Fatalf("Delete without state: %v", err)
	}
	if err := s.DeleteStack("network"); err != nil {
		t.Fatalf("DeleteStack: %v", err)
	}
}
