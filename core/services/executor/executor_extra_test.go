package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/horizon/orion/core/domain"
	registry "github.com/horizon/orion/core/services/plugin_registry"
	"github.com/horizon/orion/core/services/provider"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/structpb"

	v1 "github.com/horizon/orion/sdk/go/proto/plugin/v1"
)

type sagaStubPlugin struct {
	v1.UnimplementedPluginExecutorServer

	mu         sync.Mutex
	responses  map[string]*v1.InvokeResponse
	errors     map[string]error
	operations []string
	lastReq    *v1.InvokeRequest
}

func (s *sagaStubPlugin) Invoke(ctx context.Context, req *v1.InvokeRequest) (*v1.InvokeResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.operations = append(s.operations, req.Operation)
	s.lastReq = req
	if err, ok := s.errors[req.Operation]; ok {
		return nil, err
	}
	if resp, ok := s.responses[req.Operation]; ok {
		return resp, nil
	}
	result, _ := structpb.NewStruct(map[string]interface{}{"operation": req.Operation})
	return &v1.InvokeResponse{Success: true, Result: result}, nil
}

func (s *sagaStubPlugin) invokedOperations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.operations...)
}

func (s *sagaStubPlugin) lastRequest() *v1.InvokeRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastReq
}

func startSagaStub(t *testing.T) (string, *sagaStubPlugin) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	stub := &sagaStubPlugin{responses: map[string]*v1.InvokeResponse{}, errors: map[string]error{}}
	server := grpc.NewServer()
	v1.RegisterPluginExecutorServer(server, stub)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	return listener.Addr().String(), stub
}

type fixtureResourceRepo struct {
	mu   sync.Mutex
	byID map[string]*domain.Resource
}

func (r *fixtureResourceRepo) Create(ctx context.Context, res *domain.Resource) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	clone := *res
	r.byID[res.ID] = &clone
	return nil
}

func (r *fixtureResourceRepo) Get(ctx context.Context, id string) (*domain.Resource, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	res, ok := r.byID[id]
	if !ok {
		return nil, fmt.Errorf("resource not found: %s", id)
	}
	clone := *res
	return &clone, nil
}

func (r *fixtureResourceRepo) Update(ctx context.Context, res *domain.Resource) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	clone := *res
	r.byID[res.ID] = &clone
	return nil
}

func (r *fixtureResourceRepo) Delete(ctx context.Context, id string) error { return nil }
func (r *fixtureResourceRepo) List(ctx context.Context, tenantID, projectID string) ([]*domain.Resource, error) {
	return nil, nil
}
func (r *fixtureResourceRepo) ListByKind(ctx context.Context, kind, version string) ([]*domain.Resource, error) {
	return nil, nil
}
func (r *fixtureResourceRepo) ListAll(ctx context.Context) ([]*domain.Resource, error) {
	return nil, nil
}

type fixtureProviderRepo struct {
	mu   sync.Mutex
	byID map[string]*domain.Provider
}

func (r *fixtureProviderRepo) Create(ctx context.Context, p *domain.Provider) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	clone := *p
	r.byID[p.ProviderID] = &clone
	return nil
}

func (r *fixtureProviderRepo) Get(ctx context.Context, id string) (*domain.Provider, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.byID[id]
	if !ok {
		return nil, fmt.Errorf("provider not found: %s", id)
	}
	clone := *p
	return &clone, nil
}

func (r *fixtureProviderRepo) Update(ctx context.Context, p *domain.Provider) error { return nil }
func (r *fixtureProviderRepo) Delete(ctx context.Context, id string) error          { return nil }
func (r *fixtureProviderRepo) List(ctx context.Context) ([]*domain.Provider, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	result := make([]*domain.Provider, 0, len(r.byID))
	for _, p := range r.byID {
		clone := *p
		result = append(result, &clone)
	}
	return result, nil
}
func (r *fixtureProviderRepo) ListByPlugin(ctx context.Context, pluginID string) ([]*domain.Provider, error) {
	return nil, nil
}

