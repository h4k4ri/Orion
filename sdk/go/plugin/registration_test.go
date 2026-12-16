package plugin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func noopResource(context.Context, *ResourceRequest) (*ResourceResponse, error) {
	return &ResourceResponse{Success: true}, nil
}

func noopRelationship(context.Context, *RelationshipRequest) (*RelationshipResponse, error) {
	return &RelationshipResponse{Success: true}, nil
}

func noopService(context.Context, *ServiceRequest) (*ServiceResponse, error) {
	return &ServiceResponse{Success: true}, nil
}

func noopEvent(context.Context, *Event) error { return nil }

func noopWorkflow(context.Context, *WorkflowRequest) (*WorkflowResponse, error) {
	return &WorkflowResponse{Success: true}, nil
}

func TestContractRefs(t *testing.T) {
	if got := (ContractRef{Kind: "orion.io/storage.volume"}).String(); got != "orion.io/storage.volume" {
		t.Fatalf("unexpected ref string %q", got)
	}
	if got := (ContractRef{Kind: "orion.io/storage.volume", Version: "v2"}).String(); got != "orion.io/storage.volume@v2" {
		t.Fatalf("unexpected ref string %q", got)
	}
	ref := RelationshipRef{ContractRef: ContractRef{Kind: "orion.io/storage.attachment", Version: "v1"}, Role: "source"}
	if got := ref.String(); got != "orion.io/storage.attachment@v1#source" {
		t.Fatalf("unexpected relationship ref %q", got)
	}
}

func TestResourceRegistrationValidation(t *testing.T) {
	p := New(Config{ID: "test"})

	if err := p.Resource("", "v1").Handle("create", noopResource).Register(); err == nil {
		t.Fatal("expected kind error")
	}
	if err := p.Resource("kind", "").Handle("create", noopResource).Register(); err == nil {
		t.Fatal("expected version error")
	}
	if err := p.Resource("kind", "v1").Register(); err == nil {
		t.Fatal("expected operation error")
	}

	builder := p.Resource("kind", "v1").Handle("create", noopResource).AddCapability("snapshots", true)
	if err := builder.Register(); err != nil {
		t.Fatalf("register resource: %v", err)
	}
	if err := p.Resource("kind", "v1").Handle("create", noopResource).Register(); err == nil {
		t.Fatal("expected duplicate registration error")
	}

	handler, err := p.GetResourceHandler("kind", "v1")
	if err != nil {
		t.Fatalf("get resource handler: %v", err)
	}
	if handler.Capabilities["snapshots"] != true {
		t.Fatalf("unexpected capabilities %#v", handler.Capabilities)
	}
}

func TestRelationshipRegistrationValidation(t *testing.T) {
	p := New(Config{ID: "test"})

	if err := p.Relationship("", "source").Handle("attach", noopRelationship).Register(); err == nil {
		t.Fatal("expected kind error")
	}
	if err := p.Relationship("kind", "source").Version("").Handle("attach", noopRelationship).Register(); err == nil {
		t.Fatal("expected version error")
	}
	if err := p.Relationship("kind", "").Handle("attach", noopRelationship).Register(); err == nil {
		t.Fatal("expected role error")
	}
	if err := p.Relationship("kind", "source").Register(); err == nil {
		t.Fatal("expected operation error")
	}

	if err := p.Relationship("kind", "source").Handle("attach", noopRelationship).Register(); err != nil {
		t.Fatalf("register relationship: %v", err)
	}
	if err := p.Relationship("kind", "source").Handle("attach", noopRelationship).Register(); err == nil {
		t.Fatal("expected duplicate registration error")
	}
	if err := p.Relationship("kind", "target").Version("v2").Handle("detach", noopRelationship).Register(); err != nil {
		t.Fatalf("register second role: %v", err)
	}
}

