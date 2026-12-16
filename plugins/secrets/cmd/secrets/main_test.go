package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"regexp"
	"strings"
	"testing"

	"github.com/horizon/orion/plugins/secrets/secrets"
	"github.com/horizon/orion/plugins/secrets/store"
	"github.com/horizon/orion/sdk/go/plugin"
)

// stringsOf reads a manifest list of strings, which the SDK keeps as []string
// in the built manifest and as []interface{} after a JSON round trip.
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

// TestRegisterDeclaresEveryContract asserts the manifest carries the official
// contracts of the plugin.
func TestRegisterDeclaresEveryContract(t *testing.T) {
	t.Setenv(DatabaseEnv, "")
	p := newPlugin()
	if err := register(p); err != nil {
		t.Fatalf("register: %v", err)
	}
	manifest := p.Manifest()

	resources, ok := manifest["implements"].([]interface{})
	if !ok || len(resources) != 1 {
		t.Fatalf("implements = %v, want exactly one resource", manifest["implements"])
	}
	resource := resources[0].(map[string]interface{})
	if resource["kind"] != secrets.ResourceSecretKind || resource["version"] != secrets.ContractVersion {
		t.Fatalf("resource = %+v, want %s@%s", resource, secrets.ResourceSecretKind, secrets.ContractVersion)
	}
	ops := stringsOf(t, resource["operations"])
	if len(ops) != 2 || ops[0] != "create" || ops[1] != "delete" {
		t.Fatalf("operations = %v, want [create delete]", ops)
	}

	services, ok := manifest["implementsServices"].([]interface{})
	if !ok || len(services) != 1 {
		t.Fatalf("implementsServices = %v, want exactly one service", manifest["implementsServices"])
	}
	service := services[0].(map[string]interface{})
	if service["kind"] != secrets.ServiceManagerKind || service["version"] != secrets.ContractVersion {
		t.Fatalf("service = %+v, want %s@%s", service, secrets.ServiceManagerKind, secrets.ContractVersion)
	}
	methods := stringsOf(t, service["methods"])
	if len(methods) != 1 || methods[0] != "accessSecret" {
		t.Fatalf("methods = %v, want [accessSecret]", methods)
	}

	publishes, ok := manifest["publishes"].([]interface{})
	if !ok || len(publishes) != 1 {
		t.Fatalf("publishes = %v, want exactly the secret.rotated event", manifest["publishes"])
	}
	published := publishes[0].(map[string]interface{})
	if published["event"] != secrets.EventRotatedKind || published["version"] != secrets.ContractVersion {
		t.Fatalf("published = %+v, want %s@%s", published, secrets.EventRotatedKind, secrets.ContractVersion)
	}

	persistence, ok := manifest["persistence"].(map[string]interface{})
	if !ok || persistence["namespace"] != "secrets" || persistence["mode"] != "managed" {
		t.Fatalf("persistence = %v, want managed/secrets", manifest["persistence"])
	}
}

func TestRegisterRejectsDuplicate(t *testing.T) {
	t.Setenv(DatabaseEnv, "")
	p := newPlugin()
	if err := register(p); err != nil {
		t.Fatalf("first register: %v", err)
	}
	err := register(p)
	if err == nil {
		t.Fatal("duplicate register must fail")
	}
	if !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate register error = %v, want a duplicate registration error", err)
	}
}

