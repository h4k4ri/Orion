// Package memory provides thread-safe, in-memory implementations of the
// repository ports declared in core/ports. They exist so a control-plane
// process can boot without PostgreSQL (development, tests and demos) while
// exercising the exact same service and runtime code paths used against the
// postgres adapters.
//
// Semantics mirrored from the postgres adapters:
//   - Get/List never return a deleted/missing row: they report ErrNotFound
//     (wrapped, so errors.Is works);
//   - Create rejects a duplicate primary key with ErrAlreadyExists;
//   - Update of an unknown row reports ErrNotFound (the postgres adapter is
//     silently a no-op there, the memory adapter is explicit);
//   - Delete of an unknown row reports ErrNotFound;
//   - every value handed out is a deep copy, so callers can mutate the
//     result without corrupting the store (concurrent readers are safe).
//
// The context argument is accepted for port compatibility and is not
// observed: an in-memory store has no I/O to cancel.
package memory

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/horizon/orion/core/domain"
	"github.com/horizon/orion/core/ports"
)

// Sentinel errors shared by every repository in this package.
var (
	// ErrNotFound is returned when the requested row does not exist.
	ErrNotFound = errors.New("not found")
	// ErrAlreadyExists is returned when Create would overwrite a row.
	ErrAlreadyExists = errors.New("already exists")
)

// IsNotFound reports whether err is (or wraps) the not-found sentinel.
func IsNotFound(err error) bool {
	return errors.Is(err, ErrNotFound)
}

// Compile-time assertions that the concrete stores satisfy the ports.
var (
	_ ports.ResourceRepository      = (*ResourceRepository)(nil)
	_ ports.OperationRepository     = (*OperationRepository)(nil)
	_ ports.ProviderRepository      = (*ProviderRepository)(nil)
	_ ports.RelationshipRepository  = (*RelationshipRepository)(nil)
	_ ports.SagaExecutionRepository = (*SagaExecutionRepository)(nil)
)

// cloneRaw copies a JSON payload so the stored row and the returned row never
// share the backing array.
func cloneRaw(raw json.RawMessage) json.RawMessage {
	if raw == nil {
		return nil
	}
	out := make(json.RawMessage, len(raw))
	copy(out, raw)
	return out
}

// cloneTime returns a copy of the optional timestamp pointer.
func cloneTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	out := *t
	return &out
}

func cloneResource(r *domain.Resource) *domain.Resource {
	if r == nil {
		return nil
	}
	out := *r
	out.DesiredSpec = cloneRaw(r.DesiredSpec)
	out.ActualState = cloneRaw(r.ActualState)
	out.ObservedAt = cloneTime(r.ObservedAt)
	out.DeletedAt = cloneTime(r.DeletedAt)
	return &out
}

func cloneOperation(op *domain.Operation) *domain.Operation {
	if op == nil {
		return nil
	}
	out := *op
	out.StartedAt = cloneTime(op.StartedAt)
	out.DeadlineAt = cloneTime(op.DeadlineAt)
	out.CompletedAt = cloneTime(op.CompletedAt)
	return &out
}

func cloneProvider(p *domain.Provider) *domain.Provider {
	if p == nil {
		return nil
	}
	out := *p
	out.Config = cloneRaw(p.Config)
	out.EffectiveCapabilities = cloneRaw(p.EffectiveCapabilities)
	return &out
}

func cloneRelationship(r *domain.ResourceRelationship) *domain.ResourceRelationship {
	if r == nil {
		return nil
	}
	out := *r
	out.Config = cloneRaw(r.Config)
	return &out
}

func cloneStep(s *domain.SagaStepExecution) *domain.SagaStepExecution {
	if s == nil {
		return nil
	}
	out := *s
	out.Input = cloneRaw(s.Input)
	out.Output = cloneRaw(s.Output)
	out.CompensationInput = cloneRaw(s.CompensationInput)
	out.StartedAt = cloneTime(s.StartedAt)
	out.CompletedAt = cloneTime(s.CompletedAt)
	return &out
}

func cloneExecution(e *domain.RelationshipExecution) *domain.RelationshipExecution {
	if e == nil {
		return nil
	}
	out := *e
	out.StartedAt = e.StartedAt
	out.CompletedAt = cloneTime(e.CompletedAt)
	if e.Steps != nil {
		steps := make([]domain.SagaStepExecution, len(e.Steps))
		for i := range e.Steps {
			steps[i] = *cloneStep(&e.Steps[i])
		}
		out.Steps = steps
	}
	return &out
}
