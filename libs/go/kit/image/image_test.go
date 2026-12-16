package image

import (
	"encoding/json"
	"testing"
)

func TestImageJSONContract(t *testing.T) {
	image := Image{
		ID:              "image-1",
		Name:            "debian-13",
		Status:          "active",
		DiskFormat:      "qcow2",
		ContainerFormat: "bare",
		Visibility:      "private",
		Architecture:    "x86_64",
		MinDiskGB:       10,
		SizeBytes:       1 << 30,
		ChecksumSHA256:  "abc123",
		Path:            "images/debian-13.qcow2",
	}

	encoded, err := json.Marshal(image)
	if err != nil {
		t.Fatalf("marshal image: %v", err)
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatalf("unmarshal fields: %v", err)
	}
	expected := []string{
		"id", "name", "status", "disk_format", "container_format", "visibility",
		"architecture", "min_disk_gb", "size_bytes", "checksum_sha256", "path",
	}
	for _, key := range expected {
		if _, ok := fields[key]; !ok {
			t.Errorf("missing image field %q in %s", key, encoded)
		}
	}

	var decoded Image
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal image: %v", err)
	}
	if decoded != image {
		t.Fatalf("image roundtrip mismatch:\n got %+v\nwant %+v", decoded, image)
	}
}