type fixtureRelationshipRepo struct {
	mu        sync.Mutex
	byID      map[string]*domain.ResourceRelationship
	updateErr error
}

func (r *fixtureRelationshipRepo) Create(ctx context.Context, rel *domain.ResourceRelationship) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	clone := *rel
	r.byID[rel.ID] = &clone
	return nil
}

func (r *fixtureRelationshipRepo) Get(ctx context.Context, id string) (*domain.ResourceRelationship, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rel, ok := r.byID[id]
	if !ok {
		return nil, fmt.Errorf("relationship not found: %s", id)
	}
	clone := *rel
	return &clone, nil
}

func (r *fixtureRelationshipRepo) Update(ctx context.Context, rel *domain.ResourceRelationship) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.updateErr != nil {
		return r.updateErr
	}
	clone := *rel
	r.byID[rel.ID] = &clone
	return nil
}

func (r *fixtureRelationshipRepo) Delete(ctx context.Context, id string) error { return nil }
func (r *fixtureRelationshipRepo) List(ctx context.Context, tenantID, projectID string) ([]*domain.ResourceRelationship, error) {
	return nil, nil
}

func (r *fixtureRelationshipRepo) state(id string) domain.RelationshipState {
	r.mu.Lock()
	defer r.mu.Unlock()
	rel, ok := r.byID[id]
	if !ok {
		return ""
	}
	return rel.State
}

type fixtureSagaRepo struct {
	mu            sync.Mutex
	executions    map[string]*domain.RelationshipExecution
	steps         map[string]*domain.SagaStepExecution
	createExecErr error
	listErr       error
	failListAfter int
	listCalls     int
}

func newFixtureSagaRepo() *fixtureSagaRepo {
	return &fixtureSagaRepo{
		executions: make(map[string]*domain.RelationshipExecution),
		steps:      make(map[string]*domain.SagaStepExecution),
	}
}

func (r *fixtureSagaRepo) CreateExecution(ctx context.Context, e *domain.RelationshipExecution) error {
	if r.createExecErr != nil {
		return r.createExecErr
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	clone := *e
	r.executions[e.ExecutionID] = &clone
	return nil
}

func (r *fixtureSagaRepo) GetExecution(ctx context.Context, id string) (*domain.RelationshipExecution, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	exec, ok := r.executions[id]
	if !ok {
		return nil, fmt.Errorf("execution not found: %s", id)
	}
	clone := *exec
	return &clone, nil
}

func (r *fixtureSagaRepo) UpdateExecution(ctx context.Context, e *domain.RelationshipExecution) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	clone := *e
	r.executions[e.ExecutionID] = &clone
	return nil
}

func (r *fixtureSagaRepo) CreateStep(ctx context.Context, s *domain.SagaStepExecution) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	clone := *s
	r.steps[s.StepID] = &clone
	return nil
}

func (r *fixtureSagaRepo) UpdateStep(ctx context.Context, s *domain.SagaStepExecution) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	clone := *s
	r.steps[s.StepID] = &clone
	return nil
}

func (r *fixtureSagaRepo) ListStepsByExecution(ctx context.Context, executionID string) ([]*domain.SagaStepExecution, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listCalls++
	if r.listErr != nil {
		return nil, r.listErr
	}
	if r.failListAfter > 0 && r.listCalls > r.failListAfter {
		return nil, fmt.Errorf("steps unavailable")
	}
	var result []*domain.SagaStepExecution
	for _, step := range r.steps {
		if step.ExecutionID != executionID {
			continue
		}
		clone := *step
		result = append(result, &clone)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].StepIndex < result[j].StepIndex })
	return result, nil
}

func (r *fixtureSagaRepo) executionForRelationship(relID string) *domain.RelationshipExecution {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, exec := range r.executions {
		if exec.RelationshipID == relID {
			clone := *exec
			return &clone
		}
	}
	return nil
}

