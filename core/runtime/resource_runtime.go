package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/horizon/orion/core/domain"
	"github.com/horizon/orion/core/ports"
	operationservice "github.com/horizon/orion/core/services/operation"
)

type ResourceRuntime struct {
	mu              sync.RWMutex
	running         map[string]*RunningResource
	resourceRepo    ports.ResourceRepository
	operations      *operationservice.OperationService
	executor        ResourceOperator
	pollingInterval time.Duration
}

type RunningResource struct {
	ResourceID string
	Operation  string
	Input      json.RawMessage
	StartedAt  time.Time
}

type ResourceOperator interface {
	InvokeResource(ctx context.Context, providerID, operation string, input json.RawMessage) (*InvokeResult, error)
}

type ResourceAwareOperator interface {
	InvokeResourceForResource(ctx context.Context, resource *domain.Resource, operation string, input json.RawMessage) (*InvokeResult, error)
}

type InvokeResult struct {
	Success   bool
	Output    json.RawMessage
	ErrorCode string
	ErrorMsg  string
}

func NewResourceRuntime(resourceRepo ports.ResourceRepository, executor ResourceOperator, operations *operationservice.OperationService) *ResourceRuntime {
	return &ResourceRuntime{
		running:         make(map[string]*RunningResource),
		resourceRepo:    resourceRepo,
		operations:      operations,
		executor:        executor,
		pollingInterval: 5 * time.Second,
	}
}

// StartResource schedules an asynchronous resource operation. The optional
// idempotencyKey is recorded on the operation so a retried request with the
// same Idempotency-Key resolves to the same operation instead of creating a
// second one.
func (r *ResourceRuntime) StartResource(ctx context.Context, resourceID, operation string, input json.RawMessage, idempotencyKey string) error {
	r.mu.Lock()
	if _, exists := r.running[resourceID]; exists {
		r.mu.Unlock()
		return fmt.Errorf("resource %s already has running operation", resourceID)
	}

	r.running[resourceID] = &RunningResource{
		ResourceID: resourceID,
		Operation:  operation,
		Input:      input,
		StartedAt:  time.Now(),
	}
	r.mu.Unlock()

	go r.runResourceOperation(ctx, resourceID, operation, input, idempotencyKey)

	return nil
}

func (r *ResourceRuntime) runResourceOperation(ctx context.Context, resourceID, operation string, input json.RawMessage, idempotencyKey string) {
	defer func() {
		r.mu.Lock()
		delete(r.running, resourceID)
		r.mu.Unlock()
	}()

	res, err := r.resourceRepo.Get(ctx, resourceID)
	if err != nil {
		log.Printf("Resource %s not found: %v", resourceID, err)
		return
	}

	// Derive the operation key when the caller has none, so the record is
	// deterministic and a repeated invocation of the same operation (for
	// example a retried delete) resolves to the same operation instead of
	// creating a second one.
	if idempotencyKey == "" {
		idempotencyKey = fmt.Sprintf("%s:%s", resourceID, operation)
	}

	// Record the operation so every resource lifecycle change is observable
	// through the operation store (roadmap: persist PROVISIONING, create
	// Operation, then invoke the plugin).
	var op *domain.Operation
	if r.operations != nil {
		op, err = r.operations.CreateOperation(ctx, &operationservice.CreateOperationRequest{
			IdempotencyKey: idempotencyKey,
			TenantID:       res.TenantID,
			ProjectID:      res.ProjectID,
			ResourceID:     res.ID,
			ProviderID:     res.ProviderID,
			OperationName:  operation,
			MaxAttempts:    1,
		})
		if err != nil {
			log.Printf("Resource %s: failed to record operation: %v", resourceID, err)
			op = nil
		} else if started, startErr := r.operations.StartOperation(ctx, op.OperationID); startErr == nil {
			op = started
		}
	}

	res.State = domain.ResourceStateProvisioning
	res.Generation++
	if err := r.resourceRepo.Update(ctx, res); err != nil {
		log.Printf("Failed to update resource state: %v", err)
		r.failOperation(ctx, op, "INTERNAL_ERROR", "failed to persist provisioning state")
		return
	}

	var result *InvokeResult
	if aware, ok := r.executor.(ResourceAwareOperator); ok {
		result, err = aware.InvokeResourceForResource(ctx, res, operation, input)
	} else {
		result, err = r.executor.InvokeResource(ctx, res.ProviderID, operation, input)
	}
	if err != nil {
		r.failResource(ctx, res, "INTERNAL_ERROR", err.Error())
		r.failOperation(ctx, op, "INTERNAL_ERROR", err.Error())
		return
	}

	if !result.Success {
		r.failResource(ctx, res, result.ErrorCode, result.ErrorMsg)
		r.failOperation(ctx, op, result.ErrorCode, result.ErrorMsg)
		return
	}

	if operation == "delete" {
		res.State = domain.ResourceStateDeleted
		now := time.Now()
		res.DeletedAt = &now
	} else {
		res.State = domain.ResourceStateAvailable
		res.ActualState = result.Output
		res.ObservedGeneration = res.Generation
		now := time.Now()
		res.ObservedAt = &now
	}

	if err := r.resourceRepo.Update(ctx, res); err != nil {
		log.Printf("Failed to update resource: %v", err)
	}

	if op != nil && r.operations != nil {
		if _, err := r.operations.SucceedOperation(ctx, op.OperationID, result.Output); err != nil {
			log.Printf("Failed to mark operation %s succeeded: %v", op.OperationID, err)
		}
	}

	log.Printf("Resource %s operation %s completed successfully", resourceID, operation)
}

// failOperation marks the recorded operation as failed. OperationService
// owns the attempt accounting; with MaxAttempts=1 the first failure is
// terminal.
func (r *ResourceRuntime) failOperation(ctx context.Context, op *domain.Operation, errorCode, errorMsg string) {
	if op == nil || r.operations == nil {
		return
	}
	if _, err := r.operations.FailOperation(ctx, op.OperationID, errorCode, errorMsg); err != nil {
		log.Printf("Failed to mark operation %s failed: %v", op.OperationID, err)
	}
}

func (r *ResourceRuntime) failResource(ctx context.Context, res *domain.Resource, errorCode, errorMsg string) {
	res.State = domain.ResourceStateError
	res.Generation++

	if err := r.resourceRepo.Update(ctx, res); err != nil {
		log.Printf("Failed to update resource error state: %v", err)
	}

	log.Printf("Resource %s failed: %s - %s", res.ID, errorCode, errorMsg)
}

func (r *ResourceRuntime) StopResource(ctx context.Context, resourceID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	rr, exists := r.running[resourceID]
	if !exists {
		return fmt.Errorf("no running operation for resource %s", resourceID)
	}

	delete(r.running, resourceID)
	log.Printf("Stopped operation %s for resource %s (started at %s)", rr.Operation, resourceID, rr.StartedAt)
	return nil
}

func (r *ResourceRuntime) GetRunning(ctx context.Context, resourceID string) (*RunningResource, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	rr, exists := r.running[resourceID]
	return rr, exists
}

func (r *ResourceRuntime) ListRunning(ctx context.Context) []*RunningResource {
	r.mu.RLock()
	defer r.mu.RUnlock()

	result := make([]*RunningResource, 0, len(r.running))
	for _, rr := range r.running {
		result = append(result, rr)
	}
	return result
}