func TestPluginHandlersRoundTrip(t *testing.T) {
	t.Setenv(DatabaseEnv, "")
	ctx := context.Background()
	p := newPlugin()
	if err := register(p); err != nil {
		t.Fatalf("register: %v", err)
	}

	resource, err := p.GetResourceHandler(secrets.ResourceSecretKind, secrets.ContractVersion)
	if err != nil {
		t.Fatalf("GetResourceHandler: %v", err)
	}
	if resource.Ops["create"] == nil || resource.Ops["delete"] == nil {
		t.Fatalf("operations = %v, want create and delete", resource.Ops)
	}

	created, err := resource.Ops["create"](ctx, &plugin.ResourceRequest{
		RequestID: "req-1", Operation: "create",
		Payload: []byte(`{"name":"db-password","projectId":"proj-1","value":"first-value"}`),
	})
	if err != nil || !created.Success {
		t.Fatalf("create = %+v, %v", created, err)
	}
	var first map[string]interface{}
	if err := json.Unmarshal(created.Result, &first); err != nil {
		t.Fatalf("create result: %v", err)
	}
	if len(first) != 3 || first["version"] != "v1" || first["name"] != "db-password" || first["projectId"] != "proj-1" {
		t.Fatalf("create result = %v, want name/projectId/version only", first)
	}
	if strings.Contains(string(created.Result), "first-value") {
		t.Fatalf("create response leaks the value: %s", created.Result)
	}

	listed, err := activeStore.List(ctx, "proj-1")
	if err != nil || len(listed) != 1 {
		t.Fatalf("List = %+v, %v", listed, err)
	}
	if !regexp.MustCompile(`^secret-[0-9a-f]{8}$`).MatchString(listed[0].ID) {
		t.Fatalf("stored id = %q, want secret-<8hex>", listed[0].ID)
	}

	rotated, err := resource.Ops["create"](ctx, &plugin.ResourceRequest{
		RequestID: "req-2", Operation: "create",
		Payload: []byte(`{"name":"db-password","projectId":"proj-1","value":"second-value"}`),
	})
	if err != nil || !rotated.Success {
		t.Fatalf("rotate create = %+v, %v", rotated, err)
	}
	var second map[string]interface{}
	if err := json.Unmarshal(rotated.Result, &second); err != nil {
		t.Fatalf("rotation result: %v", err)
	}
	if second["version"] != "v2" {
		t.Fatalf("rotation version = %v, want v2", second["version"])
	}
	rotationLog, ok := activeStore.(interface{ Rotations() []store.Rotation })
	if !ok {
		t.Fatalf("store %T does not expose rotation records", activeStore)
	}
	rotations := rotationLog.Rotations()
	if len(rotations) != 1 || rotations[0].Version != "v2" || rotations[0].PreviousVersion != "v1" {
		t.Fatalf("rotations = %+v, want one v1 -> v2 record", rotations)
	}

	service, err := p.GetServiceHandler(secrets.ServiceManagerKind, secrets.ContractVersion)
	if err != nil {
		t.Fatalf("GetServiceHandler: %v", err)
	}
	access := service.Ops["accessSecret"]
	if access == nil {
		t.Fatal("accessSecret method is not registered")
	}
	accessed, err := access(ctx, &plugin.ServiceRequest{
		RequestID: "req-3", Method: "accessSecret",
		Payload: []byte(`{"name":"db-password","projectId":"proj-1"}`),
	})
	if err != nil || !accessed.Success {
		t.Fatalf("accessSecret = %+v, %v", accessed, err)
	}
	var value struct {
		Name      string `json:"name"`
		ProjectID string `json:"projectId"`
		Value     string `json:"value"`
		Version   string `json:"version"`
	}
	if err := json.Unmarshal(accessed.Result, &value); err != nil {
		t.Fatalf("accessSecret result: %v", err)
	}
	if value.Value != "second-value" || value.Version != "v2" ||
		value.Name != "db-password" || value.ProjectID != "proj-1" {
		t.Fatalf("accessSecret = %+v, want the rotated value and version", value)
	}
	var fields map[string]interface{}
	if err := json.Unmarshal(accessed.Result, &fields); err != nil {
		t.Fatalf("accessSecret decode: %v", err)
	}
	for key := range fields {
		switch key {
		case "name", "projectId", "value", "version":
		default:
			t.Fatalf("accessSecret exposes non-contract field %q: %s", key, accessed.Result)
		}
	}

	missing, err := access(ctx, &plugin.ServiceRequest{
		RequestID: "req-4", Method: "accessSecret",
		Payload: []byte(`{"name":"missing","projectId":"proj-1"}`),
	})
	if err != nil {
		t.Fatalf("accessSecret(missing): %v", err)
	}
	if missing.Success || missing.Error == nil || missing.Error.Code != "NOT_FOUND" {
		t.Fatalf("accessSecret(missing) = %+v, want NOT_FOUND", missing)
	}

	deleted, err := resource.Ops["delete"](ctx, &plugin.ResourceRequest{
		RequestID: "req-5", Operation: "delete",
		Payload: []byte(`{"name":"db-password","projectId":"proj-1"}`),
	})
	if err != nil || !deleted.Success {
		t.Fatalf("delete = %+v, %v", deleted, err)
	}
	afterDelete, err := access(ctx, &plugin.ServiceRequest{
		RequestID: "req-6", Method: "accessSecret",
		Payload: []byte(`{"name":"db-password","projectId":"proj-1"}`),
	})
	if err != nil {
		t.Fatalf("accessSecret after delete: %v", err)
	}
	if afterDelete.Success || afterDelete.Error == nil || afterDelete.Error.Code != "NOT_FOUND" {
		t.Fatalf("accessSecret after delete = %+v, want NOT_FOUND", afterDelete)
	}
}

func TestRegisterFailsWhenTheStoreCannotOpen(t *testing.T) {
	t.Setenv(DatabaseEnv, "postgres://%zz@localhost/db")
	if err := register(newPlugin()); err == nil {
		t.Fatal("register with an unusable DatabaseEnv must fail")
	}
}

func TestWireReportsDuplicateServiceRegistration(t *testing.T) {
	p := newPlugin()
	noop := func(context.Context, *plugin.ServiceRequest) (*plugin.ServiceResponse, error) {
		return &plugin.ServiceResponse{Success: true}, nil
	}
	if err := p.Service(secrets.ServiceManagerKind, secrets.ContractVersion).
		Handle("accessSecret", noop).
		Register(); err != nil {
		t.Fatalf("pre-register service: %v", err)
	}

	err := wire(p, store.NewMemory())
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("wire = %v, want a duplicate registration error", err)
	}
}

func TestRunFailsWhenThePluginCannotListen(t *testing.T) {
	t.Setenv(DatabaseEnv, "")
	t.Setenv("ORION_PLUGIN_ENDPOINT", "missing-port")
	err := run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "Failed to serve") {
		t.Fatalf("run = %v, want a serve failure", err)
	}
	if activeStore == nil {
		t.Fatal("run must open the store before serving")
	}
}

type closeErrorStore struct{ store.Store }

func (closeErrorStore) Close() error { return errors.New("close failed") }

func TestCloseStoreLogsFailures(t *testing.T) {
	previous := activeStore
	activeStore = closeErrorStore{Store: store.NewMemory()}
	t.Cleanup(func() { activeStore = previous })

	var buffer bytes.Buffer
	previousOutput := log.Writer()
	log.SetOutput(&buffer)
	t.Cleanup(func() { log.SetOutput(previousOutput) })

	closeStore()

	if !strings.Contains(buffer.String(), "close failed") {
		t.Fatalf("close failure was not logged: %q", buffer.String())
	}
}