func (r *fixtureSagaRepo) stepsFor(executionID string) []domain.SagaStepExecution {
	r.mu.Lock()
	defer r.mu.Unlock()
	var result []domain.SagaStepExecution
	for _, step := range r.steps {
		if step.ExecutionID == executionID {
			result = append(result, *step)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].StepIndex < result[j].StepIndex })
	return result
}

type executorFixture struct {
	executor      *PluginExecutor
	relationships *fixtureRelationshipRepo
	resources     *fixtureResourceRepo
	saga          *fixtureSagaRepo
	stub          *sagaStubPlugin
	providerID    string
	pluginID      string
}

func newExecutorFixture(t *testing.T, rel *domain.ResourceRelationship) *executorFixture {
	t.Helper()
	ctx := context.Background()
	endpoint, stub := startSagaStub(t)
	pluginRegistry := registry.NewPluginRegistry(nil)
	pluginID, err := pluginRegistry.Register(ctx, "saga-plugin", "v1", "acme", &domain.PluginManifest{
		Implements: []domain.ResourceDeclaration{
			{Kind: "orion.io/storage.volume", Version: "v1"},
			{Kind: "orion.io/storage.attachment", Version: "v1"},
		},
	}, endpoint)
	if err != nil {
		t.Fatalf("register plugin: %v", err)
	}
	providerRegistry := provider.NewRegistry(&fixtureProviderRepo{byID: map[string]*domain.Provider{}})
	providerID, err := providerRegistry.Register(ctx, pluginID, "zfs-primary", endpoint, nil)
	if err != nil {
		t.Fatalf("register provider: %v", err)
	}

	resources := &fixtureResourceRepo{byID: map[string]*domain.Resource{
		"res-src": {ID: "res-src", ProviderID: providerID, ExternalID: "ext-src", Kind: "orion.io/storage.volume", Version: "v1", State: domain.ResourceStateAvailable},
		"res-tgt": {ID: "res-tgt", ProviderID: providerID, ExternalID: "ext-tgt", Kind: "orion.io/storage.volume", Version: "v1", State: domain.ResourceStateAvailable},
	}}
	relationships := &fixtureRelationshipRepo{byID: map[string]*domain.ResourceRelationship{rel.ID: rel}}
	saga := newFixtureSagaRepo()

	return &executorFixture{
		executor:      NewPluginExecutor(pluginRegistry, providerRegistry, resources, relationships, saga),
		relationships: relationships,
		resources:     resources,
		saga:          saga,
		stub:          stub,
		providerID:    providerID,
		pluginID:      pluginID,
	}
}

func pendingAttachment() *domain.ResourceRelationship {
	return &domain.ResourceRelationship{
		ID:               "rel-1",
		RelationshipKind: "orion.io/storage.attachment",
		SourceResourceID: "res-src",
		TargetResourceID: "res-tgt",
		State:            domain.RelationshipStatePending,
		Generation:       1,
	}
}

func activeRelationship() *domain.ResourceRelationship {
	rel := pendingAttachment()
	rel.State = domain.RelationshipStateActive
	return rel
}

func waitForState(t *testing.T, condition func() bool, message string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal(message)
}

func TestInvokeResourceRequiresProviderAndPlugin(t *testing.T) {
	ctx := context.Background()
	executor := NewPluginExecutor(registry.NewPluginRegistry(nil), provider.NewRegistry(&fixtureProviderRepo{byID: map[string]*domain.Provider{}}), &fixtureResourceRepo{byID: map[string]*domain.Resource{}}, &fixtureRelationshipRepo{byID: map[string]*domain.ResourceRelationship{}}, newFixtureSagaRepo())

	if _, err := executor.InvokeResource(ctx, "missing", "create", nil); err == nil {
		t.Fatal("invoke without a provider must fail")
	}

	fixture := newExecutorFixture(t, pendingAttachment())
	orphan := NewPluginExecutor(registry.NewPluginRegistry(nil), fixture.executor.providerRegistry, fixture.resources, fixture.relationships, fixture.saga)
	// Re-use the provider registry but drop the plugin registry entry.
	orphan.pluginRegistry = registry.NewPluginRegistry(nil)
	if _, err := orphan.InvokeResource(ctx, fixture.providerID, "create", nil); err == nil {
		t.Fatal("invoke without a registered plugin must fail")
	}
}

