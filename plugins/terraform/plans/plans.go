// Package plans records the change plans generated for a stack workspace and
// drives them through their lifecycle: PENDING → APPROVED|REJECTED → APPLIED.
package plans

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// Status is the lifecycle status of a plan.
type Status string

const (
	StatusPending  Status = "PENDING"
	StatusApproved Status = "APPROVED"
	StatusRejected Status = "REJECTED"
	StatusApplied  Status = "APPLIED"
)

// Plan errors.
var (
	ErrNotFound          = errors.New("plan not found")
	ErrInvalidTransition = errors.New("plan status transition not allowed")
)

// Plan is one recorded change plan.
type Plan struct {
	ID        string    `json:"id"`
	Stack     string    `json:"stack"`
	Workspace string    `json:"workspace"`
	Diff      string    `json:"diff"`
	Status    Status    `json:"status"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Registry holds the recorded plans. It is safe for concurrent use.
type Registry struct {
	mu    sync.Mutex
	seq   int
	plans map[string]*Plan
}

// New returns an empty plan registry.
func New() *Registry {
	return &Registry{plans: make(map[string]*Plan)}
}

// Generate records a new plan in PENDING status for the stack workspace.
func (r *Registry) Generate(stack, workspace, diff string) Plan {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	now := time.Now().UTC()
	plan := &Plan{
		ID:        newID(r.seq),
		Stack:     stack,
		Workspace: workspace,
		Diff:      diff,
		Status:    StatusPending,
		CreatedAt: now,
		UpdatedAt: now,
	}
	r.plans[plan.ID] = plan
	return plan.snapshot()
}

// Get returns a copy of the recorded plan.
func (r *Registry) Get(id string) (Plan, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	plan, ok := r.plans[id]
	if !ok {
		return Plan{}, false
	}
	return plan.snapshot(), true
}

// List returns every recorded plan ordered by creation time.
func (r *Registry) List() []Plan {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Plan, 0, len(r.plans))
	for _, plan := range r.plans {
		out = append(out, plan.snapshot())
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out
}

// Approve moves a PENDING plan to APPROVED. Only approved plans can be
// applied.
func (r *Registry) Approve(id string) (Plan, error) {
	return r.transition(id, StatusPending, StatusApproved)
}

// Reject moves a PENDING plan to REJECTED.
func (r *Registry) Reject(id string) (Plan, error) {
	return r.transition(id, StatusPending, StatusRejected)
}

// MarkApplied moves an APPROVED plan to APPLIED after a successful apply.
func (r *Registry) MarkApplied(id string) (Plan, error) {
	return r.transition(id, StatusApproved, StatusApplied)
}

// transition moves a plan from one status to another, atomically.
func (r *Registry) transition(id string, from, to Status) (Plan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	plan, ok := r.plans[id]
	if !ok {
		return Plan{}, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if plan.Status != from {
		return Plan{}, fmt.Errorf("%w: %s is %s, want %s", ErrInvalidTransition, id, plan.Status, from)
	}
	plan.Status = to
	plan.UpdatedAt = time.Now().UTC()
	return plan.snapshot(), nil
}

// snapshot copies a plan so callers cannot mutate the registry.
func (p *Plan) snapshot() Plan {
	return *p
}

// newID builds a readable, unique plan id such as "plan-9f3d3c1a".
func newID(seq int) string {
	var raw [4]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("plan-%d", seq)
	}
	return "plan-" + hex.EncodeToString(raw[:])
}
