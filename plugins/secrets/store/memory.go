package store

import (
	"context"
	"sort"
	"sync"
	"time"
)

// Memory is an in-memory Store used by tests and by plugins running without
// a database. Every mutation happens under one lock, so concurrent upserts of
// the same (projectID, name) serialize and produce consecutive versions.
type Memory struct {
	mu        sync.RWMutex
	secrets   map[string]Secret
	rotations []Rotation
}

// NewMemory returns an empty in-memory store.
func NewMemory() *Memory {
	return &Memory{secrets: make(map[string]Secret)}
}

var _ Store = (*Memory)(nil)

// keyOf builds the (projectID, name) map key.
func keyOf(projectID, name string) string {
	return projectID + "\x00" + name
}

// Close releases the store. Memory holds no external resource, so it never
// fails.
func (m *Memory) Close() error {
	return nil
}

func (m *Memory) Create(_ context.Context, in CreateSecret) (CreateResult, error) {
	if err := ValidateKey(in.ProjectID, in.Name); err != nil {
		return CreateResult{}, err
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	key := keyOf(in.ProjectID, in.Name)
	existing, exists := m.secrets[key]
	if !exists {
		secret := Secret{
			ID:        in.ID,
			ProjectID: in.ProjectID,
			Name:      in.Name,
			Value:     in.Value,
			Version:   "v1",
			Type:      in.Type,
			CreatedAt: now,
			UpdatedAt: now,
			RotatedAt: now,
		}
		m.secrets[key] = secret
		return CreateResult{Secret: secret}, nil
	}

	previous := existing.Version
	updated := existing
	updated.Value = in.Value
	updated.Version = NextVersion(previous)
	updated.UpdatedAt = now
	updated.RotatedAt = now
	if in.Type != "" {
		updated.Type = in.Type
	}
	m.secrets[key] = updated
	return CreateResult{Secret: updated, Rotated: true, PreviousVersion: previous}, nil
}

func (m *Memory) Get(_ context.Context, projectID, name string) (Secret, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	secret, exists := m.secrets[keyOf(projectID, name)]
	if !exists {
		return Secret{}, ErrNotFound
	}
	return secret, nil
}

func (m *Memory) Delete(_ context.Context, projectID, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.secrets, keyOf(projectID, name))
	return nil
}

func (m *Memory) List(_ context.Context, projectID string) ([]Secret, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]Secret, 0, len(m.secrets))
	for _, secret := range m.secrets {
		if projectID == "" || secret.ProjectID == projectID {
			result = append(result, secret)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if !result[i].CreatedAt.Equal(result[j].CreatedAt) {
			return result[i].CreatedAt.Before(result[j].CreatedAt)
		}
		return result[i].ID < result[j].ID
	})
	return result, nil
}

func (m *Memory) RecordRotation(_ context.Context, rotation Rotation) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rotations = append(m.rotations, rotation)
	return nil
}

// Rotations returns the recorded rotation intents in order. It is the
// test-facing view of the emission intent that the plugin keeps until the
// event bus wiring lands.
func (m *Memory) Rotations() []Rotation {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]Rotation(nil), m.rotations...)
}