func TestServiceRegistrationValidation(t *testing.T) {
	p := New(Config{ID: "test"})

	if err := p.Service("", "v1").Handle("call", noopService).Register(); err == nil {
		t.Fatal("expected kind error")
	}
	if err := p.Service("kind", "").Handle("call", noopService).Register(); err == nil {
		t.Fatal("expected version error")
	}
	if err := p.Service("kind", "v1").Register(); err == nil {
		t.Fatal("expected method error")
	}

	if err := p.Service("kind", "v1").Handle("call", noopService).Register(); err != nil {
		t.Fatalf("register service: %v", err)
	}
	if err := p.Service("kind", "v1").Handle("call", noopService).Register(); err == nil {
		t.Fatal("expected duplicate registration error")
	}
}

func TestEventRegistrationValidation(t *testing.T) {
	p := New(Config{ID: "test"})

	if err := p.Event("", "v1").Handle(noopEvent).Register(); err == nil {
		t.Fatal("expected event error")
	}
	if err := p.Event("kind", "").Handle(noopEvent).Register(); err == nil {
		t.Fatal("expected version error")
	}
	if err := p.Event("kind", "v1").Register(); err == nil {
		t.Fatal("expected handler error")
	}

	if err := p.Event("kind", "v1").Handle(noopEvent).Register(); err != nil {
		t.Fatalf("register event: %v", err)
	}
	if err := p.Event("kind", "v1").Handle(noopEvent).Register(); err == nil {
		t.Fatal("expected duplicate registration error")
	}
}

func TestWorkflowRegistrationValidation(t *testing.T) {
	p := New(Config{ID: "test"})

	if err := p.Workflow("", "v1").Handle("apply", noopWorkflow).Register(); err == nil {
		t.Fatal("expected kind error")
	}
	if err := p.Workflow("kind", "").Handle("apply", noopWorkflow).Register(); err == nil {
		t.Fatal("expected version error")
	}
	if err := p.Workflow("kind", "v1").Register(); err == nil {
		t.Fatal("expected operation error")
	}

	if err := p.Workflow("kind", "v1").Handle("apply", noopWorkflow).Register(); err != nil {
		t.Fatalf("register workflow: %v", err)
	}
	if err := p.Workflow("kind", "v1").Handle("apply", noopWorkflow).Register(); err == nil {
		t.Fatal("expected duplicate registration error")
	}
}

func TestResolveVersion(t *testing.T) {
	cases := []struct {
		name      string
		kind      string
		requested string
		versions  []string
		want      string
		wantErr   string
	}{
		{name: "explicit", kind: "k", requested: "v2", versions: []string{"v1", "v2"}, want: "v2"},
		{name: "explicit missing", kind: "k", requested: "v3", versions: []string{"v1"}, wantErr: "no handler registered for k version v3"},
		{name: "single version", kind: "k", versions: []string{"v9"}, want: "v9"},
		{name: "prefers v1", kind: "k", versions: []string{"v2", "v1"}, want: "v1"},
		{name: "ambiguous", kind: "k", versions: []string{"v2", "v3"}, wantErr: "ambiguous version for k"},
		{name: "no versions", kind: "k", wantErr: "no handler registered for k"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveVersion(tc.kind, tc.requested, tc.versions)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected error %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("unexpected result %q %v", got, err)
			}
		})
	}
}

