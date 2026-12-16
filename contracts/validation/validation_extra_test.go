package validation

import (
	"strings"
	"testing"
)

func TestValidationErrorFormatting(t *testing.T) {
	err := ValidationError{Field: "kind", Message: "is required"}
	if got, want := err.Error(), "kind: is required"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}

func errorField(errors []ValidationError, field string) (ValidationError, bool) {
	for _, e := range errors {
		if e.Field == field {
			return e, true
		}
	}
	return ValidationError{}, false
}

func TestValidatePluginManifestRequiresManifest(t *testing.T) {
	validator := NewValidator()
	cases := []struct {
		name     string
		manifest interface{}
	}{
		{"nil manifest", nil},
		{"typed nil pointer", (*struct{ PluginID string })(nil)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errors := validator.ValidatePluginManifest(tc.manifest)
			if len(errors) != 1 || errors[0].Field != "manifest" {
				t.Fatalf("errors = %v, want a single manifest error", errors)
			}
			if !strings.Contains(errors[0].Message, "manifest is required") {
				t.Errorf("message = %q, want manifest is required", errors[0].Message)
			}
		})
	}
}

func TestValidatePluginManifestRejectsUnencodableManifest(t *testing.T) {
	errors := NewValidator().ValidatePluginManifest(make(chan int))
	if len(errors) != 1 || errors[0].Field != "manifest" {
		t.Fatalf("errors = %v, want a single manifest error", errors)
	}
	if !strings.Contains(errors[0].Message, "cannot encode manifest") {
		t.Errorf("message = %q, want cannot encode manifest", errors[0].Message)
	}
}

func TestValidatePluginManifestRejectsNonObjectManifest(t *testing.T) {
	errors := NewValidator().ValidatePluginManifest([]string{"plugin"})
	if len(errors) != 1 || errors[0].Field != "manifest" {
		t.Fatalf("errors = %v, want a single manifest error", errors)
	}
	if !strings.Contains(errors[0].Message, "invalid manifest") {
		t.Errorf("message = %q, want invalid manifest", errors[0].Message)
	}
}

func TestValidatePluginManifestReportsInvalidFields(t *testing.T) {
	base := func() map[string]interface{} {
		return map[string]interface{}{
			"apiVersion": "orion.io/v1",
			"pluginId":   "example",
			"name":       "Example",
			"version":    "1.0.0",
			"runtime":    map[string]interface{}{"protocol": "grpc", "protocolVersion": "v1"},
		}
	}
	cases := []struct {
		name   string
		field  string
		mutate func(map[string]interface{})
	}{
		{"missing pluginId", "pluginId", func(m map[string]interface{}) { delete(m, "pluginId") }},
		{"missing name", "name", func(m map[string]interface{}) { delete(m, "name") }},
		{"missing version", "version", func(m map[string]interface{}) { delete(m, "version") }},
		{"unsupported apiVersion", "apiVersion", func(m map[string]interface{}) {
			m["apiVersion"] = "orion.io/v2"
		}},
		{"unsupported runtime protocol", "runtime.protocol", func(m map[string]interface{}) {
			m["runtime"] = map[string]interface{}{"protocol": "http", "protocolVersion": "v1"}
		}},
		{"unsupported runtime protocolVersion", "runtime.protocolVersion", func(m map[string]interface{}) {
			m["runtime"] = map[string]interface{}{"protocol": "grpc", "protocolVersion": "v2"}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manifest := base()
			tc.mutate(manifest)
			errors := NewValidator().ValidatePluginManifest(manifest)
			if _, ok := errorField(errors, tc.field); !ok {
				t.Fatalf("errors = %v, want one for field %q", errors, tc.field)
			}
		})
	}
}

