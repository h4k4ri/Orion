package conformance

import (
	"context"
	"testing"

	"github.com/horizon/orion/sdk/go/plugin"
)

// TestDuplicateRegistrationRejected proves that registering the same contract
// reference twice fails instead of silently overwriting the first handler.
func TestDuplicateRegistrationRejected(t *testing.T) {
	p := plugin.New(plugin.Config{ID: "dup", Name: "Dup", Version: "1.0.0", Vendor: "Orion"})

	if err := p.Resource("orion.io/storage.volume", "v1").
		Handle("create", noopResource).
		Register(); err != nil {
		t.Fatalf("first resource registration failed: %v", err)
	}
	if err := p.Resource("orion.io/storage.volume", "v1").
		Handle("delete", noopResource).
		Register(); err == nil {
		t.Fatal("duplicate resource registration must return an error")
	}

	if err := p.Relationship("orion.io/storage.attachment", "source").
		Handle("prepare", noopRelationship).
		Register(); err != nil {
		t.Fatalf("first relationship registration failed: %v", err)
	}
	if err := p.Relationship("orion.io/storage.attachment", "source").
		Handle("release", noopRelationship).
		Register(); err == nil {
		t.Fatal("duplicate relationship registration must return an error")
	}

	if err := p.Service("orion.io/billing.report", "v1").
		Handle("getCosts", noopService).
		Register(); err != nil {
		t.Fatalf("first service registration failed: %v", err)
	}
	if err := p.Service("orion.io/billing.report", "v1").
		Handle("getUsage", noopService).
		Register(); err == nil {
		t.Fatal("duplicate service registration must return an error")
	}
}

// TestMultipleContractVersionsCoexist proves that a plugin can register two
// versions of the same kind without overwriting either handler.
func TestMultipleContractVersionsCoexist(t *testing.T) {
	p := plugin.New(plugin.Config{ID: "versions", Name: "Versions", Version: "1.0.0", Vendor: "Orion"})

	if err := p.Resource("orion.io/storage.volume", "v1").
		Handle("create", noopResource).
		Register(); err != nil {
		t.Fatalf("register v1: %v", err)
	}
	if err := p.Resource("orion.io/storage.volume", "v2").
		Handle("create", noopResource).
		Register(); err != nil {
		t.Fatalf("register v2: %v", err)
	}

	v1, err := p.GetResourceHandler("orion.io/storage.volume", "v1")
	if err != nil || v1.Version != "v1" {
		t.Fatalf("lookup v1 failed: handler=%v err=%v", v1, err)
	}
	v2, err := p.GetResourceHandler("orion.io/storage.volume", "v2")
	if err != nil || v2.Version != "v2" {
		t.Fatalf("lookup v2 failed: handler=%v err=%v", v2, err)
	}

	// Legacy lookup without version keeps working while v1 exists.
	legacy, err := p.GetResourceHandler("orion.io/storage.volume", "")
	if err != nil || legacy.Version != "v1" {
		t.Fatalf("legacy lookup should prefer v1: handler=%v err=%v", legacy, err)
	}

	if _, err := p.GetResourceHandler("orion.io/storage.volume", "v9"); err == nil {
		t.Fatal("lookup for an unregistered version must fail")
	}
}

// TestBothRelationshipRolesCoexist proves that a plugin can implement both
// sides of the same relationship kind.
func TestBothRelationshipRolesCoexist(t *testing.T) {
	p := plugin.New(plugin.Config{ID: "roles", Name: "Roles", Version: "1.0.0", Vendor: "Orion"})

	if err := p.Relationship("orion.io/storage.attachment", "source").
		Handle("prepare", noopRelationship).
		Register(); err != nil {
		t.Fatalf("register source: %v", err)
	}
	if err := p.Relationship("orion.io/storage.attachment", "target").
		Handle("attach", noopRelationship).
		Register(); err != nil {
		t.Fatalf("register target: %v", err)
	}

	source, err := p.GetRelationshipHandler("orion.io/storage.attachment", "", "source")
	if err != nil || source.Role != "source" {
		t.Fatalf("source lookup failed: handler=%v err=%v", source, err)
	}
	target, err := p.GetRelationshipHandler("orion.io/storage.attachment", "", "target")
	if err != nil || target.Role != "target" {
		t.Fatalf("target lookup failed: handler=%v err=%v", target, err)
	}

	if len(p.ListRelationships()) != 2 {
		t.Fatalf("expected both relationship sides, got %d", len(p.ListRelationships()))
	}
}

// TestRelationshipManifestUsesRegisteredVersion proves that the manifest no
// longer hardcodes relationship version v1.
func TestRelationshipManifestUsesRegisteredVersion(t *testing.T) {
	p := plugin.New(plugin.Config{ID: "relver", Name: "RelVer", Version: "1.0.0", Vendor: "Orion"})

	if err := p.Relationship("orion.io/storage.attachment", "source").
		Version("v2").
		Handle("prepare", noopRelationship).
		Register(); err != nil {
		t.Fatalf("register: %v", err)
	}

	manifest := p.Manifest()
	relationships := manifest["implementsRelationships"].([]interface{})
	if len(relationships) != 1 {
		t.Fatalf("expected one relationship, got %d", len(relationships))
	}
	entry := relationships[0].(map[string]interface{})
	if entry["version"] != "v2" {
		t.Fatalf("manifest must carry the registered version, got %#v", entry["version"])
	}
}

