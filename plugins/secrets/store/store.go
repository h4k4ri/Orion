// Package store defines the persistence contract of the secrets plugin and
// ships two implementations: an in-memory store used by tests and by plugins
// without a database, and a PostgreSQL store selected by
// ORION_SECRETS_DATABASE_URL.
//
// The stored value is sensitive: it is written to the store and read back by
// the accessSecret handler only. No store method logs it, and error messages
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

// Secret is one stored secret version row. The secret is keyed by
// (ProjectID, Name): that pair is the upsert identity of the plugin.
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

// CreateSecret is the input of Store.Create. ID is the identifier generated
// by the domain ("secret-<8hex>") and is used only when the (projectID, name)
// pair does not exist yet; a rotation keeps the original identifier.
type CreateSecret struct {
	ID        string
	ProjectID string
	Name      string
	Value     string
	Type      string
	Now       time.Time
}

// CreateResult reports what Store.Create did. Rotated is true when the
// (projectID, name) pair already existed and the value was replaced by a new
// version. PreviousVersion holds the version before the rotation and is empty
// for a fresh insert.
type CreateResult struct {
	Secret          Secret
	Rotated         bool
	PreviousVersion string
}

// Rotation is the recorded intent to publish orion.io/secret.rotated. The
// plugin has no outbound event bus yet, so every rotation is persisted here:
// tests (and the future event-bus wiring) consult exactly what would be
// emitted, without the plugin ever logging the secret value.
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
	// version is incremented ("v1" -> "v2") and Rotated is reported.
	Create(ctx context.Context, in CreateSecret) (CreateResult, error)
	// Get returns the current secret for (projectID, name), or ErrNotFound.
	Get(ctx context.Context, projectID, name string) (Secret, error)
	// Delete removes the secret for (projectID, name). Deleting a missing
	// secret succeeds: the operation is idempotent.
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
// unparsable version still moves forward to "v2", so an upsert never keeps
// the previous version.
func NextVersion(current string) string {
	number := 1
	if trimmed := strings.TrimPrefix(current, "v"); trimmed != current {
		if parsed, err := strconv.Atoi(trimmed); err == nil {
			number = parsed
		}
	}
	return fmt.Sprintf("v%d", number+1)
}