func TestValidatePluginManifestRejectsIncompleteSections(t *testing.T) {
	base := func() map[string]interface{} {
		return map[string]interface{}{
			"pluginId": "example",
			"name":     "Example",
			"version":  "1.0.0",
		}
	}
	cases := []struct {
		name   string
		field  string
		mutate func(map[string]interface{})
	}{
		{"implementation without kind", "implements[0].kind", func(m map[string]interface{}) {
			m["implements"] = []interface{}{
				map[string]interface{}{"version": "v1", "operations": []string{"create"}},
			}
		}},
		{"implementation without operations", "implements[0].operations", func(m map[string]interface{}) {
			m["implements"] = []interface{}{
				map[string]interface{}{"kind": "orion.io/storage.volume", "version": "v1", "operations": []string{}},
			}
		}},
		{"unknown official resource kind", "implements[0]", func(m map[string]interface{}) {
			m["implements"] = []interface{}{
				map[string]interface{}{"kind": "orion.io/unknown.thing", "version": "v1", "operations": []string{"create"}},
			}
		}},
		{"relationship without role", "implementsRelationships[0].role", func(m map[string]interface{}) {
			m["implementsRelationships"] = []interface{}{
				map[string]interface{}{"kind": "orion.io/storage.attachment", "version": "v1", "role": "middle", "operations": []string{"create"}},
			}
		}},
		{"relationship without operations", "implementsRelationships[0].operations", func(m map[string]interface{}) {
			m["implementsRelationships"] = []interface{}{
				map[string]interface{}{"kind": "orion.io/storage.attachment", "version": "v1", "role": "source", "operations": []string{}},
			}
		}},
		{"relationship with unsupported version", "implementsRelationships[0]", func(m map[string]interface{}) {
			m["implementsRelationships"] = []interface{}{
				map[string]interface{}{"kind": "orion.io/storage.attachment", "version": "v2", "role": "source", "operations": []string{"create"}},
			}
		}},
		{"subscription without event", "subscriptions[0].event", func(m map[string]interface{}) {
			m["subscriptions"] = []interface{}{
				map[string]interface{}{"version": "v1"},
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manifest := base()
			tc.mutate(manifest)
			errors := NewValidator().ValidatePluginManifest(manifest)
			if _, ok := errorField(errors, tc.field); !ok {
				t.Fatalf("errors = %v, want one for field %q", errors, tc.field)
			}
		})
	}
}

func TestValidatePluginManifestRejectsMalformedKindNames(t *testing.T) {
	base := func() map[string]interface{} {
		return map[string]interface{}{
			"pluginId": "example",
			"name":     "Example",
			"version":  "1.0.0",
		}
	}
	for _, kind := range []string{
		"community.example/BadName",
		"community.example/analytics.Pipeline",
		"community.example/analytics_pipeline",
	} {
		manifest := base()
		manifest["implements"] = []interface{}{
			map[string]interface{}{"kind": kind, "version": "v1", "operations": []string{"create"}},
		}
		errors := NewValidator().ValidatePluginManifest(manifest)
		if _, ok := errorField(errors, "implements[0]"); !ok {
			t.Errorf("kind %q was accepted: %v", kind, errors)
		}
	}
}

func TestValidateResourceSpecRejectsUnknownOfficialKind(t *testing.T) {
	validator := NewValidator()
	err := validator.ValidateResourceSpec("orion.io/unknown.thing", "v1")
	if err == nil || !strings.Contains(err.Error(), "unknown resource kind") {
		t.Fatalf("error = %v, want unknown resource kind", err)
	}
	if err := validator.ValidateResourceSpec("community.example/analytics.pipeline", "v1"); err != nil {
		t.Errorf("third-party resource kind rejected: %v", err)
	}
}

func TestValidateRelationshipSpecRejectsUnknownOfficialKind(t *testing.T) {
	validator := NewValidator()
	err := validator.ValidateRelationshipSpec("orion.io/unknown.binding", "v1")
	if err == nil || !strings.Contains(err.Error(), "unknown relationship kind") {
		t.Fatalf("error = %v, want unknown relationship kind", err)
	}
	if err := validator.ValidateRelationshipSpec("community.example/analytics.binding", "v1"); err != nil {
		t.Errorf("third-party relationship kind rejected: %v", err)
	}
	if err := validator.ValidateRelationshipSpec("orion.io/storage.attachment", "v1"); err != nil {
		t.Errorf("official relationship kind rejected: %v", err)
	}
}
