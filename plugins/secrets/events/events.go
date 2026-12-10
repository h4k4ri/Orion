// Package events holds the local wire types of the orion.io/secret.rotated
// event. It deliberately does not import the Orion core: the plugin only
// builds payloads for the event bus wiring that arrives with the runtime.
package events

import (
	"encoding/json"
	"fmt"
	"time"
)

// Contract references mirroring contracts/specs/v1/events/secret.rotated.yaml.
const (
	// TypeRotated is the event kind emitted when a secret is rotated.
	TypeRotated = "orion.io/secret.rotated"
	// Version is the contract version of the event.
	Version = "v1"
	// Source identifies this plugin as the emitter of the envelope.
	Source = "secrets-plugin"
)

// Rotated is the `data` payload of one rotation (the dataSchema of the
// contract). It never carries the secret value: only the names and versions.
type Rotated struct {
	Name            string `json:"name"`
	Version         string `json:"version"`
	PreviousVersion string `json:"previousVersion,omitempty"`
}

// Envelope is the wire shape of one event. Field names match the envelope
// section of contracts/specs/v1/events/secret.rotated.yaml.
type Envelope struct {
	ID            string          `json:"id,omitempty"`
	Type          string          `json:"type"`
	Version       string          `json:"version"`
	Source        string          `json:"source"`
	ProjectID     string          `json:"projectId"`
	ResourceID    string          `json:"resourceId"`
	Timestamp     time.Time       `json:"timestamp"`
	CorrelationID string          `json:"correlationId,omitempty"`
	Data          json.RawMessage `json:"data"`
}

// NewRotated builds the envelope for one rotation. ID and CorrelationID are
// left empty on purpose: the event bus assigns them when the real emission is
// wired. The plugin only records this envelope as its emission intent, so no
// secret value ever travels through it.
func NewRotated(projectID, resourceID string, at time.Time, data Rotated) (Envelope, error) {
	encoded, err := json.Marshal(data)
	if err != nil {
		return Envelope{}, fmt.Errorf("events: encode rotation payload: %w", err)
	}
	return Envelope{
		Type:       TypeRotated,
		Version:    Version,
		Source:     Source,
		ProjectID:  projectID,
		ResourceID: resourceID,
		Timestamp:  at,
		Data:       encoded,
	}, nil
}

// Decode parses a raw event payload into an envelope.
func Decode(raw []byte) (Envelope, error) {
	var envelope Envelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return Envelope{}, fmt.Errorf("events: decode envelope: %w", err)
	}
	return envelope, nil
}
