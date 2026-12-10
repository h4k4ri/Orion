package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/horizon/orion/core/domain"
	"github.com/horizon/orion/core/events"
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
	// events enqueues durable events on the outbox; optional (nil-safe).
	events *events.Emitter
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

// NewResourceRuntime builds the runtime. The optional variadic emitters keep
// every existing call site compiling; at most the first one is used.
func NewResourceRuntime(resourceRepo ports.ResourceRepository, executor ResourceOperator, operations *operationservice.OperationService, emitters ...*events.Emitter) *ResourceRuntime {
	rt := &ResourceRuntime{
		running:         make(map[string]*RunningResource),
		resourceRepo:    resourceRepo,
		operations:      operations,
		executor:        executor,
		pollingInterval: 5 * time.Second,
	}
	if len(emitters) > 0 {
		rt.events = emitters[0]
	}
	return rt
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
	// Every run terminates with operation.completed — success or failure —
	// so the outcome stays observable through the event outbox. The deferred
	// emit runs before the running-map cleanup.
	var res *domain.Resource
	opState := "failed"
	opError := ""
	var operationID string
	defer func() {
		r.emitOperationCompleted(ctx, res, operation, operationID, opState, opError, idempotencyKey)
		r.mu.Lock()
		delete(r.running, resourceID)
		r.mu.Unlock()
	}()

	var err error
	res, err = r.resourceRepo.Get(ctx, resourceID)
	if err != nil {
		log.Printf("Resource %s not found: %v", resourceID, err)
		opError = err.Error()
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
	if op != nil {
		operationID = op.OperationID
	}

	res.State = domain.ResourceStateProvisioning
	res.Generation++
	if err := r.resourceRepo.Update(ctx, res); err != nil {
		log.Printf("Failed to update resource state: %v", err)
		r.failOperation(ctx, op, "INTERNAL_ERROR", "failed to persist provisioning state")
		opError = "failed to persist provisioning state"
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
		opError = err.Error()
		return
	}

	if !result.Success {
		r.failResource(ctx, res, result.ErrorCode, result.ErrorMsg)
		r.failOperation(ctx, op, result.ErrorCode, result.ErrorMsg)
		opError = result.ErrorMsg
		return
	}

	opState = "succeeded"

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

	// The lifecycle change is durable now: emit resource.created after a
	// successful create and resource.deleted after a successful delete.
	switch operation {
	case "create":
		r.emitResourceEvent(ctx, events.KindResourceCreated, res, idempotencyKey)
	case "delete":
		r.emitResourceEvent(ctx, events.KindResourceDeleted, res, idempotencyKey)
	}

	if op != nil && r.operations != nil {
		if _, err := r.operations.SucceedOperation(ctx, op.OperationID, result.Output); err != nil {
			log.Printf("Failed to mark operation %s succeeded: %v", op.OperationID, err)
		}
	}

	log.Printf("Resource %s operation %s completed successfully", resourceID, operation)
}

// emitOperationCompleted enqueues operation.completed for a finished run with
// data {operationId, state[, error]}. res may be nil when the resource was
// never loaded. A nil emitter is a no-op.
func (r *ResourceRuntime) emitOperationCompleted(ctx context.Context, res *domain.Resource, operation, operationID, state, errMsg, correlationID string) {
	if r.events == nil {
		return
	}
	data := map[string]any{
		"operationId": operationID,
		"state":       state,
		"operation":   operation,
	}
	if errMsg != "" {
		data["error"] = errMsg
	}
	r.enqueue(ctx, events.KindOperationCompleted, res, correlationID, data)
}

// emitResourceEvent enqueues a resource lifecycle event carrying the persisted
// state. A nil emitter is a no-op.
func (r *ResourceRuntime) emitResourceEvent(ctx context.Context, eventType string, res *domain.Resource, correlationID string) {
	if r.events == nil || res == nil {
		return
	}
	r.enqueue(ctx, eventType, res, correlationID, map[string]any{
		"kind":       res.Kind,
		"providerId": res.ProviderID,
		"state":      string(res.State),
		"generation": res.Generation,
	})
}

// enqueue builds the envelope and hands it to the outbox. Failures are logged
// instead of returned: the state change is already persisted and the
// dispatcher recovers publication from the outbox.
func (r *ResourceRuntime) enqueue(ctx context.Context, eventType string, res *domain.Resource, correlationID string, data any) {
	var tenantID, projectID, resID string
	if res != nil {
		tenantID, projectID, resID = res.TenantID, res.ProjectID, res.ID
	}
	ev, err := events.NewWithData(eventType, events.SourceCore, tenantID, projectID, resID, correlationID, data)
	if err != nil {
		log.Printf("Resource %s: build %s event: %v", resID, eventType, err)
		return
	}
	if err := r.events.Enqueue(ctx, ev); err != nil {
		log.Printf("Resource %s: enqueue %s event: %v", resID, eventType, err)
	}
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
