package events

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestNewRotatedEnvelopeCarriesContractFieldsOnly(t *testing.T) {
	at := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	envelope, err := NewRotated("proj-1", "secret-1f2e3d4c", at, Rotated{
		Name:            "db-password",
		Version:         "v2",
		PreviousVersion: "v1",
	})
	if err != nil {
		t.Fatalf("NewRotated: %v", err)
	}
	if envelope.Type != TypeRotated || envelope.Version != Version || envelope.Source != Source {
		t.Fatalf("envelope = %+v, want %s@%s from %s", envelope, TypeRotated, Version, Source)
	}
	if envelope.ProjectID != "proj-1" || envelope.ResourceID != "secret-1f2e3d4c" {
		t.Fatalf("envelope identity = %+v", envelope)
	}
	if envelope.ID != "" || envelope.CorrelationID != "" {
		t.Fatalf("ID/CorrelationID = %q/%q, must stay empty until the event bus assigns them",
			envelope.ID, envelope.CorrelationID)
	}

	encoded, err := json.Marshal(envelope)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	// The event payload must never carry the secret value: only names and
	// versions, as the dataSchema of secret.rotated.yaml defines.
	if strings.Contains(string(encoded), "value") {
		t.Fatalf("envelope JSON %s must not carry a value field", encoded)
	}

	decoded, err := Decode(encoded)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	var data Rotated
	if err := json.Unmarshal(decoded.Data, &data); err != nil {
		t.Fatalf("decode data: %v", err)
	}
	if data.Name != "db-password" || data.Version != "v2" || data.PreviousVersion != "v1" {
		t.Fatalf("data = %+v", data)
	}
}

func TestNewRotatedOmitsEmptyPreviousVersion(t *testing.T) {
	envelope, err := NewRotated("proj-1", "secret-1f2e3d4c", time.Unix(100, 0).UTC(), Rotated{
		Name: "api-key", Version: "v1",
	})
	if err != nil {
		t.Fatalf("NewRotated: %v", err)
	}
	if strings.Contains(string(envelope.Data), "previousVersion") {
		t.Fatalf("data %s must omit previousVersion on first version", envelope.Data)
	}
}

func TestDecodeRejectsMalformedEnvelopes(t *testing.T) {
	if _, err := Decode([]byte(`{"type":`)); err == nil {
		t.Fatal("Decode of malformed JSON must fail")
	}
	if _, err := Decode([]byte(`{"timestamp":"not-a-time"}`)); err == nil {
		t.Fatal("Decode of an invalid timestamp must fail")
	}
}
