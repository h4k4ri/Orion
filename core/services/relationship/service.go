package service

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/horizon/orion/core/domain"
	"github.com/horizon/orion/core/ports"
)

type RelationshipService struct {
	relationshipRepo ports.RelationshipRepository
	resourceRepo     ports.ResourceRepository
	sagaRepo         ports.SagaExecutionRepository
	sagaExecutor     SagaExecutor
}

// SagaExecutor is the single saga implementation for relationship
// attach/detach (implemented by PluginExecutor). The service is a thin
// facade: it owns CRUD and validation, the executor owns workflow
// execution, steps and compensation.
type SagaExecutor interface {
	AttachResources(ctx context.Context, relationshipID string) (*domain.RelationshipExecution, error)
	DetachResources(ctx context.Context, relationshipID string) (*domain.RelationshipExecution, error)
}

func NewRelationshipService(
	relationshipRepo ports.RelationshipRepository,
	resourceRepo ports.ResourceRepository,
	sagaRepo ports.SagaExecutionRepository,
	sagaExecutor ...SagaExecutor,
) *RelationshipService {
	var executor SagaExecutor
	if len(sagaExecutor) > 0 {
		executor = sagaExecutor[0]
	}
	return &RelationshipService{
		relationshipRepo: relationshipRepo,
		resourceRepo:     resourceRepo,
		sagaRepo:         sagaRepo,
		sagaExecutor:     executor,
	}
}

type CreateRelationshipRequest struct {
	TenantID         string
	ProjectID        string
	RelationshipKind string
	SourceResourceID string
	TargetResourceID string
	Config           json.RawMessage
}

type RelationshipResponse struct {
	ID               string          `json:"id"`
	RelationshipKind string          `json:"relationshipKind"`
	TenantID         string          `json:"tenantId"`
	ProjectID        string          `json:"projectId"`
	SourceResourceID string          `json:"sourceResourceId"`
	TargetResourceID string          `json:"targetResourceId"`
	State            string          `json:"state"`
	Config           json.RawMessage `json:"config,omitempty"`
	Generation       int64           `json:"generation"`
	CreatedAt        time.Time       `json:"createdAt"`
	UpdatedAt        time.Time       `json:"updatedAt"`
}

func (s *RelationshipService) CreateRelationship(ctx context.Context, req *CreateRelationshipRequest) (*RelationshipResponse, error) {
	source, err := s.resourceRepo.Get(ctx, req.SourceResourceID)
	if err != nil {
		return nil, fmt.Errorf("source resource not found: %w", err)
	}

	target, err := s.resourceRepo.Get(ctx, req.TargetResourceID)
	if err != nil {
		return nil, fmt.Errorf("target resource not found: %w", err)
	}

	if source.State != domain.ResourceStateAvailable {
		return nil, fmt.Errorf("source resource must be AVAILABLE, got: %s", source.State)
	}
	if target.State != domain.ResourceStateAvailable {
		return nil, fmt.Errorf("target resource must be AVAILABLE, got: %s", target.State)
	}

	relationship := &domain.ResourceRelationship{
		ID:               fmt.Sprintf("rel-%s", uuid.New().String()[:8]),
		RelationshipKind: req.RelationshipKind,
		TenantID:         req.TenantID,
		ProjectID:        req.ProjectID,
		SourceResourceID: req.SourceResourceID,
		TargetResourceID: req.TargetResourceID,
		State:            domain.RelationshipStatePending,
		Config:           req.Config,
		Generation:       1,
		CreatedAt:        time.Now(),
		UpdatedAt:        time.Now(),
	}

	if err := s.relationshipRepo.Create(ctx, relationship); err != nil {
		return nil, fmt.Errorf("failed to create relationship: %w", err)
	}

	return toRelationshipResponse(relationship), nil
}

func (s *RelationshipService) GetRelationship(ctx context.Context, id string) (*RelationshipResponse, error) {
	rel, err := s.relationshipRepo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return toRelationshipResponse(rel), nil
}

// Attach starts the attach saga through the saga executor. The executor
// validates the relationship state and runs steps and compensation.
func (s *RelationshipService) Attach(ctx context.Context, relationshipID string) (*domain.RelationshipExecution, error) {
	if s.sagaExecutor == nil {
		return nil, fmt.Errorf("saga executor is not configured")
	}
	return s.sagaExecutor.AttachResources(ctx, relationshipID)
}

// Detach starts the detach saga through the saga executor. The executor
// validates the relationship state and runs steps and compensation.
func (s *RelationshipService) Detach(ctx context.Context, relationshipID string) (*domain.RelationshipExecution, error) {
	if s.sagaExecutor == nil {
		return nil, fmt.Errorf("saga executor is not configured")
	}
	return s.sagaExecutor.DetachResources(ctx, relationshipID)
}

func (s *RelationshipService) ListRelationships(ctx context.Context, tenantID, projectID string) ([]*RelationshipResponse, error) {
	rels, err := s.relationshipRepo.List(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}

	responses := make([]*RelationshipResponse, len(rels))
	for i, r := range rels {
		responses[i] = toRelationshipResponse(r)
	}
	return responses, nil
}

func toRelationshipResponse(r *domain.ResourceRelationship) *RelationshipResponse {
	return &RelationshipResponse{
		ID:               r.ID,
		RelationshipKind: r.RelationshipKind,
		TenantID:         r.TenantID,
		ProjectID:        r.ProjectID,
		SourceResourceID: r.SourceResourceID,
		TargetResourceID: r.TargetResourceID,
		State:            string(r.State),
		Config:           r.Config,
		Generation:       r.Generation,
		CreatedAt:        r.CreatedAt,
		UpdatedAt:        r.UpdatedAt,
	}
}
