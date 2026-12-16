package stack

import (
	"encoding/json"
	"testing"
	"time"
)

func TestStackMarshalJSONFormatsTimestamps(t *testing.T) {
	completed := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	st := &Stack{
		ID:          "stack-1",
		Name:        "demo",
		State:       StackStateCompleted,
		CreatedAt:   time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		UpdatedAt:   time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC),
		CompletedAt: &completed,
	}

	payload, err := json.Marshal(st)
	if err != nil {
		t.Fatalf("marshal stack: %v", err)
	}

	var decoded map[string]interface{}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("decode stack: %v", err)
	}
	if decoded["createdAt"] != "2026-01-02T03:04:05Z" {
		t.Fatalf("unexpected createdAt: %v", decoded["createdAt"])
	}
	if decoded["updatedAt"] != "2026-01-02T03:04:06Z" {
		t.Fatalf("unexpected updatedAt: %v", decoded["updatedAt"])
	}
	if decoded["completedAt"] != "2026-02-03T04:05:06Z" {
		t.Fatalf("unexpected completedAt: %v", decoded["completedAt"])
	}
	if decoded["state"] != string(StackStateCompleted) {
		t.Fatalf("unexpected state: %v", decoded["state"])
	}
}

func TestStackStateConstants(t *testing.T) {
	states := map[StackState]string{
		StackStatePending:   "PENDING",
		StackStateRunning:   "RUNNING",
		StackStateCompleted: "COMPLETED",
		StackStateFailed:    "FAILED",
		StackStateCancelled: "CANCELLED",
		StackStateSuspended: "SUSPENDED",
	}
	for state, want := range states {
		if string(state) != want {
			t.Fatalf("state %q != %q", state, want)
		}
	}
	operations := map[Operation]string{
		OpCreate:  "create",
		OpUpdate:  "update",
		OpDelete:  "delete",
		OpSuspend: "suspend",
		OpResume:  "resume",
		OpCheck:   "check",
	}
	for operation, want := range operations {
		if string(operation) != want {
			t.Fatalf("operation %q != %q", operation, want)
		}
	}
}
