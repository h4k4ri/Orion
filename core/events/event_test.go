package events

import (
	"testing"
	"time"
)

// TestSubjectFor proves the NATS subject derivation from the event kind, per
// the catalog form orion.<kind>.<domain>.<resource>.<action>.v1.
func TestSubjectFor(t *testing.T) {
	cases := map[string]string{
		"orion.io/resource.created":    "orion.event.resource.created.v1",
		"orion.io/operation.completed": "orion.event.operation.completed.v1",
	}
	for eventType, want := range cases {
		if got := SubjectFor(eventType); got != want {
			t.Errorf("SubjectFor(%q) = %q, want %q", eventType, got, want)
		}
	}
}

// TestNewEventValidatesEnvelope proves the required envelope fields (id, type,
// version, occurredAt) are enforced by both NewEvent and Validate.
func TestNewEventValidatesEnvelope(t *testing.T) {
	if _, err := NewEvent(""); err == nil {
		t.Fatal("NewEvent must reject an empty type")
	}

	ev, err := NewEvent(KindResourceCreated)
	if err != nil {
		t.Fatalf("NewEvent: %v", err)
	}
	if ev.ID == "" || ev.Version != Version || ev.Source != SourceCore || ev.OccurredAt.IsZero() {
		t.Fatalf("NewEvent produced an incomplete envelope: %+v", ev)
	}
	if err := ev.Validate(); err != nil {
		t.Fatalf("valid envelope rejected: %v", err)
	}

	cases := map[string]func(e *Event){
		"missing id":         func(e *Event) { e.ID = "" },
		"missing type":       func(e *Event) { e.Type = "" },
		"missing version":    func(e *Event) { e.Version = "" },
		"missing occurredAt": func(e *Event) { e.OccurredAt = time.Time{} },
	}
	for name, mutate := range cases {
		broken := ev.Clone()
		mutate(broken)
		if err := broken.Validate(); err == nil {
			t.Errorf("%s: Validate accepted an incomplete envelope", name)
		}
	}

	var nilEvent *Event
	if err := nilEvent.Validate(); err == nil {
		t.Error("Validate must reject a nil event")
	}
}

// TestNewWithDataMarshalsPayload proves the helper builds a valid envelope
// carrying the marshalled data payload.
func TestNewWithData(t *testing.T) {
	ev, err := NewWithData(KindOperationCompleted, SourceCore, "tenant-1", "project-1", "orion-1", "key-1",
		map[string]any{"operationId": "op-1", "state": "succeeded"})
	if err != nil {
		t.Fatalf("NewWithData: %v", err)
	}
	if err := ev.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if ev.TenantID != "tenant-1" || ev.ProjectID != "project-1" || ev.ResourceID != "orion-1" || ev.CorrelationID != "key-1" {
		t.Fatalf("context fields not applied: %+v", ev)
	}
	if len(ev.Data) == 0 {
		t.Fatal("data payload was not marshalled")
	}
}
