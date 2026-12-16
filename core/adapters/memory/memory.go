// Package memory provides thread-safe in-memory implementations of the
// repository ports in core/ports, so a control-plane process can boot without
// PostgreSQL (development, tests and demos) through the same service and
// runtime code paths used against the postgres adapters.
//
// Values are handed out as deep copies, Update/Delete of an unknown row report
// ErrNotFound (the postgres adapter is a silent no-op for Update), and the
// context argument is accepted for port compatibility only: an in-memory store
// has no I/O to cancel.
package memory

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/horizon/orion/core/domain"
	"github.com/horizon/orion/core/ports"
)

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
