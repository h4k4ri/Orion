// Package store defines the persistence contract of the secrets plugin with
// in-memory and PostgreSQL implementations.
//
// The stored value is sensitive: no store method logs it and error messages
// never embed it.
package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ErrNotFound is returned when the requested secret does not exist.
var ErrNotFound = errors.New("store: not found")

// Secret is one stored secret version row, keyed by (ProjectID, Name).
type Secret struct {
	ID        string
	ProjectID string
	Name      string
	Value     string
	Version   string
	Type      string
	CreatedAt time.Time
	UpdatedAt time.Time
	RotatedAt time.Time
}

// CreateSecret is the input of Store.Create. ID is used only for a fresh
// insert; a rotation keeps the original identifier.
type CreateSecret struct {
	ID        string
	ProjectID string
	Name      string
	Value     string
	Type      string
	Now       time.Time
}

// CreateResult reports what Store.Create did. Rotated is true when the value
// was replaced and PreviousVersion holds the version before it.
type CreateResult struct {
	Secret          Secret
	Rotated         bool
	PreviousVersion string
}

// Rotation is the recorded intent to publish orion.io/secret.rotated. The
// plugin has no outbound event bus yet, so rotations are persisted here and
// never logged with the secret value.
type Rotation struct {
	ProjectID       string
	Name            string
	Version         string
	PreviousVersion string
	At              time.Time
}

// Store is the persistence contract of the secrets plugin. Every method is
// safe for concurrent use.
type Store interface {
	// Close releases the underlying resources.
	Close() error

	// Create stores in and returns the stored secret. When the
	// (projectID, name) pair already exists the value is replaced, the
	// version is incremented and Rotated is reported.
	Create(ctx context.Context, in CreateSecret) (CreateResult, error)
	// Get returns the current secret for (projectID, name), or ErrNotFound.
	Get(ctx context.Context, projectID, name string) (Secret, error)
	// Delete removes the secret for (projectID, name); deleting a missing
	// secret succeeds.
	Delete(ctx context.Context, projectID, name string) error
	// List returns the secrets of a project, or every secret when projectID
	// is empty, ordered by creation time.
	List(ctx context.Context, projectID string) ([]Secret, error)
	// RecordRotation stores the rotation intent of a successful upsert.
	RecordRotation(ctx context.Context, rotation Rotation) error
}

// ValidateKey rejects an upsert without its identity.
func ValidateKey(projectID, name string) error {
	if projectID == "" {
		return fmt.Errorf("store: projectId is required")
	}
	if name == "" {
		return fmt.Errorf("store: name is required")
	}
	return nil
}

// NextVersion renders the version that follows current: "v1" -> "v2". An
// unparsable version still moves forward to "v2".
func NextVersion(current string) string {
	number := 1
	if trimmed := strings.TrimPrefix(current, "v"); trimmed != current {
		if parsed, err := strconv.Atoi(trimmed); err == nil {
			number = parsed
		}
	}
	return fmt.Sprintf("v%d", number+1)
}
