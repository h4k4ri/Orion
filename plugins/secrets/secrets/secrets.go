// Package secrets implements the orion.io/secret.secret resource and the
// orion.io/secret.manager service defined in contracts/specs/v1.
//
// Security contract: the secret value is never logged, never placed in an
// error message and never returned outside the accessSecret result.
package secrets

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/horizon/orion/plugins/secrets/events"
	"github.com/horizon/orion/plugins/secrets/store"
	"github.com/horizon/orion/sdk/go/plugin"
)

// Contract references mirror contracts/specs/v1.
const (
	ResourceSecretKind = "orion.io/secret.secret"
	ServiceManagerKind = "orion.io/secret.manager"
	EventRotatedKind   = "orion.io/secret.rotated"
	ContractVersion    = "v1"
)

// DefaultType is the secret type used when the create input omits it.
const DefaultType = "opaque"

// maxPending caps the wire envelopes held for the future event bus wiring, so
// a long-running plugin cannot grow without bound.
const maxPending = 1024

// NewID returns a new secret identifier such as "secret-1f2e3d4c".
func NewID() string {
	var raw [4]byte
	if _, err := rand.Read(raw[:]); err != nil {
		// crypto/rand should never fail; fall back to the clock so a
		// transient failure cannot stall a secret operation.
		return fmt.Sprintf("secret-%x", time.Now().UnixNano()&0xffffffff)
	}
	return "secret-" + fmt.Sprintf("%x", raw[:])
}

// JSON encodes value for a handler result. The maps used by this plugin
// cannot fail to encode, so an empty payload is returned on error.
func JSON(value interface{}) []byte {
	encoded, err := json.Marshal(value)
	if err != nil {
		return []byte("{}")
	}
	return encoded
}

// ResourceOK builds a successful resource response.
func ResourceOK(result interface{}) *plugin.ResourceResponse {
	return &plugin.ResourceResponse{Success: true, Result: JSON(result)}
}

// ResourceError builds a failed resource response.
func ResourceError(code string, err error) *plugin.ResourceResponse {
	return &plugin.ResourceResponse{Success: false, Error: &plugin.Error{Code: code, Message: err.Error()}}
}

// ServiceOK builds a successful service response.
func ServiceOK(result interface{}) *plugin.ServiceResponse {
	return &plugin.ServiceResponse{Success: true, Result: JSON(result)}
}

// ServiceError builds a failed service response.
func ServiceError(code string, err error) *plugin.ServiceResponse {
	return &plugin.ServiceResponse{Success: false, Error: &plugin.Error{Code: code, Message: err.Error()}}
}

type createInput struct {
	Name      string `json:"name"`
	ProjectID string `json:"projectId"`
	Value     string `json:"value"`
	Type      string `json:"type"`
	// Labels are accepted for forward compatibility but never persisted.
	Labels json.RawMessage `json:"labels"`
}

type keyInput struct {
	Name      string `json:"name"`
	ProjectID string `json:"projectId"`
}

// Manager executes the secret operations against a store and records the
// rotation intent. It is safe for concurrent use.
type Manager struct {
	st  store.Store
	now func() time.Time
	log *log.Logger

	mu      sync.Mutex
	pending []events.Envelope
}

// New returns a manager backed by st. A nil clock or logger falls back to the
// standard ones.
func New(st store.Store, now func() time.Time, logger *log.Logger) *Manager {
	if now == nil {
		now = time.Now
	}
	if logger == nil {
		logger = log.Default()
	}
	return &Manager{st: st, now: now, log: logger}
}

