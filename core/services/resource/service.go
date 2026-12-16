package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/google/uuid"
	"github.com/horizon/orion/core/domain"
	"github.com/horizon/orion/core/events"
	"github.com/horizon/orion/core/ports"
	"github.com/horizon/orion/core/runtime"
	operationservice "github.com/horizon/orion/core/services/operation"
)

type ResourceService struct {
	resourceRepo ports.ResourceRepository
	providerRepo ports.ProviderRepository
	runtime      *runtime.ResourceRuntime
	operations   *operationservice.OperationService
	events       *events.Emitter
}

func NewResourceService(
	resourceRepo ports.ResourceRepository,
	providerRepo ports.ProviderRepository,
	rt *runtime.ResourceRuntime,
	operations *operationservice.OperationService,
	emitters ...*events.Emitter,
) *ResourceService {
	svc := &ResourceService{
		resourceRepo: resourceRepo,
		providerRepo: providerRepo,
		runtime:      rt,
		operations:   operations,
	}
	if len(emitters) > 0 {
		svc.events = emitters[0]
	}
	return svc
}

// emitStateChange enqueues eventType for res after the change was persisted.
// correlationID carries the request Idempotency-Key when there is one. Errors
// are logged instead of returned: the state change is already durable and
// failing the request afterwards would report a false negative to the caller.
func (s *ResourceService) emitStateChange(ctx context.Context, eventType string, res *domain.Resource, correlationID string) {
	if s.events == nil || res == nil {
		return
	}
	ev, err := events.NewWithData(eventType, events.SourceCore, res.TenantID, res.ProjectID, res.ID, correlationID, map[string]any{
		"kind":       res.Kind,
		"providerId": res.ProviderID,
		"state":      string(res.State),
		"generation": res.Generation,
	})
	if err != nil {
		log.Printf("resource %s: build %s event: %v", res.ID, eventType, err)
		return
	}
	if err := s.events.Enqueue(ctx, ev); err != nil {
		log.Printf("resource %s: enqueue %s event: %v", res.ID, eventType, err)
	}
}

type CreateResourceRequest struct {
	TenantID    string
	ProjectID   string
	Kind        string
	Version     string
	ProviderID  string
	DesiredSpec json.RawMessage
	// IdempotencyKey makes create retries resolve to the same resource
	// instead of provisioning a second one (roadmap: Idempotency-Key).
	IdempotencyKey string
}

