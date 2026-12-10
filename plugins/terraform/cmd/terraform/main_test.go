package main

import (
	"strings"
	"testing"

	terraform "github.com/horizon/orion/plugins/terraform"
	"github.com/horizon/orion/plugins/terraform/state"
)

// stringsOf reads a manifest list of strings, which the SDK keeps as
// []string in the built manifest and as []interface{} after a JSON round
// trip.
func stringsOf(t *testing.T, value interface{}) []string {
	t.Helper()
	switch typed := value.(type) {
	case []string:
		return typed
	case []interface{}:
		result := make([]string, 0, len(typed))
		for _, entry := range typed {
			text, ok := entry.(string)
			if !ok {
				t.Fatalf("manifest list entry = %T, want string", entry)
			}
			result = append(result, text)
		}
		return result
	default:
		t.Fatalf("manifest list = %T, want a list of strings", value)
		return nil
	}
}

// manifestWorkflows returns the implementsWorkflows section indexed by kind.
func manifestWorkflows(t *testing.T, manifest map[string]interface{}) map[string][]string {
	t.Helper()
	raw, ok := manifest["implementsWorkflows"].([]interface{})
	if !ok {
		t.Fatalf("implementsWorkflows = %T, want a list", manifest["implementsWorkflows"])
	}
	workflows := make(map[string][]string, len(raw))
	for _, entry := range raw {
		item, ok := entry.(map[string]interface{})
		if !ok {
			t.Fatalf("implementsWorkflows entry = %T, want a map", entry)
		}
		kind, _ := item["kind"].(string)
		if kind == "" {
			t.Fatalf("implementsWorkflows entry without kind: %v", item)
		}
		if version, _ := item["version"].(string); version != "v1" {
			t.Errorf("%s version = %v, want v1", kind, item["version"])
		}
		if _, dup := workflows[kind]; dup {
			t.Fatalf("implementsWorkflows declares %s twice", kind)
		}
		workflows[kind] = stringsOf(t, item["operations"])
	}
	return workflows
}

// TestRegisterDeclaresEveryWorkflow checks the production registration: the
// manifest carries the six automation workflows with their operations and
// the plugin asks only for the workflows.execute permission.
func TestRegisterDeclaresEveryWorkflow(t *testing.T) {
	p := newPlugin()
	if err := register(p); err != nil {
		t.Fatalf("register: %v", err)
	}
	manifest := p.Manifest()

	expected := map[string][]string{
		terraform.AutomationStackKind:     {"create", "delete", "update"},
		terraform.AutomationWorkspaceKind: {"create", "delete", "select"},
		terraform.AutomationPlanKind:      {"approve", "generate", "inspect"},
		terraform.AutomationExecutionKind: {"apply", "cancel", "destroy"},
		terraform.AutomationStateKind:     {"import", "inspect"},
		terraform.AutomationModuleKind:    {"register", "validate"},
	}
	declared := manifestWorkflows(t, manifest)
	if len(declared) != len(expected) {
		t.Errorf("implementsWorkflows has %d kinds, want %d: %v", len(declared), len(expected), declared)
	}
	for kind, want := range expected {
		got, ok := declared[kind]
		if !ok {
			t.Errorf("implementsWorkflows is missing %s", kind)
			continue
		}
		if len(got) != len(want) {
			t.Errorf("%s operations = %v, want %v", kind, got, want)
			continue
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s operations = %v, want %v", kind, got, want)
				break
			}
		}
	}

	permissions := stringsOf(t, manifest["permissions"])
	found := false
	for _, permission := range permissions {
		if permission == "workflows.execute" {
			found = true
		}
	}
	if !found {
		t.Errorf("permissions = %v, want workflows.execute", permissions)
	}
	if requires := stringsOf(t, manifest["requires"]); len(requires) != 0 {
		t.Errorf("requires = %v, want none (no external dependency)", requires)
	}
	if handlers := p.ListWorkflows(); len(handlers) != len(expected) {
		t.Errorf("ListWorkflows() = %d handlers, want %d", len(handlers), len(expected))
	}
}

// TestRegisterRejectsDuplicateWorkflowKind proves the versioned registration
// rejects a second registration of the same kind instead of overwriting it.
func TestRegisterRejectsDuplicateWorkflowKind(t *testing.T) {
	p := newPlugin()
	e := newEngineWith(&fakeRunner{}, state.NewMemory())
	if err := registerEngine(p, e); err != nil {
		t.Fatalf("first register: %v", err)
	}
	err := registerEngine(p, newEngineWith(&fakeRunner{}, state.NewMemory()))
	if err == nil {
		t.Fatal("second registration of the same kinds was accepted")
	}
	if !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("error %q does not name the duplicate registration", err)
	}
	// The original handlers are still the registered ones.
	handler, getErr := p.GetWorkflowHandler(terraform.AutomationStackKind, "v1")
	if getErr != nil {
		t.Fatalf("GetWorkflowHandler: %v", getErr)
	}
	if _, ok := handler.Ops["create"]; !ok {
		t.Error("the first registration was overwritten by the rejected one")
	}
}
