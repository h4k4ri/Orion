package validation

import "testing"

func TestValidatePluginManifest(t *testing.T) {
	validator := NewValidator()
	manifest := map[string]interface{}{
		"apiVersion": "orion.io/v1",
		"pluginId":   "zfs-plugin",
		"name":       "ZFS",
		"version":    "1.0.0",
		"runtime":    map[string]interface{}{"protocol": "grpc", "protocolVersion": "v1"},
		"implements": []interface{}{
			map[string]interface{}{"kind": "orion.io/storage.volume", "version": "v1", "operations": []string{"create"}, "capabilities": map[string]interface{}{"snapshots": true}},
			map[string]interface{}{"kind": "orion.io/storage.snapshot", "version": "v1", "operations": []string{"create"}},
		},
	}
	if errors := validator.ValidatePluginManifest(manifest); len(errors) != 0 {
		t.Fatalf("valid manifest rejected: %v", errors)
	}
}

func TestValidatePluginManifestRejectsMissingSnapshotDependency(t *testing.T) {
	validator := NewValidator()
	manifest := map[string]interface{}{
		"pluginId": "broken",
		"name":     "Broken",
		"version":  "1.0.0",
		"implements": []interface{}{
			map[string]interface{}{"kind": "orion.io/storage.volume", "version": "v1", "operations": []string{"create"}, "capabilities": map[string]interface{}{"snapshots": true}},
		},
	}
	if errors := validator.ValidatePluginManifest(manifest); len(errors) == 0 {
		t.Fatal("expected missing snapshot dependency to be rejected")
	}
}

func TestValidateServiceSpec(t *testing.T) {
	validator := NewValidator()
	valid := []struct{ kind, version string }{
		{"orion.io/billing.report", "v1"},
		{"orion.io/secret.manager", "v1"},
		{"community.example/billing.report", "v1"},
	}
	for _, c := range valid {
		if err := validator.ValidateServiceSpec(c.kind, c.version); err != nil {
			t.Errorf("expected %s@%s to be valid: %v", c.kind, c.version, err)
		}
	}
	invalid := []struct{ kind, version string }{
		{"orion.io/billing.unknown", "v1"},
		{"orion.io/billing.report", "v2"},
		{"", "v1"},
		{"billing.report", "v1"},
		{"Foo/bar", "v1"},
		{"example/kind", "v1"},
		{"orion.io/", "v1"},
		{"/name", "v1"},
	}
	for _, c := range invalid {
		if err := validator.ValidateServiceSpec(c.kind, c.version); err == nil {
			t.Errorf("expected %q@%q to be rejected", c.kind, c.version)
		}
	}
}

func TestValidateEventSpec(t *testing.T) {
	validator := NewValidator()
	valid := []struct{ kind, version string }{
		{"orion.io/resource.created", "v1"},
		{"orion.io/resource.updated", "v1"},
		{"orion.io/resource.deleted", "v1"},
		{"orion.io/usage.recorded", "v1"},
		{"orion.io/operation.completed", "v1"},
		{"orion.io/provider.unavailable", "v1"},
		{"orion.io/quota.exceeded", "v1"},
		{"orion.io/secret.rotated", "v1"},
		{"community.example/analytics.pipeline", "v1"},
	}
	for _, c := range valid {
		if err := validator.ValidateEventSpec(c.kind, c.version); err != nil {
			t.Errorf("expected %s@%s to be valid: %v", c.kind, c.version, err)
		}
	}
	invalid := []struct{ kind, version string }{
		{"orion.io/usage.unknown", "v1"},
		{"orion.io/resource.created", "v2"},
		{"", "v1"},
		{"resource.created", "v1"},
		{"Foo/bar", "v1"},
		{"example/kind", "v1"},
		{"orion.io/", "v1"},
		{"/name", "v1"},
	}
	for _, c := range invalid {
		if err := validator.ValidateEventSpec(c.kind, c.version); err == nil {
			t.Errorf("expected %q@%q to be rejected", c.kind, c.version)
		}
	}
}