// TestManifestDeclaresDependencies proves that the expanded manifest exposes
// provides, requires, permissions, subscriptions and publishes.
func TestManifestDeclaresDependencies(t *testing.T) {
	p := plugin.New(plugin.Config{ID: "deps", Name: "Deps", Version: "1.0.0", Vendor: "Orion"})

	if err := p.Resource("orion.io/billing.account", "v1").
		Handle("create", noopResource).
		Register(); err != nil {
		t.Fatalf("register resource: %v", err)
	}
	if err := p.Service("orion.io/billing.report", "v1").
		Handle("getCosts", noopService).
		Register(); err != nil {
		t.Fatalf("register service: %v", err)
	}
	if err := p.Event("orion.io/resource.created", "v1").
		Handle(noopEvent).
		Register(); err != nil {
		t.Fatalf("register event: %v", err)
	}
	if err := p.Workflow("orion.io/automation.stack", "v1").
		Handle("apply", noopWorkflow).
		Register(); err != nil {
		t.Fatalf("register workflow: %v", err)
	}

	p.Requires("orion.io/identity.project", "v1").
		Permission("resources.read", "events.consume").
		Publishes("orion.io/usage.recorded", "v1")

	manifest := p.Manifest()

	provides := manifest["provides"].([]interface{})
	if len(provides) != 3 {
		t.Fatalf("expected provides to aggregate resource, service and workflow, got %d", len(provides))
	}
	types := map[string]bool{}
	for _, entry := range provides {
		fields := entry.(map[string]interface{})
		types[fields["type"].(string)] = true
	}
	for _, want := range []string{"resource", "service", "workflow"} {
		if !types[want] {
			t.Fatalf("provides is missing type %q: %#v", want, types)
		}
	}

	requires := manifest["requires"].([]interface{})
	if len(requires) != 1 {
		t.Fatalf("expected one requirement, got %d", len(requires))
	}
	if got := requires[0].(map[string]interface{})["kind"]; got != "orion.io/identity.project" {
		t.Fatalf("unexpected requirement: %#v", got)
	}

	permissions := manifest["permissions"].([]interface{})
	if len(permissions) != 2 {
		t.Fatalf("expected two permissions, got %d", len(permissions))
	}

	subscriptions := manifest["subscriptions"].([]interface{})
	if len(subscriptions) != 1 {
		t.Fatalf("event registration must declare a subscription, got %d", len(subscriptions))
	}
	subscription := subscriptions[0].(map[string]interface{})
	if subscription["event"] != "orion.io/resource.created" || subscription["version"] != "v1" {
		t.Fatalf("unexpected subscription: %#v", subscription)
	}

	publishes := manifest["publishes"].([]interface{})
	if len(publishes) != 1 {
		t.Fatalf("expected one published event, got %d", len(publishes))
	}

	// Existing sections stay intact for compatibility.
	if len(manifest["implements"].([]interface{})) != 1 {
		t.Fatal("implements section must be preserved")
	}
	if len(manifest["implementsRelationships"].([]interface{})) != 0 {
		t.Fatal("implementsRelationships section must be preserved")
	}
	if manifest["apiVersion"] != "orion.io/v1" {
		t.Fatalf("apiVersion must stay orion.io/v1, got %#v", manifest["apiVersion"])
	}
}

// TestManifestIsDeterministic proves that repeated manifest generation for the
// same registrations produces the same ordering.
func TestManifestIsDeterministic(t *testing.T) {
	build := func() map[string]interface{} {
		p := plugin.New(plugin.Config{ID: "det", Name: "Det", Version: "1.0.0", Vendor: "Orion"})
		for _, kind := range []string{"orion.io/storage.volume", "orion.io/compute.instance", "orion.io/network.port"} {
			if err := p.Resource(kind, "v1").Handle("create", noopResource).Register(); err != nil {
				t.Fatalf("register %s: %v", kind, err)
			}
		}
		p.Requires("orion.io/identity.project", "v1")
		return p.Manifest()
	}

	first := build()
	second := build()

	firstResources := first["implements"].([]interface{})
	secondResources := second["implements"].([]interface{})
	if len(firstResources) != len(secondResources) {
		t.Fatalf("resource count differs: %d vs %d", len(firstResources), len(secondResources))
	}
	for i := range firstResources {
		a := firstResources[i].(map[string]interface{})["kind"]
		b := secondResources[i].(map[string]interface{})["kind"]
		if a != b {
			t.Fatalf("manifest ordering differs at %d: %#v vs %#v", i, a, b)
		}
	}
}

func noopResource(ctx context.Context, req *plugin.ResourceRequest) (*plugin.ResourceResponse, error) {
	return &plugin.ResourceResponse{Success: true}, nil
}

func noopRelationship(ctx context.Context, req *plugin.RelationshipRequest) (*plugin.RelationshipResponse, error) {
	return &plugin.RelationshipResponse{Success: true}, nil
}

func noopService(ctx context.Context, req *plugin.ServiceRequest) (*plugin.ServiceResponse, error) {
	return &plugin.ServiceResponse{Success: true}, nil
}

func noopEvent(ctx context.Context, event *plugin.Event) error {
	return nil
}

func noopWorkflow(ctx context.Context, req *plugin.WorkflowRequest) (*plugin.WorkflowResponse, error) {
	return &plugin.WorkflowResponse{Success: true}, nil
}
