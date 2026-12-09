package executor

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/horizon/orion/core/domain"
	registry "github.com/horizon/orion/core/services/plugin_registry"
	"github.com/horizon/orion/core/services/provider"
)

type memoryResourceRepo struct {
	mu   sync.Mutex
	byID map[string]*domain.Resource
}

func (r *memoryResourceRepo) Create(ctx context.Context, res *domain.Resource) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	clone := *res
	r.byID[res.ID] = &clone
	return nil
}

func (r *memoryResourceRepo) Get(ctx context.Context, id string) (*domain.Resource, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	res, ok := r.byID[id]
	if !ok {
		return nil, fmt.Errorf("resource not found: %s", id)
	}
	clone := *res
	return &clone, nil
}

func (r *memoryResourceRepo) Update(ctx context.Context, res *domain.Resource) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	clone := *res
	r.byID[res.ID] = &clone
	return nil
}

func (r *memoryResourceRepo) Delete(ctx context.Context, id string) error { return nil }
func (r *memoryResourceRepo) List(ctx context.Context, tenantID, projectID string) ([]*domain.Resource, error) {
	return nil, nil
}
func (r *memoryResourceRepo) ListByKind(ctx context.Context, kind, version string) ([]*domain.Resource, error) {
	return nil, nil
}
func (r *memoryResourceRepo) ListAll(ctx context.Context) ([]*domain.Resource, error) { return nil, nil }

type memoryRelationshipRepo struct {
	mu   sync.Mutex
	rels map[string]*domain.ResourceRelationship
}

func (r *memoryRelationshipRepo) Create(ctx context.Context, rel *domain.ResourceRelationship) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	clone := *rel
	r.rels[rel.ID] = &clone
	return nil
}

func (r *memoryRelationshipRepo) Get(ctx context.Context, id string) (*domain.ResourceRelationship, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rel, ok := r.rels[id]
	if !ok {
		return nil, fmt.Errorf("relationship not found: %s", id)
	}
	clone := *rel
	return &clone, nil
}

func (r *memoryRelationshipRepo) Update(ctx context.Context, rel *domain.ResourceRelationship) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	clone := *rel
	r.rels[rel.ID] = &clone
	return nil
}

func (r *memoryRelationshipRepo) Delete(ctx context.Context, id string) error { return nil }
func (r *memoryRelationshipRepo) List(ctx context.Context, tenantID, projectID string) ([]*domain.ResourceRelationship, error) {
	return nil, nil
}

type memorySagaRepo struct{}

func (m *memorySagaRepo) CreateExecution(ctx context.Context, e *domain.RelationshipExecution) error {
	return nil
}
func (m *memorySagaRepo) GetExecution(ctx context.Context, id string) (*domain.RelationshipExecution, error) {
	return nil, nil
}
func (m *memorySagaRepo) UpdateExecution(ctx context.Context, e *domain.RelationshipExecution) error {
	return nil
}
func (m *memorySagaRepo) CreateStep(ctx context.Context, s *domain.SagaStepExecution) error { return nil }
func (m *memorySagaRepo) UpdateStep(ctx context.Context, s *domain.SagaStepExecution) error { return nil }
func (m *memorySagaRepo) ListStepsByExecution(ctx context.Context, executionID string) ([]*domain.SagaStepExecution, error) {
	return nil, nil
}

func newTestExecutor(rel *domain.ResourceRelationship) *PluginExecutor {
	relRepo := &memoryRelationshipRepo{rels: map[string]*domain.ResourceRelationship{rel.ID: rel}}
	return NewPluginExecutor(
		registry.NewPluginRegistry(nil),
		provider.NewRegistry(nil),
		&memoryResourceRepo{byID: map[string]*domain.Resource{}},
		relRepo,
		&memorySagaRepo{},
	)
}

// TestDetachResourcesRequiresActiveRelationship proves the detach state
// gate before any workflow is scheduled.
func TestDetachResourcesRequiresActiveRelationship(t *testing.T) {
	executor := newTestExecutor(&domain.ResourceRelationship{
		ID:    "rel-1",
		State: domain.RelationshipStatePending,
	})

	_, err := executor.DetachResources(context.Background(), "rel-1")
	if err == nil || !strings.Contains(err.Error(), "ACTIVE") {
		t.Fatalf("expected ACTIVE state error, got %v", err)
	}
}

// TestAttachResourcesRejectsActiveRelationship proves the attach state gate
// (a relationship must be PENDING or ERROR before attaching).
func TestAttachResourcesRejectsActiveRelationship(t *testing.T) {
	executor := newTestExecutor(&domain.ResourceRelationship{
		ID:    "rel-1",
		State: domain.RelationshipStateActive,
	})

	_, err := executor.AttachResources(context.Background(), "rel-1")
	if err == nil || !strings.Contains(err.Error(), "PENDING") {
		t.Fatalf("expected PENDING state error, got %v", err)
	}
}