func TestHandlerLookups(t *testing.T) {
	p := New(Config{ID: "test", Name: "Test", Version: "1.0.0"})
	if err := p.Resource("resource", "v2").Handle("create", noopResource).Register(); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := p.Resource("resource", "v3").Handle("create", noopResource).Register(); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := p.Relationship("relationship", "source").Handle("attach", noopRelationship).Register(); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := p.Service("service", "v1").Handle("call", noopService).Register(); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := p.Event("event", "v1").Handle(noopEvent).Register(); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := p.Workflow("workflow", "v1").Handle("apply", noopWorkflow).Register(); err != nil {
		t.Fatalf("register: %v", err)
	}

	if _, err := p.GetResourceHandler("resource", ""); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("expected ambiguous version, got %v", err)
	}
	if _, err := p.GetResourceHandler("resource", "v2"); err != nil {
		t.Fatalf("get resource: %v", err)
	}
	if _, err := p.GetResourceHandler("unknown", ""); err == nil {
		t.Fatal("expected missing resource error")
	}

	if _, err := p.GetRelationshipHandler("relationship", "", "source"); err != nil {
		t.Fatalf("get relationship: %v", err)
	}
	if _, err := p.GetRelationshipHandler("relationship", "", "target"); err == nil {
		t.Fatal("expected missing relationship error")
	}

	if _, err := p.GetServiceHandler("service", ""); err != nil {
		t.Fatalf("get service: %v", err)
	}
	if _, err := p.GetServiceHandler("missing", ""); err == nil {
		t.Fatal("expected missing service error")
	}

	if _, err := p.GetEventHandler("event", ""); err != nil {
		t.Fatalf("get event: %v", err)
	}
	if _, err := p.GetEventHandler("missing", ""); err == nil {
		t.Fatal("expected missing event error")
	}

	if _, err := p.GetWorkflowHandler("workflow", ""); err != nil {
		t.Fatalf("get workflow: %v", err)
	}
	if _, err := p.GetWorkflowHandler("missing", ""); err == nil {
		t.Fatal("expected missing workflow error")
	}

	if !p.HasRelationship("relationship", "") || !p.HasRelationship("relationship", "v1") {
		t.Fatal("expected relationship to be reported as present")
	}
	if p.HasRelationship("relationship", "v2") || p.HasRelationship("other", "") {
		t.Fatal("expected relationship not to match")
	}

	if p.GetConfig().ID != "test" {
		t.Fatalf("unexpected config %+v", p.GetConfig())
	}
	if len(p.ListResources()) != 2 || len(p.ListRelationships()) != 1 || len(p.ListServices()) != 1 || len(p.ListEvents()) != 1 || len(p.ListWorkflows()) != 1 {
		t.Fatal("unexpected handler listings")
	}
}

func TestManifestIncludesEverySection(t *testing.T) {
	p := New(Config{ID: "plugin-1", Name: "Plugin", Version: "2.0.0", Vendor: "Orion"})
	_ = p.Resource("resource", "v1").Handle("create", noopResource).AddCapability("snapshots", true).Register()
	_ = p.Relationship("relationship", "source").Handle("attach", noopRelationship).Register()
	_ = p.Service("service", "v1").Handle("call", noopService).Register()
	_ = p.Event("event", "v1").Handle(noopEvent).Register()
	_ = p.Workflow("workflow", "v1").Handle("apply", noopWorkflow).Register()
	p.Requires("required", "v1").
		Permission("storage:write", "storage:read").
		Publishes("published", "v1").
		Configuration(map[string]interface{}{"type": "object"}).
		Persistence(map[string]interface{}{"mode": "managed"}).
		Compatibility("runtime-b", "runtime-a").
		Execution(map[string]interface{}{"isolation": "process"}).
		Endpoint(map[string]interface{}{"type": "http", "port": 8080}).
		Endpoint(map[string]interface{}{"type": "grpc", "port": 9090}).
		Lifecycle(map[string]interface{}{"init": "on_start"})

	manifest := p.Manifest()
	if manifest["apiVersion"] != "orion.io/v1" || manifest["pluginId"] != "plugin-1" {
		t.Fatalf("unexpected manifest header %#v", manifest)
	}
	if len(manifest["implements"].([]interface{})) != 1 ||
		len(manifest["implementsRelationships"].([]interface{})) != 1 ||
		len(manifest["implementsServices"].([]interface{})) != 1 ||
		len(manifest["subscriptions"].([]interface{})) != 1 ||
		len(manifest["implementsWorkflows"].([]interface{})) != 1 {
		t.Fatal("expected every registration section to be populated")
	}
	if len(manifest["requires"].([]interface{})) != 1 || len(manifest["publishes"].([]interface{})) != 1 {
		t.Fatal("expected requires and publishes to be populated")
	}
	permissions := manifest["permissions"].([]interface{})
	if len(permissions) != 2 || permissions[0] != "storage:read" || permissions[1] != "storage:write" {
		t.Fatalf("permissions are not sorted: %#v", permissions)
	}
	compatibility := manifest["compatibility"].([]string)
	if len(compatibility) != 2 || compatibility[0] != "runtime-a" {
		t.Fatalf("compatibility is not sorted: %#v", compatibility)
	}
	if manifest["configuration"] == nil || manifest["persistence"] == nil || manifest["execution"] == nil || manifest["lifecycle"] == nil {
		t.Fatal("expected optional sections to be present")
	}
	if len(manifest["endpoints"].([]interface{})) != 2 {
		t.Fatalf("unexpected endpoints %#v", manifest["endpoints"])
	}

	provides := manifest["provides"].([]interface{})
	types := make(map[string]int)
	for _, entry := range provides {
		types[entry.(map[string]interface{})["type"].(string)]++
	}
	for _, want := range []string{"resource", "relationship", "service", "workflow"} {
		if types[want] != 1 {
			t.Fatalf("unexpected provides %#v", provides)
		}
	}

	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("manifest is not serializable: %v", err)
	}
	if !strings.Contains(string(data), `"provides"`) {
		t.Fatalf("manifest is missing provides: %s", data)
	}
}

