package volume

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestCreateVolumeRequestContract(t *testing.T) {
	data, err := json.Marshal(CreateVolumeRequest{ProjectID: "proj-1", Name: "data", SizeGB: 20})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"project_id":"proj-1","name":"data","size_gb":20}` {
		t.Fatalf("unexpected request contract: %s", data)
	}
}

func TestVolumeRoundTrip(t *testing.T) {
	created := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	original := Volume{
		ID:               "vol-1",
		ProjectID:        "proj-1",
		Name:             "data",
		SizeGB:           20,
		CellID:           "cell-1",
		HostID:           "host-1",
		Status:           "available",
		BackendType:      "ceph",
		DevicePath:       "/dev/vdb",
		AttachedServerID: "server-1",
		CreatedAt:        created,
		UpdatedAt:        created,
	}
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Volume
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded != (Volume{
		ID:               original.ID,
		ProjectID:        original.ProjectID,
		Name:             original.Name,
		SizeGB:           original.SizeGB,
		CellID:           original.CellID,
		HostID:           original.HostID,
		Status:           original.Status,
		BackendType:      original.BackendType,
		DevicePath:       original.DevicePath,
		AttachedServerID: original.AttachedServerID,
		CreatedAt:        created,
		UpdatedAt:        created,
	}) {
		t.Fatalf("volume was not preserved: %#v", decoded)
	}
}

func TestVolumeOmitsAttachmentFieldsWhenDetached(t *testing.T) {
	data, err := json.Marshal(Volume{ID: "vol-1", Status: "available", BackendType: "ceph"})
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)
	for _, absent := range []string{"device_path", "attached_server_id"} {
		if strings.Contains(body, absent) {
			t.Fatalf("field %s should be omitted when detached: %s", absent, body)
		}
	}
}

func TestAttachVolumeRequestContract(t *testing.T) {
	data, err := json.Marshal(AttachVolumeRequest{ServerID: "server-1", HostID: "host-1"})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"server_id":"server-1","host_id":"host-1"}` {
		t.Fatalf("unexpected attach contract: %s", data)
	}
}

func TestVolumeSnapshotContract(t *testing.T) {
	snapshot := VolumeSnapshot{ID: "snap-1", VolumeID: "vol-1", ProjectID: "proj-1", Name: "before-upgrade", SizeGB: 20, Status: "available"}
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{`"volume_id":"vol-1"`, `"name":"before-upgrade"`, `"size_gb":20`} {
		if !strings.Contains(string(data), expected) {
			t.Fatalf("missing %s in %s", expected, data)
		}
	}
	request, err := json.Marshal(CreateVolumeSnapshotRequest{ProjectID: "proj-1", VolumeID: "vol-1", Name: "snap"})
	if err != nil {
		t.Fatal(err)
	}
	if string(request) != `{"project_id":"proj-1","volume_id":"vol-1","name":"snap"}` {
		t.Fatalf("unexpected snapshot request contract: %s", request)
	}
}
