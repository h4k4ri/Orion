package validation

import "testing"

// TestBillingKindsAreKnown checks that the billing contracts added to the
// official specs are accepted by the manifest validator.
func TestBillingKindsAreKnown(t *testing.T) {
	validator := NewValidator()

	if err := validator.ValidateResourceSpec("orion.io/billing.account", "v1"); err != nil {
		t.Errorf("billing.account@v1 should be a known resource kind: %v", err)
	}
	if err := validator.ValidateResourceSpec("orion.io/billing.account", "v2"); err == nil {
		t.Error("billing.account@v2 should be rejected")
	}
	for _, kind := range []string{"orion.io/billing.metering", "orion.io/billing.invoice", "orion.io/billing.report"} {
		if err := validator.ValidateServiceSpec(kind, "v1"); err != nil {
			t.Errorf("%s@v1 should be a known service kind: %v", kind, err)
		}
	}
}

// TestBillingPluginManifestIsValid validates the shape of a manifest declaring
// the billing resource, the three billing services and the event
// subscriptions.
func TestBillingPluginManifestIsValid(t *testing.T) {
	validator := NewValidator()
	manifest := map[string]interface{}{
		"apiVersion": "orion.io/v1",
		"pluginId":   "billing-plugin",
		"name":       "Billing",
		"version":    "1.0.0",
		"runtime":    map[string]interface{}{"protocol": "grpc", "protocolVersion": "v1"},
		"implements": []interface{}{
			map[string]interface{}{"kind": "orion.io/billing.account", "version": "v1", "operations": []string{"create", "delete"}},
		},
		"implementsServices": []interface{}{
			map[string]interface{}{"kind": "orion.io/billing.metering", "version": "v1", "methods": []string{"recordUsage"}},
			map[string]interface{}{"kind": "orion.io/billing.invoice", "version": "v1", "methods": []string{"issueInvoice", "getInvoice"}},
			map[string]interface{}{"kind": "orion.io/billing.report", "version": "v1", "methods": []string{"getProjectCosts", "getCostBreakdown"}},
		},
		"subscriptions": []interface{}{
			map[string]interface{}{"event": "orion.io/resource.created", "version": "v1"},
			map[string]interface{}{"event": "orion.io/usage.recorded", "version": "v1"},
		},
	}
	if errors := validator.ValidatePluginManifest(manifest); len(errors) != 0 {
		t.Fatalf("billing manifest rejected: %v", errors)
	}
}
