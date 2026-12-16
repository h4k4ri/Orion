package domain

import (
	"encoding/json"
	"testing"
	"time"
)

func TestResourceJSONContract(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	res := Resource{
		ID:          "res-1",
		TenantID:    "tenant-1",
		ProjectID:   "project-1",
		Kind:        "orion.io/storage.volume",
		Version:     "v1",
		ProviderID:  "prov-1",
		State:       ResourceStateAvailable,
		DesiredSpec: json.RawMessage(`{"sizeGb":10}`),
		Generation:  3,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal resource: %v", err)
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("unmarshal resource object: %v", err)
	}
	for _, key := range []string{
		"id", "tenantId", "projectId", "kind", "version", "providerId", "state",
		"desiredSpec", "generation", "observedGeneration", "createdAt", "updatedAt",
	} {
		if _, ok := fields[key]; !ok {
			t.Errorf("resource JSON is missing required key %q: %s", key, raw)
		}
	}
	// Empty optional pointers and payloads must be omitted from the wire form.
	for _, key := range []string{"externalId", "actualState", "observedAt", "deletedAt"} {
		if _, ok := fields[key]; ok {
			t.Errorf("resource JSON must omit empty key %q: %s", key, raw)
		}
	}
	if string(fields["state"]) != `"AVAILABLE"` {
		t.Errorf("state wire value = %s, want \"AVAILABLE\"", fields["state"])
	}

	var roundTrip Resource
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if roundTrip.TenantID != res.TenantID || roundTrip.State != res.State || string(roundTrip.DesiredSpec) != string(res.DesiredSpec) {
		t.Fatalf("resource round trip mismatch: %+v", roundTrip)
	}
}

func TestResourceStateConstants(t *testing.T) {
	want := map[ResourceState]string{
		ResourceStatePending:      "PENDING",
		ResourceStateProvisioning: "PROVISIONING",
		ResourceStateAvailable:    "AVAILABLE",
		ResourceStateUpdating:     "UPDATING",
		ResourceStateDeleting:     "DELETING",
		ResourceStateDeleted:      "DELETED",
		ResourceStateError:        "ERROR",
		ResourceStateImporting:    "IMPORTING",
	}
	for state, wire := range want {
		if string(state) != wire {
			t.Errorf("resource state %q != %q", state, wire)
		}
	}
}

func TestProviderAndOperationJSONContract(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	provider := Provider{
		ProviderID:          "prov-1",
		PluginID:            "plugin-1",
		NodeID:              "node-1",
		Name:                "block storage",
		Endpoint:            "127.0.0.1:9443",
		Config:              json.RawMessage(`{"region":"us-east-1"}`),
		AdministrativeState: ProviderStateEnabled,
		HealthState:         HealthStateHealthy,
		CreatedAt:           now,
	}
	raw, err := json.Marshal(provider)
	if err != nil {
		t.Fatalf("marshal provider: %v", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("unmarshal provider: %v", err)
	}
	if string(fields["administrativeState"]) != `"ENABLED"` || string(fields["healthState"]) != `"HEALTHY"` {
		t.Fatalf("provider state wire values are wrong: %s", raw)
	}
	if string(fields["pluginId"]) != `"plugin-1"` {
		t.Fatalf("provider pluginId wire key is wrong: %s", raw)
	}

	op := Operation{
		OperationID:   "op-1",
		RequestID:     "req-1",
		TenantID:      "tenant-1",
		ProjectID:     "project-1",
		ProviderID:    "prov-1",
		Resource:      "res-1",
		OperationName: "create",
		State:         OperationStateSucceeded,
		Attempt:       1,
		MaxAttempts:   3,
		CreatedAt:     now,
	}
	raw, err = json.Marshal(op)
	if err != nil {
		t.Fatalf("marshal operation: %v", err)
	}
	fields = nil
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("unmarshal operation: %v", err)
	}
	if string(fields["operationId"]) != `"op-1"` || string(fields["state"]) != `"SUCCEEDED"` {
		t.Fatalf("operation wire values are wrong: %s", raw)
	}
	for _, key := range []string{"idempotencyKey", "errorCode", "errorMessage", "startedAt", "deadlineAt", "completedAt"} {
		if _, ok := fields[key]; ok {
			t.Errorf("operation JSON must omit empty key %q: %s", key, raw)
		}
	}
}

func TestPluginManifestWireKeys(t *testing.T) {
	manifest := []byte(`{
		"name": "orion-plugin-zfs",
		"version": "0.0.1",
		"implements": [{"kind": "orion.io/storage.volume", "version": "v1"}],
		"implementsRelationships": [{"kind": "orion.io/storage.attachment", "version": "v1"}],
		"implementsServices": [{"kind": "orion.io/storage.admin", "version": "v1", "methods": ["Resize"]}],
		"implementsWorkflows": [{"kind": "orion.io/storage.workflow", "version": "v1", "operations": ["create"]}],
		"subscriptions": [{"event": "orion.io/resource.updated", "version": "v1"}],
		"requires": [{"kind": "orion.io/network.vpc", "version": "v1"}],
		"permissions": ["storage:write"],
		"publishes": [{"event": "orion.io/resource.created", "version": "v1"}],
		"provides": [{"kind": "orion.io/storage.volume", "version": "v1", "type": "resource"}]
	}`)

	var parsed PluginManifest
	if err := json.Unmarshal(manifest, &parsed); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	if parsed.Name != "orion-plugin-zfs" || parsed.Version != "0.0.1" {
		t.Fatalf("manifest identity not parsed: %+v", parsed)
	}
	if len(parsed.Implements) != 1 || parsed.Implements[0].Kind != "orion.io/storage.volume" {
		t.Fatalf("implements not parsed: %+v", parsed.Implements)
	}
	if len(parsed.ImplementsRelationships) != 1 || parsed.ImplementsRelationships[0].Kind != "orion.io/storage.attachment" {
		t.Fatalf("implementsRelationships not parsed: %+v", parsed.ImplementsRelationships)
	}
	if len(parsed.ImplementsServices) != 1 || parsed.ImplementsServices[0].Methods[0] != "Resize" {
		t.Fatalf("implementsServices not parsed: %+v", parsed.ImplementsServices)
	}
	if len(parsed.ImplementsWorkflows) != 1 || parsed.ImplementsWorkflows[0].Operations[0] != "create" {
		t.Fatalf("implementsWorkflows not parsed: %+v", parsed.ImplementsWorkflows)
	}
	if len(parsed.Subscriptions) != 1 || parsed.Subscriptions[0].Event != "orion.io/resource.updated" {
		t.Fatalf("subscriptions not parsed: %+v", parsed.Subscriptions)
	}
	if len(parsed.Requires) != 1 || parsed.Requires[0].Kind != "orion.io/network.vpc" {
		t.Fatalf("requires not parsed: %+v", parsed.Requires)
	}
	if len(parsed.Permissions) != 1 || parsed.Permissions[0] != "storage:write" {
		t.Fatalf("permissions not parsed: %+v", parsed.Permissions)
	}
	if len(parsed.Publishes) != 1 || parsed.Publishes[0].Event != "orion.io/resource.created" {
		t.Fatalf("publishes not parsed: %+v", parsed.Publishes)
	}
	if len(parsed.Provides) != 1 || parsed.Provides[0].Type != "resource" {
		t.Fatalf("provides not parsed: %+v", parsed.Provides)
	}
}