func TestInvokeResourceUsesProviderNameAsLegacyKind(t *testing.T) {
	ctx := context.Background()
	fixture := newExecutorFixture(t, pendingAttachment())

	result, err := fixture.executor.InvokeResource(ctx, fixture.providerID, "observe", json.RawMessage(`{"external_id":"ext-1"}`))
	if err != nil {
		t.Fatalf("invoke: %v", err)
	}
	if !result.Success {
		t.Fatalf("invoke failed: %+v", result)
	}
	if len(fixture.stub.operations) != 1 {
		t.Fatalf("expected one plugin invocation, got %d", len(fixture.stub.operations))
	}
	last := fixture.stub.lastRequest()
	if last == nil || last.Resource != "zfs-primary" || last.ResourceVersion != "v1" {
		t.Fatalf("legacy invoke must use the provider name as kind: %+v", last)
	}
}

func TestInvokeResourceForResourceUsesKindAndVersion(t *testing.T) {
	ctx := context.Background()
	fixture := newExecutorFixture(t, pendingAttachment())

	resource := &domain.Resource{
		ID: "res-1", ProviderID: fixture.providerID,
		Kind: "orion.io/storage.volume", Version: "v2",
	}
	result, err := fixture.executor.InvokeResourceForResource(ctx, resource, "create", json.RawMessage(`{"size":10}`))
	if err != nil {
		t.Fatalf("invoke: %v", err)
	}
	if !result.Success || result.ErrorCode != "" || result.ErrorMsg != "" {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestInvokeResourceMapsPluginErrors(t *testing.T) {
	ctx := context.Background()
	fixture := newExecutorFixture(t, pendingAttachment())
	fixture.stub.responses["create"] = &v1.InvokeResponse{
		Success: false,
		Error:   &v1.OrionError{Code: "PLUGIN_ERROR", Message: "disk full"},
	}

	result, err := fixture.executor.InvokeResource(ctx, fixture.providerID, "create", nil)
	if err != nil {
		t.Fatalf("invoke: %v", err)
	}
	if result.Success || result.ErrorCode != "PLUGIN_ERROR" || result.ErrorMsg != "disk full" {
		t.Fatalf("plugin error not mapped: %+v", result)
	}
}

func TestInvokeResourcePropagatesTransportError(t *testing.T) {
	ctx := context.Background()
	fixture := newExecutorFixture(t, pendingAttachment())
	fixture.stub.errors["create"] = fmt.Errorf("transport down")

	if _, err := fixture.executor.InvokeResource(ctx, fixture.providerID, "create", nil); err == nil {
		t.Fatal("transport error must be returned")
	}
}

func TestAttachResourcesRequiresRelationship(t *testing.T) {
	ctx := context.Background()
	fixture := newExecutorFixture(t, pendingAttachment())

	if _, err := fixture.executor.AttachResources(ctx, "missing"); err == nil {
		t.Fatal("attach without a relationship must fail")
	}
}

func TestAttachResourcesPropagatesUpdateError(t *testing.T) {
	ctx := context.Background()
	fixture := newExecutorFixture(t, pendingAttachment())
	fixture.relationships.updateErr = fmt.Errorf("write failed")

	if _, err := fixture.executor.AttachResources(ctx, "rel-1"); err == nil {
		t.Fatal("attach must surface the relationship update error")
	}
}

func TestAttachResourcesPropagatesExecutionError(t *testing.T) {
	ctx := context.Background()
	fixture := newExecutorFixture(t, pendingAttachment())
	fixture.saga.createExecErr = fmt.Errorf("insert failed")

	if _, err := fixture.executor.AttachResources(ctx, "rel-1"); err == nil {
		t.Fatal("attach must surface the execution creation error")
	}
	if state := fixture.relationships.state("rel-1"); state != domain.RelationshipStatePreparing {
		t.Fatalf("relationship state = %s, want PREPARING", state)
	}
}

func TestAttachResourcesRequiresBothResources(t *testing.T) {
	ctx := context.Background()

	missingSource := newExecutorFixture(t, pendingAttachment())
	missingSource.resources.byID = map[string]*domain.Resource{
		"res-tgt": {ID: "res-tgt", ProviderID: missingSource.providerID, ExternalID: "ext-tgt"},
	}
	if _, err := missingSource.executor.AttachResources(ctx, "rel-1"); err == nil {
		t.Fatal("attach without a source resource must fail")
	}

	missingTarget := newExecutorFixture(t, pendingAttachment())
	missingTarget.resources.byID = map[string]*domain.Resource{
		"res-src": {ID: "res-src", ProviderID: missingTarget.providerID, ExternalID: "ext-src"},
	}
	if _, err := missingTarget.executor.AttachResources(ctx, "rel-1"); err == nil {
		t.Fatal("attach without a target resource must fail")
	}
}

func TestAttachResourcesRunsWorkflowToActive(t *testing.T) {
	ctx := context.Background()
	fixture := newExecutorFixture(t, pendingAttachment())

	exec, err := fixture.executor.AttachResources(ctx, "rel-1")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	if exec.Operation != "attach" || exec.State != domain.RelationshipStatePending {
		t.Fatalf("unexpected execution: %+v", exec)
	}

	waitForState(t, func() bool {
		return fixture.relationships.state("rel-1") == domain.RelationshipStateActive
	}, "relationship never became ACTIVE")

	stored := fixture.saga.executionForRelationship("rel-1")
	if stored == nil || stored.State != domain.RelationshipStateActive || stored.CompletedAt == nil {
		t.Fatalf("unexpected stored execution: %+v", stored)
	}
	steps := fixture.saga.stepsFor(stored.ExecutionID)
	if len(steps) != 2 {
		t.Fatalf("expected two saga steps, got %d", len(steps))
	}
	for _, step := range steps {
		if step.State != domain.StepStateSucceeded || step.CompletedAt == nil {
			t.Fatalf("step %d not completed: %+v", step.StepIndex, step)
		}
	}
	operations := fixture.stub.invokedOperations()
	sort.Strings(operations)
	if len(operations) != 2 || operations[0] != "source:prepare" || operations[1] != "target:attach" {
		t.Fatalf("unexpected plugin operations: %v", operations)
	}
}

func TestAttachResourcesFailsFirstStep(t *testing.T) {
	ctx := context.Background()
	fixture := newExecutorFixture(t, pendingAttachment())
	fixture.stub.responses["source:prepare"] = &v1.InvokeResponse{
		Success: false,
		Error:   &v1.OrionError{Code: "PREPARE_FAILED", Message: "cannot mount"},
	}

	if _, err := fixture.executor.AttachResources(ctx, "rel-1"); err != nil {
		t.Fatalf("attach: %v", err)
	}

	waitForState(t, func() bool {
		return fixture.relationships.state("rel-1") == domain.RelationshipStateError
	}, "relationship never moved to ERROR")

	stored := fixture.saga.executionForRelationship("rel-1")
	if stored == nil || stored.State != domain.RelationshipStateError || stored.ErrorCode != "PREPARE_FAILED" {
		t.Fatalf("unexpected stored execution: %+v", stored)
	}
	steps := fixture.saga.stepsFor(stored.ExecutionID)
	if len(steps) != 2 || steps[0].State != domain.StepStateFailed || steps[0].ErrorCode != "PREPARE_FAILED" {
		t.Fatalf("unexpected steps: %+v", steps)
	}
	if steps[1].State != domain.StepStatePending {
		t.Fatalf("second step must stay PENDING, got %s", steps[1].State)
	}
}

func TestAttachResourcesCompensatesSecondStep(t *testing.T) {
	ctx := context.Background()
	fixture := newExecutorFixture(t, pendingAttachment())
	fixture.stub.responses["target:attach"] = &v1.InvokeResponse{
		Success: false,
		Error:   &v1.OrionError{Code: "ATTACH_FAILED", Message: "busy"},
	}

	if _, err := fixture.executor.AttachResources(ctx, "rel-1"); err != nil {
		t.Fatalf("attach: %v", err)
	}

	waitForState(t, func() bool {
		return fixture.relationships.state("rel-1") == domain.RelationshipStateError
	}, "relationship never moved to ERROR")

	stored := fixture.saga.executionForRelationship("rel-1")
	steps := fixture.saga.stepsFor(stored.ExecutionID)
	if len(steps) != 2 {
		t.Fatalf("expected two steps, got %d", len(steps))
	}
	if steps[0].State != domain.StepStateCompensated {
		t.Fatalf("first step not compensated: %+v", steps[0])
	}
	if steps[1].State != domain.StepStateFailed || steps[1].ErrorCode != "ATTACH_FAILED" {
		t.Fatalf("second step not failed: %+v", steps[1])
	}
	found := false
	for _, op := range fixture.stub.invokedOperations() {
		if op == "source:release" {
			found = true
		}
	}
	if !found {
		t.Fatalf("compensation operation never invoked: %v", fixture.stub.invokedOperations())
	}
}

func TestAttachResourcesCompensationFailure(t *testing.T) {
	ctx := context.Background()
	fixture := newExecutorFixture(t, pendingAttachment())
	fixture.stub.responses["target:attach"] = &v1.InvokeResponse{Success: false, Error: &v1.OrionError{Code: "ATTACH_FAILED"}}
	fixture.stub.responses["source:release"] = &v1.InvokeResponse{Success: false, Error: &v1.OrionError{Code: "RELEASE_FAILED", Message: "stuck"}}

	if _, err := fixture.executor.AttachResources(ctx, "rel-1"); err != nil {
		t.Fatalf("attach: %v", err)
	}

	waitForState(t, func() bool {
		return fixture.relationships.state("rel-1") == domain.RelationshipStateError
	}, "relationship never moved to ERROR")

	stored := fixture.saga.executionForRelationship("rel-1")
	steps := fixture.saga.stepsFor(stored.ExecutionID)
	if steps[0].State != domain.StepStateCompensationFailed || steps[0].ErrorCode != "RELEASE_FAILED" {
		t.Fatalf("compensation failure not recorded: %+v", steps[0])
	}
}

func TestAttachResourcesCompensationLoadFailure(t *testing.T) {
	ctx := context.Background()
	fixture := newExecutorFixture(t, pendingAttachment())
	fixture.stub.responses["target:attach"] = &v1.InvokeResponse{Success: false, Error: &v1.OrionError{Code: "ATTACH_FAILED"}}
	fixture.saga.failListAfter = 1

	if _, err := fixture.executor.AttachResources(ctx, "rel-1"); err != nil {
		t.Fatalf("attach: %v", err)
	}

	waitForState(t, func() bool {
		stored := fixture.saga.executionForRelationship("rel-1")
		return stored != nil && stored.State == domain.RelationshipStateError
	}, "execution never moved to ERROR")

	stored := fixture.saga.executionForRelationship("rel-1")
	if stored.ErrorCode != "COMPENSATION_LOAD_FAILED" {
		t.Fatalf("expected COMPENSATION_LOAD_FAILED, got %+v", stored)
	}
}

func TestAttachResourcesStepTransportFailure(t *testing.T) {
	ctx := context.Background()
	fixture := newExecutorFixture(t, pendingAttachment())
	fixture.stub.errors["source:prepare"] = fmt.Errorf("connection reset")

	if _, err := fixture.executor.AttachResources(ctx, "rel-1"); err != nil {
		t.Fatalf("attach: %v", err)
	}

	waitForState(t, func() bool {
		return fixture.relationships.state("rel-1") == domain.RelationshipStateError
	}, "relationship never moved to ERROR")

	stored := fixture.saga.executionForRelationship("rel-1")
	steps := fixture.saga.stepsFor(stored.ExecutionID)
	if steps[0].State != domain.StepStateFailed || !strings.Contains(steps[0].ErrorMessage, "connection reset") {
		t.Fatalf("transport failure not recorded: %+v", steps[0])
	}
}

func TestDetachResourcesRequiresRelationship(t *testing.T) {
	ctx := context.Background()
	fixture := newExecutorFixture(t, activeRelationship())

	if _, err := fixture.executor.DetachResources(ctx, "missing"); err == nil {
		t.Fatal("detach without a relationship must fail")
	}
}

func TestDetachResourcesPropagatesUpdateError(t *testing.T) {
	ctx := context.Background()
	fixture := newExecutorFixture(t, activeRelationship())
	fixture.relationships.updateErr = fmt.Errorf("write failed")

	if _, err := fixture.executor.DetachResources(ctx, "rel-1"); err == nil {
		t.Fatal("detach must surface the relationship update error")
	}
}

func TestDetachResourcesRequiresBothResources(t *testing.T) {
	fixture := newExecutorFixture(t, activeRelationship())
	fixture.resources.byID = map[string]*domain.Resource{
		"res-src": {ID: "res-src", ProviderID: fixture.providerID, ExternalID: "ext-src"},
	}

	if _, err := fixture.executor.DetachResources(context.Background(), "rel-1"); err == nil {
		t.Fatal("detach without a target resource must fail")
	}
}

func TestDetachResourcesRunsWorkflowToDeleted(t *testing.T) {
	ctx := context.Background()
	fixture := newExecutorFixture(t, activeRelationship())

	exec, err := fixture.executor.DetachResources(ctx, "rel-1")
	if err != nil {
		t.Fatalf("detach: %v", err)
	}
	if exec.Operation != "detach" {
		t.Fatalf("unexpected execution: %+v", exec)
	}

	waitForState(t, func() bool {
		return fixture.relationships.state("rel-1") == domain.RelationshipStateDeleted
	}, "relationship never became DELETED")

	stored := fixture.saga.executionForRelationship("rel-1")
	if stored.State != domain.RelationshipStateDeleted || stored.CompletedAt == nil {
		t.Fatalf("unexpected stored execution: %+v", stored)
	}
	steps := fixture.saga.stepsFor(stored.ExecutionID)
	for _, step := range steps {
		if step.State != domain.StepStateSucceeded {
			t.Fatalf("step %d not succeeded: %+v", step.StepIndex, step)
		}
	}
	operations := fixture.stub.invokedOperations()
	sort.Strings(operations)
	if len(operations) != 2 || operations[0] != "source:release" || operations[1] != "target:detach" {
		t.Fatalf("unexpected plugin operations: %v", operations)
	}
}

func TestDetachResourcesFailsFirstStep(t *testing.T) {
	ctx := context.Background()
	fixture := newExecutorFixture(t, activeRelationship())
	fixture.stub.responses["target:detach"] = &v1.InvokeResponse{Success: false, Error: &v1.OrionError{Code: "DETACH_FAILED", Message: "busy"}}

	if _, err := fixture.executor.DetachResources(ctx, "rel-1"); err != nil {
		t.Fatalf("detach: %v", err)
	}

	waitForState(t, func() bool {
		return fixture.relationships.state("rel-1") == domain.RelationshipStateError
	}, "relationship never moved to ERROR")

	stored := fixture.saga.executionForRelationship("rel-1")
	steps := fixture.saga.stepsFor(stored.ExecutionID)
	if steps[0].State != domain.StepStateFailed || steps[0].ErrorCode != "DETACH_FAILED" {
		t.Fatalf("unexpected first step: %+v", steps[0])
	}
	if steps[1].State != domain.StepStatePending {
		t.Fatalf("second step must stay PENDING, got %s", steps[1].State)
	}
}

func TestDetachResourcesCompensatesSecondStep(t *testing.T) {
	ctx := context.Background()
	fixture := newExecutorFixture(t, activeRelationship())
	fixture.stub.responses["source:release"] = &v1.InvokeResponse{Success: false, Error: &v1.OrionError{Code: "RELEASE_FAILED"}}

	if _, err := fixture.executor.DetachResources(ctx, "rel-1"); err != nil {
		t.Fatalf("detach: %v", err)
	}

	waitForState(t, func() bool {
		return fixture.relationships.state("rel-1") == domain.RelationshipStateError
	}, "relationship never moved to ERROR")

	stored := fixture.saga.executionForRelationship("rel-1")
	steps := fixture.saga.stepsFor(stored.ExecutionID)
	if steps[0].State != domain.StepStateCompensated || steps[1].State != domain.StepStateFailed {
		t.Fatalf("unexpected steps: %+v", steps)
	}
	found := false
	for _, op := range fixture.stub.invokedOperations() {
		if op == "target:attach" {
			found = true
		}
	}
	if !found {
		t.Fatalf("detach compensation never invoked: %v", fixture.stub.invokedOperations())
	}
}

func TestInvokeRelationshipStepFailures(t *testing.T) {
	ctx := context.Background()
	fixture := newExecutorFixture(t, pendingAttachment())
	step := &domain.SagaStepExecution{Role: "source", Operation: "prepare"}
	source := &domain.Resource{ID: "res-src", ProviderID: fixture.providerID, ExternalID: "ext-src"}
	target := &domain.Resource{ID: "res-tgt", ProviderID: fixture.providerID, ExternalID: "ext-tgt"}

	if _, err := fixture.executor.InvokeRelationshipStep(ctx, step, source, target); err != nil {
		t.Fatalf("step: %v", err)
	}

	missingProvider := &domain.SagaStepExecution{Role: "source", Operation: "prepare"}
	if _, err := fixture.executor.InvokeRelationshipStep(ctx, missingProvider, &domain.Resource{ProviderID: "missing"}, target); err == nil {
		t.Fatal("step without a provider must fail")
	}

	fixture.stub.errors["source:prepare"] = fmt.Errorf("transport down")
	if _, err := fixture.executor.InvokeRelationshipStep(ctx, step, source, target); err == nil {
		t.Fatal("step transport error must be returned")
	}
}

func TestCompensationOperation(t *testing.T) {
	tests := map[string]string{
		"prepare": "release",
		"attach":  "detach",
		"release": "prepare",
		"detach":  "attach",
		"observe": "observe",
	}
	for operation, want := range tests {
		if got := compensationOperation(operation); got != want {
			t.Errorf("compensationOperation(%q) = %q, want %q", operation, got, want)
		}
	}
}

func TestErrorExtraction(t *testing.T) {
	if getErrorCode(nil) != "" || getErrorMessage(nil) != "" {
		t.Fatal("nil plugin errors must map to empty strings")
	}
	err := &registry.OrionError{Code: "CODE", Message: "message"}
	if getErrorCode(err) != "CODE" || getErrorMessage(err) != "message" {
		t.Fatalf("unexpected extraction: %s %s", getErrorCode(err), getErrorMessage(err))
	}
}
