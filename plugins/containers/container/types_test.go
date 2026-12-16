package container

import (
	"encoding/json"
	"testing"
	"time"
)

func TestContainerMarshalJSON(t *testing.T) {
	created := time.Date(2026, 12, 16, 10, 30, 0, 0, time.UTC)
	started := created.Add(time.Minute)
	value := &Container{
		ID:           "ctr-1",
		Name:         "web",
		Image:        "nginx:1.27",
		Command:      []string{"/bin/sh"},
		Args:         []string{"-c", "sleep 1"},
		Env:          []EnvVar{{Name: "A", Value: "1"}, {Name: "B", ValueFrom: "secret"}},
		Ports:        []PortMapping{{ContainerPort: 80, HostPort: 8080, Protocol: "tcp", HostIP: "127.0.0.1"}},
		Mounts:       []Mount{{Type: "bind", Source: "/data", Destination: "/mnt", ReadOnly: true}},
		Labels:       map[string]string{"app": "web"},
		State:        ContainerStateRunning,
		PodID:        "pod-1",
		NodeName:     "node-a",
		CreatedAt:    created,
		StartedAt:    &started,
		ExitCode:     3,
		RestartCount: 2,
	}

	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal container: %v", err)
	}

	var decoded map[string]interface{}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("decode marshaled container: %v", err)
	}
	if decoded["createdAt"] != "2026-12-16T10:30:00Z" {
		t.Fatalf("createdAt = %v, want RFC3339 string", decoded["createdAt"])
	}
	if decoded["id"] != "ctr-1" || decoded["name"] != "web" || decoded["image"] != "nginx:1.27" {
		t.Fatalf("identity fields not preserved: %v", decoded)
	}
	if decoded["state"] != "RUNNING" || decoded["podId"] != "pod-1" || decoded["nodeName"] != "node-a" {
		t.Fatalf("state fields not preserved: %v", decoded)
	}
	if decoded["exitCode"] != float64(3) || decoded["restartCount"] != float64(2) {
		t.Fatalf("counters not preserved: %v", decoded)
	}

	roundTrip := Container{}
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatalf("unmarshal container: %v", err)
	}
	if roundTrip.CreatedAt != created.UTC() {
		t.Fatalf("CreatedAt = %s, want %s", roundTrip.CreatedAt, created)
	}
	if len(roundTrip.Env) != 2 || roundTrip.Env[1].ValueFrom != "secret" {
		t.Fatalf("env not preserved: %+v", roundTrip.Env)
	}
	if len(roundTrip.Ports) != 1 || roundTrip.Ports[0].HostPort != 8080 {
		t.Fatalf("ports not preserved: %+v", roundTrip.Ports)
	}
	if len(roundTrip.Mounts) != 1 || !roundTrip.Mounts[0].ReadOnly {
		t.Fatalf("mounts not preserved: %+v", roundTrip.Mounts)
	}
	if roundTrip.Labels["app"] != "web" {
		t.Fatalf("labels not preserved: %+v", roundTrip.Labels)
	}
}

func TestContainerMarshalJSONZeroTime(t *testing.T) {
	raw, err := json.Marshal(&Container{ID: "ctr-empty"})
	if err != nil {
		t.Fatalf("marshal container: %v", err)
	}

	var decoded struct {
		ID        string `json:"id"`
		CreatedAt string `json:"createdAt"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("decode marshaled container: %v", err)
	}
	if decoded.ID != "ctr-empty" {
		t.Fatalf("id = %q, want ctr-empty", decoded.ID)
	}
	if decoded.CreatedAt != "0001-01-01T00:00:00Z" {
		t.Fatalf("createdAt = %q, want zero RFC3339 timestamp", decoded.CreatedAt)
	}
}
