package events

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"testing"
	"time"

	"github.com/horizon/orion/plugins/billing/ledger"
	"github.com/horizon/orion/plugins/billing/metering"
	"github.com/horizon/orion/plugins/billing/pricing"
	"github.com/horizon/orion/plugins/billing/store"
	"github.com/horizon/orion/sdk/go/plugin"
)

func newConsumer(t *testing.T) (*Consumer, *store.Memory) {
	t.Helper()
	memory := store.NewMemory()
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	now := func() time.Time { at = at.Add(time.Second); return at }
	logger := log.New(os.Stderr, "billing-test: ", 0)
	recorder := metering.New(memory, pricing.Default(), ledger.New(memory, now), now, logger)
	return NewConsumer(recorder, logger), memory
}

func usageEnvelope(id string) Envelope {
	data, _ := json.Marshal(map[string]interface{}{
		"metric":   "compute.instance.hour",
		"quantity": 10,
		"unit":     "hour",
	})
	return Envelope{
		ID:        id,
		Type:      TypeUsageRecorded,
		Version:   "v1",
		Source:    "core",
		ProjectID: "proj-1",
		Timestamp: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
		Data:      data,
	}
}

func TestConsumeDeduplicatesEventID(t *testing.T) {
	ctx := context.Background()
	consumer, memory := newConsumer(t)

	processed, err := consumer.Consume(ctx, usageEnvelope("evt-1"))
	if err != nil || !processed {
		t.Fatalf("first delivery = %v, %v, want processed", processed, err)
	}
	processed, err = consumer.Consume(ctx, usageEnvelope("evt-1"))
	if err != nil {
		t.Fatalf("redelivery: %v", err)
	}
	if processed {
		t.Fatal("redelivered event should be ignored")
	}

	usage, err := memory.ListUsage(ctx, "proj-1", "2026-12")
	if err != nil {
		t.Fatalf("ListUsage: %v", err)
	}
	if len(usage) != 1 {
		t.Fatalf("usage samples = %d, want 1 after two deliveries", len(usage))
	}
	if !consumer.Seen("evt-1") {
		t.Fatal("event id should be marked as seen")
	}

	// A different event id records its own sample.
	if processed, err = consumer.Consume(ctx, usageEnvelope("evt-2")); err != nil || !processed {
		t.Fatalf("second event = %v, %v", processed, err)
	}
	if usage, err = memory.ListUsage(ctx, "proj-1", "2026-12"); err != nil || len(usage) != 2 {
		t.Fatalf("usage samples = %d, %v, want 2", len(usage), err)
	}
}

func TestConsumeEventAdapterRecordsUsage(t *testing.T) {
	ctx := context.Background()
	consumer, memory := newConsumer(t)

	payload, _ := json.Marshal(map[string]interface{}{
		"metric":      "storage.volume.gb.month",
		"quantity":    4,
		"unit":        "gb",
		"periodStart": "2026-12-01T00:00:00Z",
	})
	event := &plugin.Event{
		ID:        "evt-sdk-1",
		Type:      TypeUsageRecorded,
		Version:   "v1",
		ProjectID: "proj-1",
		Timestamp: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
		Data:      payload,
	}
	if err := consumer.ConsumeEvent(ctx, event); err != nil {
		t.Fatalf("ConsumeEvent: %v", err)
	}
	// Redelivery through the SDK handler is ignored as well.
	if err := consumer.ConsumeEvent(ctx, event); err != nil {
		t.Fatalf("ConsumeEvent redelivery: %v", err)
	}
	usage, err := memory.ListUsage(ctx, "proj-1", "2026-12")
	if err != nil || len(usage) != 1 {
		t.Fatalf("usage samples = %d, %v, want 1", len(usage), err)
	}
	if usage[0].Cost != 0.4 {
		t.Fatalf("cost = %v, want 0.4", usage[0].Cost)
	}
}

func TestResourceEventsOnlyCountActiveResources(t *testing.T) {
	ctx := context.Background()
	consumer, memory := newConsumer(t)

	created := Envelope{
		ID: "evt-res-1", Type: TypeResourceCreated, Version: "v1",
		ProjectID: "proj-1", ResourceID: "orion.io/compute.instance/i-1",
		Timestamp: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
	}
	if processed, err := consumer.Consume(ctx, created); err != nil || !processed {
		t.Fatalf("resource.created = %v, %v", processed, err)
	}
	if consumer.ActiveResources() != 1 {
		t.Fatalf("active resources = %d, want 1", consumer.ActiveResources())
	}
	if usage, err := memory.ListUsage(ctx, "proj-1", "2026-12"); err != nil || len(usage) != 0 {
		t.Fatalf("resource events must not record usage: %d, %v", len(usage), err)
	}

	deleted := created
	deleted.ID = "evt-res-2"
	deleted.Type = TypeResourceDeleted
	if processed, err := consumer.Consume(ctx, deleted); err != nil || !processed {
		t.Fatalf("resource.deleted = %v, %v", processed, err)
	}
	if consumer.ActiveResources() != 1 {
		t.Fatalf("active resources = %d, want 1 after delete", consumer.ActiveResources())
	}
}

func TestDecodeAndFromEventProduceTheSameEnvelope(t *testing.T) {
	original := usageEnvelope("evt-roundtrip")
	raw, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(raw)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if decoded.ID != original.ID || decoded.Type != original.Type || decoded.ProjectID != original.ProjectID {
		t.Fatalf("decoded = %+v", decoded)
	}

	fromSDK := FromEvent(&plugin.Event{
		ID: original.ID, Type: original.Type, Version: original.Version,
		ProjectID: original.ProjectID, Timestamp: original.Timestamp, Data: original.Data,
	})
	if fromSDK.ID != decoded.ID || string(fromSDK.Data) != string(decoded.Data) {
		t.Fatalf("FromEvent = %+v, Decode = %+v", fromSDK, decoded)
	}
	if empty := FromEvent(nil); empty.ID != "" {
		t.Fatalf("FromEvent(nil) = %+v", empty)
	}
}

func TestConsumeRejectsInvalidUsageEvent(t *testing.T) {
	ctx := context.Background()
	consumer, _ := newConsumer(t)

	envelope := usageEnvelope("evt-bad")
	envelope.Data = json.RawMessage("{not json")
	if _, err := consumer.Consume(ctx, envelope); err == nil {
		t.Fatal("malformed usage payload should fail")
	}
}
