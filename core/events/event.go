// Package events implements Orion's durable event pipeline: the event
// envelope, an append-only store with idempotent writes (dedup + replay), a
// transactional outbox, and the dispatcher/consumer pair that turn outbox
// entries into at-least-once publications.
package events

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	// KindPrefix is the prefix shared by every Orion event kind.
	KindPrefix = "orion.io/"

	// SourceCore is the default source for events emitted by orion-core.
	SourceCore = "orion.core"

	// Version is the envelope schema version carried by every event.
	Version = "v1"
)

// Event kinds emitted by the live state-change paths.
const (
	KindResourceCreated    = KindPrefix + "resource.created"
	KindResourceUpdated    = KindPrefix + "resource.updated"
	KindResourceDeleted    = KindPrefix + "resource.deleted"
	KindOperationCompleted = KindPrefix + "operation.completed"
)

// Event is the durable event envelope.
//
// The JSON shape follows the roadmap envelope
// {id, type, version, source, projectId, resourceId, timestamp, correlationId, data}
// plus tenantId; OccurredAt is serialized as "timestamp" to match that
// envelope (RFC 3339).
type Event struct {
	ID            string          `json:"id"`
	Type          string          `json:"type"`
	Version       string          `json:"version"`
	Source        string          `json:"source"`
	TenantID      string          `json:"tenantId,omitempty"`
	ProjectID     string          `json:"projectId,omitempty"`
	ResourceID    string          `json:"resourceId,omitempty"`
	CorrelationID string          `json:"correlationId,omitempty"`
	OccurredAt    time.Time       `json:"timestamp"`
	Data          json.RawMessage `json:"data,omitempty"`
}

// SubjectFor derives the NATS subject for an event type using the catalog
// form orion.<kind>.<domain>.<resource>.<action>.v1: the "orion.io/" prefix is
// dropped and the remainder is wrapped as "orion.event.<rest>.v1".
//
//	orion.io/resource.created    -> orion.event.resource.created.v1
//	orion.io/operation.completed -> orion.event.operation.completed.v1
//
// See docs/nats-subjects.md (owned by the messaging catalog; not edited here).
func SubjectFor(eventType string) string {
	rest := strings.TrimPrefix(eventType, KindPrefix)
	return "orion.event." + rest + ".v1"
}

// NewEvent builds an envelope with a fresh id, the default source/version and
// a UTC timestamp. It validates the required fields (id, type, version,
// occurredAt), so an empty event type returns an error.
func NewEvent(eventType string) (*Event, error) {
	ev := &Event{
		ID:         uuid.New().String(),
		Type:       eventType,
		Version:    Version,
		Source:     SourceCore,
		OccurredAt: time.Now().UTC(),
	}
	if err := ev.Validate(); err != nil {
		return nil, err
	}
	return ev, nil
}

// NewWithData builds a validated envelope carrying marshalled payload data.
// It is the convenience constructor used by the live state-change paths.
func NewWithData(eventType, source, tenantID, projectID, resourceID, correlationID string, data any) (*Event, error) {
	ev, err := NewEvent(eventType)
	if err != nil {
		return nil, err
	}
	if source != "" {
		ev.Source = source
	}
	ev.TenantID = tenantID
	ev.ProjectID = projectID
	ev.ResourceID = resourceID
	ev.CorrelationID = correlationID
	if data != nil {
		raw, err := json.Marshal(data)
		if err != nil {
			return nil, fmt.Errorf("marshal data for %s: %w", eventType, err)
		}
		ev.Data = raw
	}
	return ev, nil
}

// Validate reports whether every required envelope field is present.
func (e *Event) Validate() error {
	if e == nil {
		return fmt.Errorf("event is nil")
	}
	if e.ID == "" {
		return fmt.Errorf("event id is required")
	}
	if e.Type == "" {
		return fmt.Errorf("event type is required")
	}
	if e.Version == "" {
		return fmt.Errorf("event version is required")
	}
	if e.OccurredAt.IsZero() {
		return fmt.Errorf("event occurredAt is required")
	}
	return nil
}

// Clone returns a deep copy so store/outbox callers cannot mutate stored state.
func (e *Event) Clone() *Event {
	if e == nil {
		return nil
	}
	clone := *e
	if e.Data != nil {
		clone.Data = append(json.RawMessage(nil), e.Data...)
	}
	return &clone
}
