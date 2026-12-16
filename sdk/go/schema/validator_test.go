package schema

import (
	"strings"
	"testing"
)

const volumeSchema = `{
  "type": "object",
  "required": ["name"],
  "properties": {
    "name": {"type": "string"},
    "size": {"type": "integer", "minimum": 1}
  }
}`

func TestValidatorLoadsAndValidatesJSONSchema(t *testing.T) {
	validator := NewValidator()
	if err := validator.LoadSchema("volume", []byte(volumeSchema)); err != nil {
		t.Fatalf("load schema: %v", err)
	}

	if err := validator.Validate("volume", map[string]interface{}{"name": "data", "size": 10}); err != nil {
		t.Fatalf("unexpected validation error: %v", err)
	}
	if err := validator.Validate("volume", map[string]interface{}{"name": "data", "size": 0}); err == nil || !strings.Contains(err.Error(), "validation failed") {
		t.Fatalf("expected validation failure, got %v", err)
	}
	if err := validator.Validate("missing", map[string]interface{}{}); err == nil || !strings.Contains(err.Error(), "schema not found") {
		t.Fatalf("expected schema not found, got %v", err)
	}

	if err := validator.ValidateJSON("volume", []byte(`{"name":"data"}`)); err != nil {
		t.Fatalf("unexpected validation error: %v", err)
	}
	if err := validator.ValidateJSON("volume", []byte(`{`)); err == nil || !strings.Contains(err.Error(), "invalid JSON") {
		t.Fatalf("expected invalid JSON error, got %v", err)
	}
}

func TestValidatorLoadErrors(t *testing.T) {
	validator := NewValidator()
	if err := validator.LoadSchema("broken", []byte(`{`)); err == nil || !strings.Contains(err.Error(), "failed to load schema") {
		t.Fatalf("expected load error, got %v", err)
	}
	if err := validator.LoadSchema("invalid-type", []byte(`{"type":123}`)); err == nil || !strings.Contains(err.Error(), "failed to compile schema") {
		t.Fatalf("expected compile error, got %v", err)
	}
	if err := validator.LoadSchema("volume", []byte(volumeSchema)); err != nil {
		t.Fatalf("load schema: %v", err)
	}
	if err := validator.LoadSchema("volume", []byte(volumeSchema)); err == nil {
		t.Fatal("expected duplicate schema error")
	}
}

func TestValidatorLoadsSchemaFromYAML(t *testing.T) {
	validator := NewValidator()
	raw := []byte(`
type: object
required: [name]
properties:
  name:
    type: string
`)
	if err := validator.LoadSchemaFromYAML("yaml-volume", raw); err != nil {
		t.Fatalf("load YAML schema: %v", err)
	}
	if err := validator.Validate("yaml-volume", map[string]interface{}{"name": "data"}); err != nil {
		t.Fatalf("unexpected validation error: %v", err)
	}
	if err := validator.LoadSchemaFromYAML("broken", []byte("key: [unclosed")); err == nil || !strings.Contains(err.Error(), "failed to parse YAML") {
		t.Fatalf("expected YAML parse error, got %v", err)
	}
}

func TestValidationErrorFormatting(t *testing.T) {
	withPath := ValidationError{Path: "body.name", Message: "invalid type"}
	if got := withPath.Error(); got != "body.name: invalid type" {
		t.Fatalf("unexpected error string %q", got)
	}
	withoutPath := ValidationError{Message: "invalid value"}
	if got := withoutPath.Error(); got != "invalid value" {
		t.Fatalf("unexpected error string %q", got)
	}
}