// HandleCreate stores a secret. Creating an existing (projectId, name) rotates
// it: the value is replaced, the version is incremented and the
// orion.io/secret.rotated intent is recorded. The value is never logged.
func (m *Manager) HandleCreate(ctx context.Context, req *plugin.ResourceRequest) (*plugin.ResourceResponse, error) {
	var input createInput
	if err := json.Unmarshal(req.Payload, &input); err != nil {
		return ResourceError("INVALID_PAYLOAD", err), nil
	}
	if input.Name == "" {
		return ResourceError("INVALID_ARGUMENT", errors.New("name is required")), nil
	}
	if input.ProjectID == "" {
		return ResourceError("INVALID_ARGUMENT", errors.New("projectId is required")), nil
	}
	if input.Value == "" {
		return ResourceError("INVALID_ARGUMENT", errors.New("value is required")), nil
	}

	secretType := input.Type
	if secretType == "" {
		secretType = DefaultType
	}
	now := m.now().UTC()
	result, err := m.st.Create(ctx, store.CreateSecret{
		ID:        NewID(),
		ProjectID: input.ProjectID,
		Name:      input.Name,
		Value:     input.Value,
		Type:      secretType,
		Now:       now,
	})
	if err != nil {
		return ResourceError("INTERNAL", err), nil
	}

	if result.Rotated {
		rotation := store.Rotation{
			ProjectID:       input.ProjectID,
			Name:            input.Name,
			Version:         result.Secret.Version,
			PreviousVersion: result.PreviousVersion,
			At:              now,
		}
		if err := m.st.RecordRotation(ctx, rotation); err != nil {
			return ResourceError("INTERNAL", err), nil
		}
		m.recordRotation(rotation, result.Secret.ID)
		m.log.Printf("rotated secret %s in project %s (%s -> %s)",
			input.Name, input.ProjectID, result.PreviousVersion, result.Secret.Version)
	} else {
		m.log.Printf("created secret %s in project %s (version %s)",
			input.Name, input.ProjectID, result.Secret.Version)
	}

	return ResourceOK(map[string]interface{}{
		"name":      input.Name,
		"projectId": input.ProjectID,
		"version":   result.Secret.Version,
	}), nil
}

// HandleDelete removes a secret for (projectId, name). It is idempotent:
// deleting a missing secret succeeds.
func (m *Manager) HandleDelete(ctx context.Context, req *plugin.ResourceRequest) (*plugin.ResourceResponse, error) {
	var input keyInput
	if err := json.Unmarshal(req.Payload, &input); err != nil {
		return ResourceError("INVALID_PAYLOAD", err), nil
	}
	if input.Name == "" {
		return ResourceError("INVALID_ARGUMENT", errors.New("name is required")), nil
	}
	if input.ProjectID == "" {
		return ResourceError("INVALID_ARGUMENT", errors.New("projectId is required")), nil
	}
	if err := m.st.Delete(ctx, input.ProjectID, input.Name); err != nil {
		return ResourceError("INTERNAL", err), nil
	}
	m.log.Printf("deleted secret %s from project %s", input.Name, input.ProjectID)
	return ResourceOK(map[string]interface{}{
		"name":      input.Name,
		"projectId": input.ProjectID,
	}), nil
}

// HandleAccessSecret implements orion.io/secret.manager.accessSecret: it
// returns value and version for (projectId, name), or NOT_FOUND when the
// secret does not exist. It is the only handler that returns the value.
func (m *Manager) HandleAccessSecret(ctx context.Context, req *plugin.ServiceRequest) (*plugin.ServiceResponse, error) {
	var input keyInput
	if err := json.Unmarshal(req.Payload, &input); err != nil {
		return ServiceError("INVALID_PAYLOAD", err), nil
	}
	if input.Name == "" {
		return ServiceError("INVALID_ARGUMENT", errors.New("name is required")), nil
	}
	if input.ProjectID == "" {
		return ServiceError("INVALID_ARGUMENT", errors.New("projectId is required")), nil
	}
	secret, err := m.st.Get(ctx, input.ProjectID, input.Name)
	if errors.Is(err, store.ErrNotFound) {
		return ServiceError("NOT_FOUND", fmt.Errorf("secret %q not found in project %q", input.Name, input.ProjectID)), nil
	}
	if err != nil {
		return ServiceError("INTERNAL", err), nil
	}
	m.log.Printf("accessed secret %s in project %s (version %s)",
		secret.Name, secret.ProjectID, secret.Version)
	return ServiceOK(map[string]interface{}{
		"name":      secret.Name,
		"projectId": secret.ProjectID,
		"value":     secret.Value,
		"version":   secret.Version,
	}), nil
}

// recordRotation keeps the wire envelope of one rotation as emission intent
// until the event bus wiring lands. It carries names and versions only.
func (m *Manager) recordRotation(rotation store.Rotation, resourceID string) {
	envelope, err := events.NewRotated(rotation.ProjectID, resourceID, rotation.At, events.Rotated{
		Name:            rotation.Name,
		Version:         rotation.Version,
		PreviousVersion: rotation.PreviousVersion,
	})
	if err != nil {
		m.log.Printf("failed to build rotation envelope for secret %s: %v", rotation.Name, err)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pending = append(m.pending, envelope)
	if len(m.pending) > maxPending {
		m.pending = append([]events.Envelope(nil), m.pending[len(m.pending)-maxPending:]...)
	}
}

// PendingRotations returns the recorded orion.io/secret.rotated envelopes in
// order, which is the emission intent kept until the event bus wiring exists.
func (m *Manager) PendingRotations() []events.Envelope {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]events.Envelope(nil), m.pending...)
}
