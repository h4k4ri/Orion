package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SchemaDDL creates the secrets table. It runs on startup with
// CREATE TABLE IF NOT EXISTS so an existing database is never rewritten. The
// unique index enforces the (project_id, name) upsert identity.
const SchemaDDL = `
CREATE TABLE IF NOT EXISTS secrets (
	id         TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	name       TEXT NOT NULL,
	value      TEXT NOT NULL,
	version    TEXT NOT NULL,
	type       TEXT NOT NULL DEFAULT 'opaque',
	rotated_at TIMESTAMPTZ NOT NULL,
	created_at TIMESTAMPTZ NOT NULL,
	updated_at TIMESTAMPTZ NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS secrets_project_name_idx
	ON secrets (project_id, name);
`

type pgxPool interface {
	Close()
	Ping(ctx context.Context) error
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Postgres stores secrets in PostgreSQL through pgx. The schema is applied on
// open. The value is never written to logs or included in errors.
type Postgres struct {
	pool pgxPool
}

var _ Store = (*Postgres)(nil)

// NewPostgres connects to dsn, applies SchemaDDL and returns a ready store.
func NewPostgres(ctx context.Context, dsn string) (*Postgres, error) {
	if dsn == "" {
		return nil, fmt.Errorf("store: postgres dsn is required")
	}
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("store: parse database url: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("store: connect to database: %w", err)
	}
	return openPostgres(ctx, pool)
}

func openPostgres(ctx context.Context, pool pgxPool) (*Postgres, error) {
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("store: ping database: %w", err)
	}
	if _, err := pool.Exec(ctx, SchemaDDL); err != nil {
		pool.Close()
		return nil, fmt.Errorf("store: apply secrets schema: %w", err)
	}
	return &Postgres{pool: pool}, nil
}

// Close releases the connection pool.
func (p *Postgres) Close() error {
	p.pool.Close()
	return nil
}

// Create upserts by (project_id, name) inside one transaction. The row lock
// serializes concurrent rotations so versions stay consecutive.
func (p *Postgres) Create(ctx context.Context, in CreateSecret) (CreateResult, error) {
	if err := ValidateKey(in.ProjectID, in.Name); err != nil {
		return CreateResult{}, err
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return CreateResult{}, fmt.Errorf("store: begin create: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		currentVersion string
		createdAt      time.Time
		existingType   string
	)
	err = tx.QueryRow(ctx, `
		SELECT version, created_at, type
		FROM secrets
		WHERE project_id = $1 AND name = $2
		FOR UPDATE`, in.ProjectID, in.Name).Scan(&currentVersion, &createdAt, &existingType)

	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if _, err := tx.Exec(ctx, `
			INSERT INTO secrets (id, project_id, name, value, version, type, rotated_at, created_at, updated_at)
			VALUES ($1, $2, $3, $4, 'v1', $5, $6, $6, $6)`,
			in.ID, in.ProjectID, in.Name, in.Value, in.Type, now); err != nil {
			return CreateResult{}, fmt.Errorf("store: insert secret: %w", err)
		}
		secret := Secret{
			ID: in.ID, ProjectID: in.ProjectID, Name: in.Name, Value: in.Value,
			Version: "v1", Type: in.Type, CreatedAt: now, UpdatedAt: now, RotatedAt: now,
		}
		if err := tx.Commit(ctx); err != nil {
			return CreateResult{}, fmt.Errorf("store: commit create: %w", err)
		}
		return CreateResult{Secret: secret}, nil

	case err != nil:
		return CreateResult{}, fmt.Errorf("store: read secret for upsert: %w", err)
	}

	next := NextVersion(currentVersion)
	secretType := in.Type
	if secretType == "" {
		secretType = existingType
	}
	if _, err := tx.Exec(ctx, `
		UPDATE secrets
		SET value = $1,
		    version = $2,
		    type = CASE WHEN $3 <> '' THEN $3 ELSE secrets.type END,
		    rotated_at = $4,
		    updated_at = $4
		WHERE project_id = $5 AND name = $6`,
		in.Value, next, secretType, now, in.ProjectID, in.Name); err != nil {
		return CreateResult{}, fmt.Errorf("store: rotate secret: %w", err)
	}
	secret := Secret{
		ID: in.ID, ProjectID: in.ProjectID, Name: in.Name, Value: in.Value,
		Version: next, Type: secretType, CreatedAt: createdAt, UpdatedAt: now, RotatedAt: now,
	}
	if err := tx.Commit(ctx); err != nil {
		return CreateResult{}, fmt.Errorf("store: commit rotate: %w", err)
	}
	return CreateResult{Secret: secret, Rotated: true, PreviousVersion: currentVersion}, nil
}

func (p *Postgres) Get(ctx context.Context, projectID, name string) (Secret, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT id, project_id, name, value, version, type, created_at, updated_at, rotated_at
		FROM secrets
		WHERE project_id = $1 AND name = $2`, projectID, name)
	var secret Secret
	if err := row.Scan(&secret.ID, &secret.ProjectID, &secret.Name, &secret.Value,
		&secret.Version, &secret.Type, &secret.CreatedAt, &secret.UpdatedAt, &secret.RotatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Secret{}, ErrNotFound
		}
		return Secret{}, fmt.Errorf("store: read secret: %w", err)
	}
	return secret, nil
}

// Delete removes the secret for (project_id, name).
func (p *Postgres) Delete(ctx context.Context, projectID, name string) error {
	if _, err := p.pool.Exec(ctx, `
		DELETE FROM secrets WHERE project_id = $1 AND name = $2`, projectID, name); err != nil {
		return fmt.Errorf("store: delete secret: %w", err)
	}
	return nil
}

func (p *Postgres) List(ctx context.Context, projectID string) ([]Secret, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id, project_id, name, value, version, type, created_at, updated_at, rotated_at
		FROM secrets
		WHERE $1 = '' OR project_id = $1
		ORDER BY created_at, id`, projectID)
	if err != nil {
		return nil, fmt.Errorf("store: list secrets: %w", err)
	}
	defer rows.Close()

	result := make([]Secret, 0)
	for rows.Next() {
		var secret Secret
		if err := rows.Scan(&secret.ID, &secret.ProjectID, &secret.Name, &secret.Value,
			&secret.Version, &secret.Type, &secret.CreatedAt, &secret.UpdatedAt, &secret.RotatedAt); err != nil {
			return nil, fmt.Errorf("store: scan secret: %w", err)
		}
		result = append(result, secret)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate secrets: %w", err)
	}
	return result, nil
}

// RecordRotation stamps the rotation timestamp of the row. The version bump
// happens in Create; this persists the durable half of the rotation intent.
func (p *Postgres) RecordRotation(ctx context.Context, rotation Rotation) error {
	at := rotation.At
	if at.IsZero() {
		at = time.Now().UTC()
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE secrets SET rotated_at = $1, updated_at = $1
		WHERE project_id = $2 AND name = $3`, at, rotation.ProjectID, rotation.Name)
	if err != nil {
		return fmt.Errorf("store: record rotation: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
