package compute

import (
	"encoding/json"
	"testing"
	"time"
)

func TestCreateServerRequestJSONContract(t *testing.T) {
	request := CreateServerRequest{
		Name:             "web-1",
		ImageID:          "image-1",
		Flavor:           "small",
		Networks:         []string{"net-1"},
		SecurityGroupIDs: []string{"sg-1"},
		TraitsRequired:   []string{"gpu"},
	}

	encoded, err := json.Marshal(request)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}

	var decoded CreateServerRequest
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}
	if decoded.Name != request.Name || decoded.ImageID != request.ImageID || decoded.Flavor != request.Flavor {
		t.Fatalf("request roundtrip mismatch: %+v", decoded)
	}
	if len(decoded.Networks) != 1 || len(decoded.SecurityGroupIDs) != 1 || len(decoded.TraitsRequired) != 1 {
		t.Fatalf("request slices roundtrip mismatch: %+v", decoded)
	}

	minimal, err := json.Marshal(CreateServerRequest{Name: "web-2"})
	if err != nil {
		t.Fatalf("marshal minimal request: %v", err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(minimal, &raw); err != nil {
		t.Fatalf("unmarshal minimal request: %v", err)
	}
	for _, optional := range []string{"security_group_ids", "traits_required"} {
		if _, ok := raw[optional]; ok {
			t.Errorf("optional field %q should be omitted: %s", optional, minimal)
		}
	}
	if _, ok := raw["networks"]; !ok {
		t.Errorf("required field networks missing: %s", minimal)
	}
}

func TestServerJSONContract(t *testing.T) {
	created := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	server := Server{
		ID:        "server-1",
		ProjectID: "project-1",
		Name:      "web-1",
		ImageID:   "image-1",
		Flavor:    "small",
		VCPUs:     2,
		MemoryMB:  2048,
		DiskGB:    20,
		CellID:    "cell-1",
		HostID:    "host-1",
		PortIDs:   []string{"port-1"},
		VolumeIDs: []string{"volume-1"},
		Status:    "active",
		TaskID:    "task-1",
		CreatedAt: created,
		UpdatedAt: created.Add(time.Minute),
	}

	encoded, err := json.Marshal(server)
	if err != nil {
		t.Fatalf("marshal server: %v", err)
	}

	var decoded Server
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal server: %v", err)
	}
	if decoded.ID != server.ID || decoded.VCPUs != server.VCPUs || decoded.MemoryMB != server.MemoryMB {
		t.Fatalf("server roundtrip mismatch: %+v", decoded)
	}
	if !decoded.CreatedAt.Equal(created) || !decoded.UpdatedAt.Equal(created.Add(time.Minute)) {
		t.Fatalf("server timestamps mismatch: %+v", decoded)
	}

	raw, err := json.Marshal(Server{ID: "server-2"})
	if err != nil {
		t.Fatalf("marshal minimal server: %v", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("unmarshal minimal server: %v", err)
	}
	for _, optional := range []string{"port_ids", "volume_ids"} {
		if _, ok := fields[optional]; ok {
			t.Errorf("optional field %q should be omitted: %s", optional, raw)
		}
	}
	required := []string{"id", "project_id", "vcpus", "memory_mb", "created_at", "updated_at"}
	for _, key := range required {
		if _, ok := fields[key]; !ok {
			t.Errorf("required field %q missing: %s", key, raw)
		}
	}
}

func TestAsyncCreateResponseJSONContract(t *testing.T) {
	encoded, err := json.Marshal(CreateServerResponseAsync{
		ServerID:    "server-1",
		OperationID: "op-1",
		Status:      "pending",
	})
	if err != nil {
		t.Fatalf("marshal async response: %v", err)
	}

	var decoded CreateServerResponseAsync
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal async response: %v", err)
	}
	if decoded.ServerID != "server-1" || decoded.OperationID != "op-1" || decoded.Status != "pending" {
		t.Fatalf("async response mismatch: %+v", decoded)
	}
}