type ResourceResponse struct {
	ID          string          `json:"id"`
	TenantID    string          `json:"tenantId"`
	ProjectID   string          `json:"projectId"`
	Kind        string          `json:"kind"`
	Version     string          `json:"version"`
	ProviderID  string          `json:"providerId"`
	State       string          `json:"state"`
	DesiredSpec json.RawMessage `json:"desiredSpec,omitempty"`
	ActualState json.RawMessage `json:"actualState,omitempty"`
	// OperationID is the operation that acted on the resource in this
	// response. It is populated on the create response so a consumer can
	// track the provisioning operation without a second lookup; read/list
	// responses leave it empty (use GET /v1/operations?resourceId=...).
	OperationID string    `json:"operationId,omitempty"`
	Generation  int64     `json:"generation"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

func (s *ResourceService) CreateResource(ctx context.Context, req *CreateResourceRequest) (*ResourceResponse, error) {
	if req.IdempotencyKey != "" && s.operations != nil {
		if existing, err := s.operations.GetByIdempotencyKey(ctx, req.IdempotencyKey); err == nil && existing != nil {
			if recorded, getErr := s.resourceRepo.Get(ctx, existing.Resource); getErr == nil {
				resp := toResourceResponse(recorded)
				resp.OperationID = existing.OperationID
				return resp, nil
			}
		}
	}

	_, err := s.providerRepo.Get(ctx, req.ProviderID)
	if err != nil {
		return nil, fmt.Errorf("provider not found: %w", err)
	}

	resource := &domain.Resource{
		ID:          fmt.Sprintf("orion-%s", uuid.New().String()[:8]),
		TenantID:    req.TenantID,
		ProjectID:   req.ProjectID,
		Kind:        req.Kind,
		Version:     req.Version,
		ProviderID:  req.ProviderID,
		State:       domain.ResourceStatePending,
		DesiredSpec: req.DesiredSpec,
		Generation:  1,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}

	if err := s.resourceRepo.Create(ctx, resource); err != nil {
		return nil, fmt.Errorf("failed to create resource: %w", err)
	}

	// The provisioning itself runs asynchronously in ResourceRuntime, so the
	// durable resource.created for the initial (PENDING) state is emitted on
	// this synchronous path, right after the resource is persisted.
	s.emitStateChange(ctx, events.KindResourceCreated, resource, req.IdempotencyKey)

	// Record the operation synchronously so a retried request with the same
	// Idempotency-Key resolves to this resource even before the asynchronous
	// invocation finishes. ResourceRuntime reuses the same key and will not
	// create a second operation record.
	var operationID string
	if s.operations != nil {
		key := req.IdempotencyKey
		if key == "" {
			key = fmt.Sprintf("%s:create", resource.ID)
		}
		op, err := s.operations.CreateOperation(ctx, &operationservice.CreateOperationRequest{
			IdempotencyKey: key,
			TenantID:       resource.TenantID,
			ProjectID:      resource.ProjectID,
			ResourceID:     resource.ID,
			ProviderID:     resource.ProviderID,
			OperationName:  "create",
			MaxAttempts:    1,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to record create operation: %w", err)
		}
		operationID = op.OperationID
	}

	if err := s.runtime.StartResource(ctx, resource.ID, "create", req.DesiredSpec, req.IdempotencyKey); err != nil {
		return nil, fmt.Errorf("failed to start resource operation: %w", err)
	}

	response := toResourceResponse(resource)
	response.OperationID = operationID
	return response, nil
}

func (s *ResourceService) GetResource(ctx context.Context, id string) (*ResourceResponse, error) {
	resource, err := s.resourceRepo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return toResourceResponse(resource), nil
}

func (s *ResourceService) DeleteResource(ctx context.Context, id string) error {
	resource, err := s.resourceRepo.Get(ctx, id)
	if err != nil {
		return err
	}

	if resource.State == domain.ResourceStateDeleting || resource.State == domain.ResourceStateDeleted {
		return fmt.Errorf("resource already being deleted or deleted")
	}

	resource.State = domain.ResourceStateDeleting
	resource.Generation++
	if err := s.resourceRepo.Update(ctx, resource); err != nil {
		return fmt.Errorf("failed to update resource state: %w", err)
	}

	s.emitStateChange(ctx, events.KindResourceDeleted, resource, "")

	return s.runtime.StartResource(ctx, resource.ID, "delete", nil, "")
}

func (s *ResourceService) ListResources(ctx context.Context, tenantID, projectID string) ([]*ResourceResponse, error) {
	resources, err := s.resourceRepo.List(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}

	responses := make([]*ResourceResponse, len(resources))
	for i, r := range resources {
		responses[i] = toResourceResponse(r)
	}
	return responses, nil
}

func (s *ResourceService) UpdateResource(ctx context.Context, id string, desiredSpec json.RawMessage) (*ResourceResponse, error) {
	resource, err := s.resourceRepo.Get(ctx, id)
	if err != nil {
		return nil, err
	}

	if resource.State != domain.ResourceStateAvailable {
		return nil, fmt.Errorf("resource must be in AVAILABLE state to update, current: %s", resource.State)
	}

	resource.DesiredSpec = desiredSpec
	resource.State = domain.ResourceStateUpdating
	resource.Generation++

	if err := s.resourceRepo.Update(ctx, resource); err != nil {
		return nil, fmt.Errorf("failed to update resource: %w", err)
	}

	s.emitStateChange(ctx, events.KindResourceUpdated, resource, "")

	if err := s.runtime.StartResource(ctx, resource.ID, "update", desiredSpec, ""); err != nil {
		return nil, fmt.Errorf("failed to start update operation: %w", err)
	}

	return toResourceResponse(resource), nil
}

func toResourceResponse(r *domain.Resource) *ResourceResponse {
	return &ResourceResponse{
		ID:          r.ID,
		TenantID:    r.TenantID,
		ProjectID:   r.ProjectID,
		Kind:        r.Kind,
		Version:     r.Version,
		ProviderID:  r.ProviderID,
		State:       string(r.State),
		DesiredSpec: r.DesiredSpec,
		ActualState: r.ActualState,
		Generation:  r.Generation,
		CreatedAt:   r.CreatedAt,
		UpdatedAt:   r.UpdatedAt,
	}
}
