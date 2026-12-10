package validation

import "testing"

func TestValidateWorkflowSpec(t *testing.T) {
	validator := NewValidator()
	valid := []struct{ kind, version string }{
		{"orion.io/automation.stack", "v1"},
		{"orion.io/automation.workspace", "v1"},
		{"orion.io/automation.plan", "v1"},
		{"orion.io/automation.execution", "v1"},
		{"orion.io/automation.state", "v1"},
		{"orion.io/automation.module", "v1"},
		{"community.example/deploy.pipeline", "v1"},
	}
	for _, c := range valid {
		if err := validator.ValidateWorkflowSpec(c.kind, c.version); err != nil {
			t.Errorf("expected %s@%s to be valid: %v", c.kind, c.version, err)
		}
	}
	invalid := []struct{ kind, version string }{
		{"orion.io/automation.unknown", "v1"},
		{"orion.io/automation.stack", "v2"},
		{"", "v1"},
		{"automation.stack", "v1"},
		{"Foo/bar", "v1"},
		{"example/kind", "v1"},
		{"orion.io/", "v1"},
		{"/name", "v1"},
	}
	for _, c := range invalid {
		if err := validator.ValidateWorkflowSpec(c.kind, c.version); err == nil {
			t.Errorf("expected %q@%q to be rejected", c.kind, c.version)
		}
	}
}

func TestValidatePluginManifestWithWorkflows(t *testing.T) {
	validator := NewValidator()
	manifest := map[string]interface{}{
		"apiVersion": "orion.io/v1",
		"pluginId":   "terraform-plugin",
		"name":       "Terraform",
		"version":    "1.0.0",
		"runtime":    map[string]interface{}{"protocol": "grpc", "protocolVersion": "v1"},
		"implements": []interface{}{
			map[string]interface{}{"kind": "orion.io/compute.instance", "version": "v1", "operations": []string{"create"}},
		},
		"implementsWorkflows": []interface{}{
			map[string]interface{}{"kind": "orion.io/automation.stack", "version": "v1", "operations": []string{"create", "update", "delete"}},
			map[string]interface{}{"kind": "orion.io/automation.workspace", "version": "v1", "operations": []string{"create", "select", "delete"}},
			map[string]interface{}{"kind": "orion.io/automation.plan", "version": "v1", "operations": []string{"generate", "inspect", "approve"}},
			map[string]interface{}{"kind": "orion.io/automation.execution", "version": "v1", "operations": []string{"apply", "destroy", "cancel"}},
			map[string]interface{}{"kind": "orion.io/automation.state", "version": "v1", "operations": []string{"inspect", "import"}},
			map[string]interface{}{"kind": "orion.io/automation.module", "version": "v1", "operations": []string{"register", "validate"}},
			map[string]interface{}{"kind": "community.example/deploy.pipeline", "version": "v1", "operations": []string{"run"}},
		},
	}
	if errors := validator.ValidatePluginManifest(manifest); len(errors) != 0 {
		t.Fatalf("valid manifest with workflows rejected: %v", errors)
	}
}

func TestValidatePluginManifestRejectsInvalidWorkflowSections(t *testing.T) {
	validator := NewValidator()
	base := func() map[string]interface{} {
		return map[string]interface{}{
			"pluginId": "tf",
			"name":     "Terraform",
			"version":  "1.0.0",
			"implements": []interface{}{
				map[string]interface{}{"kind": "orion.io/storage.volume", "version": "v1", "operations": []string{"create"}},
			},
		}
	}

	cases := []struct {
		name   string
		mutate func(m map[string]interface{})
	}{
		{"unknown official workflow kind", func(m map[string]interface{}) {
			m["implementsWorkflows"] = []interface{}{
				map[string]interface{}{"kind": "orion.io/automation.unknown", "version": "v1", "operations": []string{"run"}},
			}
		}},
		{"workflow kind required", func(m map[string]interface{}) {
			m["implementsWorkflows"] = []interface{}{
				map[string]interface{}{"version": "v1", "operations": []string{"run"}},
			}
		}},
		{"workflow operations required", func(m map[string]interface{}) {
			m["implementsWorkflows"] = []interface{}{
				map[string]interface{}{"kind": "orion.io/automation.stack", "version": "v1", "operations": []string{}},
			}
		}},
		{"workflow version unsupported", func(m map[string]interface{}) {
			m["implementsWorkflows"] = []interface{}{
				map[string]interface{}{"kind": "orion.io/automation.stack", "version": "v2", "operations": []string{"create"}},
			}
		}},
		{"workflow namespace without dot", func(m map[string]interface{}) {
			m["implementsWorkflows"] = []interface{}{
				map[string]interface{}{"kind": "example/kind", "version": "v1", "operations": []string{"run"}},
			}
		}},
	}
	for _, c := range cases {
		manifest := base()
		c.mutate(manifest)
		if errors := validator.ValidatePluginManifest(manifest); len(errors) == 0 {
			t.Errorf("%s: expected rejection", c.name)
		}
	}
}

// TestValidateLegacyManifestWithoutWorkflows keeps the pre-workflow v1
// manifests valid: an absent implementsWorkflows section is not an error.
func TestValidateLegacyManifestWithoutWorkflows(t *testing.T) {
	validator := NewValidator()
	manifest := map[string]interface{}{
		"apiVersion": "orion.io/v1",
		"pluginId":   "legacy",
		"name":       "Legacy",
		"version":    "1.0.0",
		"runtime":    map[string]interface{}{"protocol": "grpc", "protocolVersion": "v1"},
		"implements": []interface{}{
			map[string]interface{}{"kind": "orion.io/compute.instance", "version": "v1", "operations": []string{"create"}},
		},
		"implementsServices": []interface{}{
			map[string]interface{}{"kind": "orion.io/billing.report", "version": "v1", "methods": []string{"getProjectCosts"}},
		},
	}
	if errors := validator.ValidatePluginManifest(manifest); len(errors) != 0 {
		t.Fatalf("legacy manifest without workflows rejected: %v", errors)
	}
}