func TestValidatePluginManifestWithServicesAndSubscriptions(t *testing.T) {
	validator := NewValidator()
	manifest := map[string]interface{}{
		"apiVersion": "orion.io/v1",
		"pluginId":   "billing-plugin",
		"name":       "Billing",
		"version":    "1.0.0",
		"runtime":    map[string]interface{}{"protocol": "grpc", "protocolVersion": "v1"},
		"implements": []interface{}{
			map[string]interface{}{"kind": "orion.io/storage.volume", "version": "v1", "operations": []string{"create"}},
		},
		"implementsRelationships": []interface{}{
			map[string]interface{}{"kind": "orion.io/storage.attachment", "version": "v1", "role": "source", "operations": []string{"create"}},
		},
		"implementsServices": []interface{}{
			map[string]interface{}{"kind": "orion.io/billing.report", "version": "v1", "methods": []string{"getProjectCosts", "getCostBreakdown"}},
			map[string]interface{}{"kind": "orion.io/secret.manager", "version": "v1", "methods": []string{"accessSecret"}},
			map[string]interface{}{"kind": "community.example/analytics.pipeline", "version": "v1", "methods": []string{"run"}},
		},
		"subscriptions": []interface{}{
			map[string]interface{}{"event": "orion.io/resource.created", "version": "v1"},
			map[string]interface{}{"event": "orion.io/quota.exceeded", "version": "v1"},
			map[string]interface{}{"event": "community.example/analytics.pipeline", "version": "v1"},
		},
	}
	if errors := validator.ValidatePluginManifest(manifest); len(errors) != 0 {
		t.Fatalf("valid manifest with services and subscriptions rejected: %v", errors)
	}
}

func TestValidateLegacyManifestWithoutServicesAndSubscriptions(t *testing.T) {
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
	}
	if errors := validator.ValidatePluginManifest(manifest); len(errors) != 0 {
		t.Fatalf("legacy v1 manifest rejected: %v", errors)
	}
}

func TestValidatePluginManifestRejectsInvalidServiceAndSubscriptionSections(t *testing.T) {
	validator := NewValidator()
	base := func() map[string]interface{} {
		return map[string]interface{}{
			"pluginId": "x",
			"name":     "X",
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
		{"unknown official service kind", func(m map[string]interface{}) {
			m["implementsServices"] = []interface{}{
				map[string]interface{}{"kind": "orion.io/billing.unknown", "version": "v1", "methods": []string{"getProjectCosts"}},
			}
		}},
		{"service kind required", func(m map[string]interface{}) {
			m["implementsServices"] = []interface{}{
				map[string]interface{}{"version": "v1", "methods": []string{"getProjectCosts"}},
			}
		}},
		{"service methods required", func(m map[string]interface{}) {
			m["implementsServices"] = []interface{}{
				map[string]interface{}{"kind": "orion.io/billing.report", "version": "v1", "methods": []string{}},
			}
		}},
		{"service version unsupported", func(m map[string]interface{}) {
			m["implementsServices"] = []interface{}{
				map[string]interface{}{"kind": "orion.io/billing.report", "version": "v2", "methods": []string{"getProjectCosts"}},
			}
		}},
		{"unknown event subscription", func(m map[string]interface{}) {
			m["subscriptions"] = []interface{}{
				map[string]interface{}{"event": "orion.io/resource.archived", "version": "v1"},
			}
		}},
		{"event version unsupported", func(m map[string]interface{}) {
			m["subscriptions"] = []interface{}{
				map[string]interface{}{"event": "orion.io/resource.created", "version": "v2"},
			}
		}},
		{"third-party namespace without dot", func(m map[string]interface{}) {
			m["implementsServices"] = []interface{}{
				map[string]interface{}{"kind": "example/kind", "version": "v1", "methods": []string{"run"}},
			}
		}},
		{"third-party namespace uppercase", func(m map[string]interface{}) {
			m["implements"] = []interface{}{
				map[string]interface{}{"kind": "Foo/bar", "version": "v1", "operations": []string{"create"}},
			}
		}},
		{"official namespace without name", func(m map[string]interface{}) {
			m["subscriptions"] = []interface{}{
				map[string]interface{}{"event": "orion.io/", "version": "v1"},
			}
		}},
		{"kind without namespace", func(m map[string]interface{}) {
			m["implementsRelationships"] = []interface{}{
				map[string]interface{}{"kind": "/name", "version": "v1", "role": "source", "operations": []string{"create"}},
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

func TestValidatePluginManifestAcceptsThirdPartyNamespace(t *testing.T) {
	validator := NewValidator()
	manifest := map[string]interface{}{
		"apiVersion": "orion.io/v1",
		"pluginId":   "community",
		"name":       "Community",
		"version":    "1.0.0",
		"runtime":    map[string]interface{}{"protocol": "grpc", "protocolVersion": "v1"},
		"implements": []interface{}{
			map[string]interface{}{"kind": "community.example/analytics.pipeline", "version": "v1", "operations": []string{"run"}},
		},
		"implementsRelationships": []interface{}{
			map[string]interface{}{"kind": "community.example/analytics.binding", "version": "v1", "role": "source", "operations": []string{"create"}},
		},
	}
	if errors := validator.ValidatePluginManifest(manifest); len(errors) != 0 {
		t.Fatalf("valid third-party namespace rejected: %v", errors)
	}
}
