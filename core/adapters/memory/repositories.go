package memory

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"github.com/horizon/orion/core/domain"
)

// ---------------------------------------------------------------------------
// ResourceRepository
// ---------------------------------------------------------------------------

// ResourceRepository is an in-memory ports.ResourceRepository.
type ResourceRepository struct {
	mu    sync.RWMutex
	items map[string]*domain.Resource
}

// NewResourceRepository returns an empty store.
func NewResourceRepository() *ResourceRepository {
	return &ResourceRepository{items: make(map[string]*domain.Resource)}
}

// Create stores a copy of res, rejecting a duplicate id.
func (r *ResourceRepository) Create(_ context.Context, res *domain.Resource) error {
	if res == nil || res.ID == "" {
		return fmt.Errorf("resource id is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.items[res.ID]; exists {
		return fmt.Errorf("%w: resource %s", ErrAlreadyExists, res.ID)
	}
	r.items[res.ID] = cloneResource(res)
	return nil
}

// Get returns a copy of the resource, or ErrNotFound.
func (r *ResourceRepository) Get(_ context.Context, id string) (*domain.Resource, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	res, ok := r.items[id]
	if !ok {
		return nil, fmt.Errorf("%w: resource %s", ErrNotFound, id)
	}
	return cloneResource(res), nil
}

// Update replaces the stored resource, or reports ErrNotFound.
func (r *ResourceRepository) Update(_ context.Context, res *domain.Resource) error {
	if res == nil || res.ID == "" {
		return fmt.Errorf("resource id is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.items[res.ID]; !ok {
		return fmt.Errorf("%w: resource %s", ErrNotFound, res.ID)
	}
	r.items[res.ID] = cloneResource(res)
	return nil
}

// Delete removes the resource, or reports ErrNotFound.
func (r *ResourceRepository) Delete(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.items[id]; !ok {
		return fmt.Errorf("%w: resource %s", ErrNotFound, id)
	}
	delete(r.items, id)
	return nil
}

// List returns the resources of a tenant/project pair ordered by id.
func (r *ResourceRepository) List(_ context.Context, tenantID, projectID string) ([]*domain.Resource, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*domain.Resource, 0)
	for _, res := range r.items {
		if res.TenantID == tenantID && res.ProjectID == projectID {
			out = append(out, cloneResource(res))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// ListByKind returns the resources of a kind/version pair ordered by id.
func (r *ResourceRepository) ListByKind(_ context.Context, kind, version string) ([]*domain.Resource, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*domain.Resource, 0)
	for _, res := range r.items {
		if res.Kind == kind && res.Version == version {
			out = append(out, cloneResource(res))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// ListAll returns every stored resource ordered by id.
func (r *ResourceRepository) ListAll(_ context.Context) ([]*domain.Resource, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*domain.Resource, 0, len(r.items))
	for _, res := range r.items {
		out = append(out, cloneResource(res))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// ---------------------------------------------------------------------------
// OperationRepository
// ---------------------------------------------------------------------------

// OperationRepository is an in-memory ports.OperationRepository.
type OperationRepository struct {
	mu    sync.RWMutex
	items map[string]*domain.Operation
}

// NewOperationRepository returns an empty store.
func NewOperationRepository() *OperationRepository {
	return &OperationRepository{items: make(map[string]*domain.Operation)}
}

// Create stores a copy of op, rejecting a duplicate operation id.
func (o *OperationRepository) Create(_ context.Context, op *domain.Operation) error {
	if op == nil || op.OperationID == "" {
		return fmt.Errorf("operation id is required")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, exists := o.items[op.OperationID]; exists {
		return fmt.Errorf("%w: operation %s", ErrAlreadyExists, op.OperationID)
	}
	o.items[op.OperationID] = cloneOperation(op)
	return nil
}

// Get returns a copy of the operation, or ErrNotFound.
func (o *OperationRepository) Get(_ context.Context, id string) (*domain.Operation, error) {
	o.mu.RLock()
	defer o.mu.RUnlock()
	op, ok := o.items[id]
	if !ok {
		return nil, fmt.Errorf("%w: operation %s", ErrNotFound, id)
	}
	return cloneOperation(op), nil
}

// Update replaces the stored operation, or reports ErrNotFound.
func (o *OperationRepository) Update(_ context.Context, op *domain.Operation) error {
	if op == nil || op.OperationID == "" {
		return fmt.Errorf("operation id is required")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, ok := o.items[op.OperationID]; !ok {
		return fmt.Errorf("%w: operation %s", ErrNotFound, op.OperationID)
	}
	o.items[op.OperationID] = cloneOperation(op)
	return nil
}

// ListByResource returns the operations of a resource ordered by id.
func (o *OperationRepository) ListByResource(_ context.Context, resource string) ([]*domain.Operation, error) {
	o.mu.RLock()
	defer o.mu.RUnlock()
	out := make([]*domain.Operation, 0)
	for _, op := range o.items {
		if op.Resource == resource {
			out = append(out, cloneOperation(op))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OperationID < out[j].OperationID })
	return out, nil
}

// GetByIdempotencyKey returns the operation recorded for key, or ErrNotFound.
func (o *OperationRepository) GetByIdempotencyKey(_ context.Context, key string) (*domain.Operation, error) {
	o.mu.RLock()
	defer o.mu.RUnlock()
	matches := make([]*domain.Operation, 0, 1)
	for _, op := range o.items {
		if key != "" && op.IdempotencyKey == key {
			matches = append(matches, op)
		}
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("%w: operation for idempotency key %q", ErrNotFound, key)
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].OperationID < matches[j].OperationID })
	return cloneOperation(matches[0]), nil
}

// ---------------------------------------------------------------------------
// ProviderRepository
// ---------------------------------------------------------------------------

// ProviderRepository is an in-memory ports.ProviderRepository.
type ProviderRepository struct {
	mu    sync.RWMutex
	items map[string]*domain.Provider
}

// NewProviderRepository returns an empty store.
func NewProviderRepository() *ProviderRepository {
	return &ProviderRepository{items: make(map[string]*domain.Provider)}
}

// Create stores a copy of p, rejecting a duplicate provider id.
func (p *ProviderRepository) Create(_ context.Context, prov *domain.Provider) error {
	if prov == nil || prov.ProviderID == "" {
		return fmt.Errorf("provider id is required")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, exists := p.items[prov.ProviderID]; exists {
		return fmt.Errorf("%w: provider %s", ErrAlreadyExists, prov.ProviderID)
	}
	p.items[prov.ProviderID] = cloneProvider(prov)
	return nil
}

// Get returns a copy of the provider, or ErrNotFound.
func (p *ProviderRepository) Get(_ context.Context, id string) (*domain.Provider, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	prov, ok := p.items[id]
	if !ok {
		return nil, fmt.Errorf("%w: provider %s", ErrNotFound, id)
	}
	return cloneProvider(prov), nil
}

// Update replaces the stored provider, or reports ErrNotFound.
func (p *ProviderRepository) Update(_ context.Context, prov *domain.Provider) error {
	if prov == nil || prov.ProviderID == "" {
		return fmt.Errorf("provider id is required")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.items[prov.ProviderID]; !ok {
		return fmt.Errorf("%w: provider %s", ErrNotFound, prov.ProviderID)
	}
	p.items[prov.ProviderID] = cloneProvider(prov)
	return nil
}

// Delete removes the provider, or reports ErrNotFound.
func (p *ProviderRepository) Delete(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.items[id]; !ok {
		return fmt.Errorf("%w: provider %s", ErrNotFound, id)
	}
	delete(p.items, id)
	return nil
}

// List returns every stored provider ordered by id.
func (p *ProviderRepository) List(_ context.Context) ([]*domain.Provider, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]*domain.Provider, 0, len(p.items))
	for _, prov := range p.items {
		out = append(out, cloneProvider(prov))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ProviderID < out[j].ProviderID })
	return out, nil
}

// ListByPlugin returns the providers of a plugin ordered by id.
func (p *ProviderRepository) ListByPlugin(_ context.Context, pluginID string) ([]*domain.Provider, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]*domain.Provider, 0)
	for _, prov := range p.items {
		if prov.PluginID == pluginID {
			out = append(out, cloneProvider(prov))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ProviderID < out[j].ProviderID })
	return out, nil
}

// ---------------------------------------------------------------------------
// RelationshipRepository
// ---------------------------------------------------------------------------

// RelationshipRepository is an in-memory ports.RelationshipRepository.
type RelationshipRepository struct {
	mu    sync.RWMutex
	items map[string]*domain.ResourceRelationship
}

// NewRelationshipRepository returns an empty store.
func NewRelationshipRepository() *RelationshipRepository {
	return &RelationshipRepository{items: make(map[string]*domain.ResourceRelationship)}
}

// Create stores a copy of rel, rejecting a duplicate id.
func (r *RelationshipRepository) Create(_ context.Context, rel *domain.ResourceRelationship) error {
	if rel == nil || rel.ID == "" {
		return fmt.Errorf("relationship id is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.items[rel.ID]; exists {
		return fmt.Errorf("%w: relationship %s", ErrAlreadyExists, rel.ID)
	}
	r.items[rel.ID] = cloneRelationship(rel)
	return nil
}

// Get returns a copy of the relationship, or ErrNotFound.
func (r *RelationshipRepository) Get(_ context.Context, id string) (*domain.ResourceRelationship, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rel, ok := r.items[id]
	if !ok {
		return nil, fmt.Errorf("%w: relationship %s", ErrNotFound, id)
	}
	return cloneRelationship(rel), nil
}

// Update replaces the stored relationship, or reports ErrNotFound.
func (r *RelationshipRepository) Update(_ context.Context, rel *domain.ResourceRelationship) error {
	if rel == nil || rel.ID == "" {
		return fmt.Errorf("relationship id is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.items[rel.ID]; !ok {
		return fmt.Errorf("%w: relationship %s", ErrNotFound, rel.ID)
	}
	r.items[rel.ID] = cloneRelationship(rel)
	return nil
}

// Delete removes the relationship, or reports ErrNotFound.
func (r *RelationshipRepository) Delete(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.items[id]; !ok {
		return fmt.Errorf("%w: relationship %s", ErrNotFound, id)
	}
	delete(r.items, id)
	return nil
}

// List returns the relationships of a tenant/project pair ordered by id.
func (r *RelationshipRepository) List(_ context.Context, tenantID, projectID string) ([]*domain.ResourceRelationship, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*domain.ResourceRelationship, 0)
	for _, rel := range r.items {
		if rel.TenantID == tenantID && rel.ProjectID == projectID {
			out = append(out, cloneRelationship(rel))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// ---------------------------------------------------------------------------
// SagaExecutionRepository
// ---------------------------------------------------------------------------

// SagaExecutionRepository is an in-memory ports.SagaExecutionRepository.
type SagaExecutionRepository struct {
	mu         sync.RWMutex
	executions map[string]*domain.RelationshipExecution
	steps      map[string]*domain.SagaStepExecution
}

// NewSagaExecutionRepository returns an empty store.
func NewSagaExecutionRepository() *SagaExecutionRepository {
	return &SagaExecutionRepository{
		executions: make(map[string]*domain.RelationshipExecution),
		steps:      make(map[string]*domain.SagaStepExecution),
	}
}

// CreateExecution stores a copy of e, rejecting a duplicate execution id.
func (s *SagaExecutionRepository) CreateExecution(_ context.Context, e *domain.RelationshipExecution) error {
	if e == nil || e.ExecutionID == "" {
		return fmt.Errorf("execution id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.executions[e.ExecutionID]; exists {
		return fmt.Errorf("%w: relationship execution %s", ErrAlreadyExists, e.ExecutionID)
	}
	s.executions[e.ExecutionID] = cloneExecution(e)
	return nil
}

// GetExecution returns a copy of the execution (including its steps), or
// ErrNotFound.
func (s *SagaExecutionRepository) GetExecution(_ context.Context, id string) (*domain.RelationshipExecution, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	exec, ok := s.executions[id]
	if !ok {
		return nil, fmt.Errorf("%w: relationship execution %s", ErrNotFound, id)
	}
	return cloneExecution(exec), nil
}

// UpdateExecution replaces the stored execution, or reports ErrNotFound.
func (s *SagaExecutionRepository) UpdateExecution(_ context.Context, e *domain.RelationshipExecution) error {
	if e == nil || e.ExecutionID == "" {
		return fmt.Errorf("execution id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.executions[e.ExecutionID]; !ok {
		return fmt.Errorf("%w: relationship execution %s", ErrNotFound, e.ExecutionID)
	}
	s.executions[e.ExecutionID] = cloneExecution(e)
	return nil
}

// CreateStep stores a copy of step, rejecting a duplicate step id.
func (s *SagaExecutionRepository) CreateStep(_ context.Context, step *domain.SagaStepExecution) error {
	if step == nil || step.StepID == "" {
		return fmt.Errorf("step id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.steps[step.StepID]; exists {
		return fmt.Errorf("%w: saga step %s", ErrAlreadyExists, step.StepID)
	}
	s.steps[step.StepID] = cloneStep(step)
	return nil
}

// UpdateStep replaces the stored step, or reports ErrNotFound.
func (s *SagaExecutionRepository) UpdateStep(_ context.Context, step *domain.SagaStepExecution) error {
	if step == nil || step.StepID == "" {
		return fmt.Errorf("step id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.steps[step.StepID]; !ok {
		return fmt.Errorf("%w: saga step %s", ErrNotFound, step.StepID)
	}
	s.steps[step.StepID] = cloneStep(step)
	return nil
}

// ListStepsByExecution returns the steps of an execution ordered by step
// index (ties broken by step id).
func (s *SagaExecutionRepository) ListStepsByExecution(_ context.Context, executionID string) ([]*domain.SagaStepExecution, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*domain.SagaStepExecution, 0)
	for _, step := range s.steps {
		if step.ExecutionID == executionID {
			out = append(out, cloneStep(step))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StepIndex != out[j].StepIndex {
			return out[i].StepIndex < out[j].StepIndex
		}
		return out[i].StepID < out[j].StepID
	})
	return out, nil
}