func TestPathValidator(t *testing.T) {
	validator := NewPathValidator()
	validator.AddParam("id", `^[a-z0-9-]+$`)
	validator.AddParam("any", "")
	validator.AddRequired("id", "tenant")

	errors := validator.Validate(map[string]string{"id": "vol-1"})
	if len(errors) != 1 || errors[0].Message != "required parameter missing: tenant" {
		t.Fatalf("unexpected errors %#v", errors)
	}

	errors = validator.Validate(map[string]string{"id": "BAD ID", "tenant": ""})
	if len(errors) != 2 {
		t.Fatalf("expected required and format errors, got %#v", errors)
	}
	if errors[0].Path != "path" || errors[1].Path != "path.id" || !strings.Contains(errors[1].Message, "invalid format") {
		t.Fatalf("unexpected errors %#v", errors)
	}

	if errors := validator.Validate(map[string]string{"id": "vol-1", "tenant": "tenant-1", "any": "anything"}); len(errors) != 0 {
		t.Fatalf("expected no errors, got %#v", errors)
	}
}

func TestBodyValidatorValidation(t *testing.T) {
	validator := NewBodyValidator()
	if _, err := validator.ValidateBody([]byte(`{`)); err == nil {
		t.Fatal("expected invalid JSON error")
	}
	if _, err := validator.ValidateBody([]byte(`null`)); err == nil || !strings.Contains(err.Error(), "expected object") {
		t.Fatalf("expected object error, got %v", err)
	}
}

func TestBodyValidatorRequiredFields(t *testing.T) {
	validator := NewBodyValidator()
	validator.RequireFields("name", "size")

	errors, err := validator.ValidateBody([]byte(`{"name":"data"}`))
	if err != nil {
		t.Fatalf("validate body: %v", err)
	}
	if len(errors) != 1 || errors[0].Message != "required field missing: size" {
		t.Fatalf("unexpected errors %#v", errors)
	}

	errors, err = validator.ValidateBody([]byte(`{"name":"data","size":1}`))
	if err != nil || len(errors) != 0 {
		t.Fatalf("unexpected result errors=%#v err=%v", errors, err)
	}
}

func TestBodyValidatorDisallowUnknownFields(t *testing.T) {
	validator := NewBodyValidator()
	validator.SetDisallowUnknownFields(true)
	validator.AllowFields("name")
	validator.RequireFields("size")

	errors, err := validator.ValidateBody([]byte(`{"name":"data","size":1}`))
	if err != nil || len(errors) != 0 {
		t.Fatalf("unexpected result errors=%#v err=%v", errors, err)
	}

	errors, err = validator.ValidateBody([]byte(`{"name":"data","size":1,"extra":true}`))
	if err != nil {
		t.Fatalf("validate body: %v", err)
	}
	if len(errors) != 1 || errors[0].Path != "body.extra" || errors[0].Message != "field not allowed" {
		t.Fatalf("unexpected errors %#v", errors)
	}
}

func TestBodyValidatorAllowedFields(t *testing.T) {
	validator := NewBodyValidator()
	validator.AllowFields("name")

	errors, err := validator.ValidateBody([]byte(`{"name":"data","extra":true}`))
	if err != nil {
		t.Fatalf("validate body: %v", err)
	}
	if len(errors) != 1 || errors[0].Path != "body.extra" {
		t.Fatalf("unexpected errors %#v", errors)
	}

	open := NewBodyValidator()
	errors, err = open.ValidateBody([]byte(`{"anything":true}`))
	if err != nil || len(errors) != 0 {
		t.Fatalf("unexpected result errors=%#v err=%v", errors, err)
	}
}

func TestBodyValidatorFieldSchemas(t *testing.T) {
	schemas := NewValidator()
	if err := schemas.LoadSchema("count", []byte(`{"type":"integer","minimum":1}`)); err != nil {
		t.Fatalf("load schema: %v", err)
	}

	validator := NewBodyValidator()
	validator.AddFieldSchema("count", schemas.schemas["count"])

	errors, err := validator.ValidateBody([]byte(`{"count":2}`))
	if err != nil || len(errors) != 0 {
		t.Fatalf("unexpected result errors=%#v err=%v", errors, err)
	}

	errors, err = validator.ValidateBody([]byte(`{"count":0}`))
	if err != nil {
		t.Fatalf("validate body: %v", err)
	}
	if len(errors) != 1 || errors[0].Path != "body.count" {
		t.Fatalf("unexpected errors %#v", errors)
	}

	errors, err = validator.ValidateBody([]byte(`{"other":1}`))
	if err != nil || len(errors) != 0 {
		t.Fatalf("unexpected result errors=%#v err=%v", errors, err)
	}
}