func TestManifestBuilderSkipsInvalidEntries(t *testing.T) {
	builder := &ManifestBuilder{manifest: map[string]interface{}{
		"implements":              []interface{}{"not-a-map"},
		"implementsRelationships": []interface{}{"not-a-map"},
		"implementsServices":      []interface{}{"not-a-map"},
		"implementsWorkflows":     []interface{}{"not-a-map"},
	}}
	builder.Build()
	if provides := builder.manifest["provides"].([]interface{}); len(provides) != 0 {
		t.Fatalf("expected no provides, got %#v", provides)
	}
}

func TestManifestJSONAndWriteErrors(t *testing.T) {
	builder := NewManifest(Config{ID: "plugin"})
	if _, err := builder.ManifestJSON(); err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}

	broken := &ManifestBuilder{manifest: map[string]interface{}{"bad": func() {}}}
	if _, err := broken.ManifestJSON(); err == nil {
		t.Fatal("expected marshal error")
	}
	if err := broken.WriteManifest(filepath.Join(t.TempDir(), "manifest.json")); err == nil {
		t.Fatal("expected write error for unencodable manifest")
	}
	if err := broken.WriteManifest(""); err == nil {
		t.Fatal("expected error for empty path")
	}

	dir := t.TempDir()
	filePath := filepath.Join(dir, "file")
	if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if err := NewManifest(Config{ID: "plugin"}).WriteManifest(filepath.Join(filePath, "manifest.json")); err == nil {
		t.Fatal("expected directory creation error")
	}

	validPath := filepath.Join(dir, "nested", "manifest.json")
	if err := NewManifest(Config{ID: "plugin"}).WriteManifest(validPath); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if _, err := os.Stat(validPath); err != nil {
		t.Fatalf("expected manifest file: %v", err)
	}
}

func TestManifestBuilderSetters(t *testing.T) {
	builder := NewManifest(Config{ID: "plugin"}).
		AddResource("resource", "v1", []string{"create"}, map[string]interface{}{"snapshots": true}).
		AddRelationship("relationship", "v1", "source", []string{"attach"}).
		AddService("service", "v1", []string{"call"}).
		AddSubscription("event", "v1").
		AddWorkflow("workflow", "v1", []string{"apply"}).
		AddRequire("required", "v1").
		AddPermission("storage:read").
		AddPublish("published", "v1").
		SetConfiguration(map[string]interface{}{"type": "object"}).
		SetPersistence(map[string]interface{}{"mode": "managed"}).
		SetCompatibility([]string{"v1"}).
		SetExecution(map[string]interface{}{"isolation": "process"}).
		AddEndpoint(map[string]interface{}{"type": "http"}).
		SetLifecycle(map[string]interface{}{"init": "on_start"})

	manifest := builder.Build()
	for _, key := range []string{
		"implements", "implementsRelationships", "implementsServices", "subscriptions",
		"implementsWorkflows", "requires", "permissions", "publishes", "configuration",
		"persistence", "compatibility", "execution", "endpoints", "lifecycle", "provides",
	} {
		if _, ok := manifest[key]; !ok {
			t.Fatalf("manifest is missing %q", key)
		}
	}
}
