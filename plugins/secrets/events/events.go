// Package events holds the local wire types of the orion.io/secret.rotated
// event. It deliberately does not import the Orion core.
package events

import (
	"encoding/json"
	"fmt"
	"time"
)

// Contract references mirroring contracts/specs/v1/events/secret.rotated.yaml.
const (
	TypeRotated = "orion.io/secret.rotated"
	Version     = "v1"
	Source      = "secrets-plugin"
)

// Rotated is the `data` payload of one rotation. It never carries the secret
// value: only names and versions.
type Rotated struct {
	Name            string `json:"name"`
	Version         string `json:"version"`
	PreviousVersion string `json:"previousVersion,omitempty"`
}

// Envelope is the wire shape of one event, matching the envelope section of
// contracts/specs/v1/events/secret.rotated.yaml.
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
// left empty on purpose: the event bus assigns them when the emission is
// wired.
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