func TestValidateURLPath(t *testing.T) {
	if err := ValidateURLPath("volumes", `^[a-z]+$`); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := ValidateURLPath("../etc", `.*`); err == nil || err.Error() != "unsafe path" {
		t.Fatalf("expected unsafe path, got %v", err)
	}
	if err := ValidateURLPath("bad\x00path", `.*`); err == nil || err.Error() != "unsafe path" {
		t.Fatalf("expected unsafe path, got %v", err)
	}
	if err := ValidateURLPath("%2e%2e", `.*`); err == nil || err.Error() != "unsafe path" {
		t.Fatalf("expected unsafe path, got %v", err)
	}
	if err := ValidateURLPath("a%2Fb", `.*`); err == nil || err.Error() != "unsafe path" {
		t.Fatalf("expected unsafe path, got %v", err)
	}
	if err := ValidateURLPath("%zz", `.*`); err == nil || !strings.Contains(err.Error(), "invalid escaped path") {
		t.Fatalf("expected invalid escape error, got %v", err)
	}
	if err := ValidateURLPath("volumes", `[`); err == nil || !strings.Contains(err.Error(), "invalid pattern") {
		t.Fatalf("expected invalid pattern error, got %v", err)
	}
	if err := ValidateURLPath("volumes", `^[0-9]+$`); err == nil || !strings.Contains(err.Error(), "does not match pattern") {
		t.Fatalf("expected pattern mismatch, got %v", err)
	}
}

func TestValidateURLParams(t *testing.T) {
	if err := ValidateURLParams("https://example.com/volumes?region=eu&tenant=t1", []string{"region", "tenant"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := ValidateURLParams("https://example.com/volumes?region=eu", []string{"region", "tenant"}); err == nil || !strings.Contains(err.Error(), "tenant") {
		t.Fatalf("expected missing parameter error, got %v", err)
	}
	if err := ValidateURLParams("://bad", nil); err == nil || !strings.Contains(err.Error(), "invalid URL") {
		t.Fatalf("expected invalid URL error, got %v", err)
	}
}

func TestJSONHelpers(t *testing.T) {
	object, err := MustBeJSONObject([]byte(`{"name":"data"}`))
	if err != nil || object["name"] != "data" {
		t.Fatalf("unexpected object %#v err %v", object, err)
	}
	if _, err := MustBeJSONObject([]byte(`[1,2]`)); err == nil || !strings.Contains(err.Error(), "expected JSON object") {
		t.Fatalf("expected object error, got %v", err)
	}

	array, err := MustBeJSONArray([]byte(`[1,2]`))
	if err != nil || len(array) != 2 {
		t.Fatalf("unexpected array %#v err %v", array, err)
	}
	if _, err := MustBeJSONArray([]byte(`{"a":1}`)); err == nil || !strings.Contains(err.Error(), "expected JSON array") {
		t.Fatalf("expected array error, got %v", err)
	}
}

func TestExtractField(t *testing.T) {
	data := map[string]interface{}{"a": map[string]interface{}{"b": "value"}}
	value, err := ExtractField(data, "a.b")
	if err != nil || value != "value" {
		t.Fatalf("unexpected result %#v err %v", value, err)
	}
	if _, err := ExtractField(data, "a.missing"); err == nil || !strings.Contains(err.Error(), "field not found") {
		t.Fatalf("expected missing field error, got %v", err)
	}
	if _, err := ExtractField(map[string]interface{}{"a": 1}, "a.b"); err == nil || !strings.Contains(err.Error(), "cannot index into") {
		t.Fatalf("expected type error, got %v", err)
	}
}

func TestGetType(t *testing.T) {
	if got := GetType(nil); got != "nil" {
		t.Fatalf("unexpected nil type %q", got)
	}
	if got := GetType("value"); got != "string" {
		t.Fatalf("unexpected type %q", got)
	}
	if got := GetType([]int{1}); got != "[]int" {
		t.Fatalf("unexpected type %q", got)
	}
}
