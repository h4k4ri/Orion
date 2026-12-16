package task

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestStatusValuesAreStable(t *testing.T) {
	statuses := map[Status]string{
		StatusPending:   "pending",
		StatusRunning:   "running",
		StatusSucceeded: "succeeded",
		StatusFailed:    "failed",
		StatusCancelled: "cancelled",
	}
	seen := make(map[Status]struct{}, len(statuses))
	for status, want := range statuses {
		if string(status) != want {
			t.Fatalf("status %q changed to %q", want, status)
		}
		if _, duplicate := seen[status]; duplicate {
			t.Fatalf("status %q is duplicated", status)
		}
		seen[status] = struct{}{}
	}
}

func TestTaskJSONContract(t *testing.T) {
	created := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	job := Task{
		ID:           "task-1",
		Kind:         "volume.attach",
		Scope:        "project",
		TargetRef:    "volume-1",
		Status:       StatusRunning,
		RequestedBy:  "user-1",
		RequestID:    "req-1",
		CellID:       "cell-1",
		HostID:       "host-1",
		ErrorCode:    "",
		ErrorMessage: "",
		CreatedAt:    created,
		UpdatedAt:    created,
	}
	data, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)
	for _, expected := range []string{
		`"id":"task-1"`,
		`"kind":"volume.attach"`,
		`"status":"running"`,
		`"request_id":"req-1"`,
		`"cell_id":"cell-1"`,
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("missing %s in %s", expected, body)
		}
	}
	for _, absent := range []string{"error_code", "error_message"} {
		if strings.Contains(body, absent) {
			t.Fatalf("field %s should be omitted when empty: %s", absent, body)
		}
	}

	var decoded Task
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Status != StatusRunning || !decoded.UpdatedAt.Equal(created) {
		t.Fatalf("task was not preserved: %#v", decoded)
	}
}

func TestTaskUnmarshalsErrorDetails(t *testing.T) {
	var job Task
	if err := json.Unmarshal([]byte(`{"id":"task-2","status":"failed","error_code":"E_TIMEOUT","error_message":"host unreachable"}`), &job); err != nil {
		t.Fatal(err)
	}
	if job.Status != StatusFailed || job.ErrorCode != "E_TIMEOUT" || job.ErrorMessage != "host unreachable" {
		t.Fatalf("error details were not decoded: %#v", job)
	}
}
