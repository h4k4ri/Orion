package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/horizon/orion/core/domain"
)

type faultyResourceRepo struct {
	*memoryResourceRepo
	getErr    error
	createErr error
	updateErr error
}

func newFaultyResourceRepo() *faultyResourceRepo {
	return &faultyResourceRepo{memoryResourceRepo: newMemoryResourceRepo()}
}

func (r *faultyResourceRepo) Get(ctx context.Context, id string) (*domain.Resource, error) {
	if r.getErr != nil {
		return nil, r.getErr
	}
	return r.memoryResourceRepo.Get(ctx, id)
}

func (r *faultyResourceRepo) Create(ctx context.Context, res *domain.Resource) error {
	if r.createErr != nil {
		return r.createErr
	}
	return r.memoryResourceRepo.Create(ctx, res)
}

func (r *faultyResourceRepo) Update(ctx context.Context, res *domain.Resource) error {
	if r.updateErr != nil {
		return r.updateErr
	}
	return r.memoryResourceRepo.Update(ctx, res)
}

type recordingOperator struct {
	result       *InvokeResult
	err          error
	lastProvider string
	lastOp       string
	lastInput    json.RawMessage
	calls        int
}

func (o *recordingOperator) InvokeResource(ctx context.Context, providerID, operation string, input json.RawMessage) (*InvokeResult, error) {
	o.calls++
	o.lastProvider = providerID
	o.lastOp = operation
	o.lastInput = input
	if o.err != nil {
		return nil, o.err
	}
	return o.result, nil
}

func successfulOperator(output string) *recordingOperator {
	return &recordingOperator{result: &InvokeResult{Success: true, Output: json.RawMessage(output)}}
}

func TestObserveResourceRecordsActualState(t *testing.T) {
	ctx := context.Background()
	repo := newFaultyResourceRepo()
	_ = repo.Create(ctx, &domain.Resource{
		ID: "orion-1", ProviderID: "prov-1", ExternalID: "ext-1",
		State: domain.ResourceStateAvailable, Generation: 3,
	})
	operator := successfulOperator(`{"size":10}`)
	rt := NewResourceRuntime(repo, operator, nil)

	observed, err := rt.ObserveResource(ctx, "orion-1")
	if err != nil {
		t.Fatalf("observe: %v", err)
	}
	if observed.ObservedGeneration != 3 || observed.ObservedAt == nil {
		t.Fatalf("observation not recorded: %+v", observed)
	}
	if string(observed.ActualState) != `{"size":10}` {
		t.Fatalf("actual state = %s", observed.ActualState)
	}
	if operator.lastProvider != "prov-1" || operator.lastOp != "observe" {
		t.Fatalf("unexpected invocation: %s %s", operator.lastProvider, operator.lastOp)
	}
	if !strings.Contains(string(operator.lastInput), `"external_id": "ext-1"`) {
		t.Fatalf("unexpected observe input: %s", operator.lastInput)
	}
}

func TestObserveResourceFailures(t *testing.T) {
	ctx := context.Background()

	missing := newFaultyResourceRepo()
	missing.getErr = fmt.Errorf("storage unavailable")
	if _, err := NewResourceRuntime(missing, successfulOperator(`{}`), nil).ObserveResource(ctx, "orion-1"); err == nil {
		t.Fatal("repository error must be returned")
	}

	seeded := func() *faultyResourceRepo {
		repo := newFaultyResourceRepo()
		_ = repo.Create(ctx, &domain.Resource{ID: "orion-1", ProviderID: "prov-1", State: domain.ResourceStateAvailable})
		return repo
	}

	transport := &recordingOperator{err: fmt.Errorf("plugin unreachable")}
	if _, err := NewResourceRuntime(seeded(), transport, nil).ObserveResource(ctx, "orion-1"); err == nil {
		t.Fatal("invocation error must be returned")
	}

	failure := &recordingOperator{result: &InvokeResult{Success: false, ErrorCode: "OBSERVE_FAILED", ErrorMsg: "cannot inspect"}}
	if _, err := NewResourceRuntime(seeded(), failure, nil).ObserveResource(ctx, "orion-1"); err == nil {
		t.Fatal("plugin failure must be returned")
	}

	readOnly := seeded()
	readOnly.updateErr = fmt.Errorf("write failed")
	if _, err := NewResourceRuntime(readOnly, successfulOperator(`{}`), nil).ObserveResource(ctx, "orion-1"); err == nil {
		t.Fatal("persistence error must be returned")
	}
}

func TestDiscoverUnmanaged(t *testing.T) {
	ctx := context.Background()
	repo := newFaultyResourceRepo()
	operator := successfulOperator(`[{"external_id":"ext-1","kind":"orion.io/storage.volume","version":"v1","state":"present"}]`)
	rt := NewResourceRuntime(repo, operator, nil)

	discovered, err := rt.DiscoverUnmanaged(ctx, "prov-1", "orion.io/storage.volume", "v1")
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if len(discovered) != 1 || discovered[0].ExternalID != "ext-1" || discovered[0].State != "present" {
		t.Fatalf("unexpected discovered resources: %+v", discovered)
	}
	if operator.lastOp != "discover" || !strings.Contains(string(operator.lastInput), "orion.io/storage.volume") {
		t.Fatalf("unexpected invocation: %s %s", operator.lastOp, operator.lastInput)
	}
}

func TestDiscoverUnmanagedFailures(t *testing.T) {
	ctx := context.Background()
	repo := newFaultyResourceRepo()

	transport := &recordingOperator{err: fmt.Errorf("plugin unreachable")}
	if _, err := NewResourceRuntime(repo, transport, nil).DiscoverUnmanaged(ctx, "prov-1", "kind", "v1"); err == nil {
		t.Fatal("invocation error must be returned")
	}

	failure := &recordingOperator{result: &InvokeResult{Success: false, ErrorCode: "DISCOVER_FAILED", ErrorMsg: "cannot list"}}
	if _, err := NewResourceRuntime(repo, failure, nil).DiscoverUnmanaged(ctx, "prov-1", "kind", "v1"); err == nil {
		t.Fatal("plugin failure must be returned")
	}

	invalid := successfulOperator(`not-json`)
	if _, err := NewResourceRuntime(repo, invalid, nil).DiscoverUnmanaged(ctx, "prov-1", "kind", "v1"); err == nil {
		t.Fatal("invalid plugin output must be returned as an error")
	}
}

func TestImportResource(t *testing.T) {
	ctx := context.Background()
	repo := newFaultyResourceRepo()
	operator := successfulOperator(`{"size":10}`)
	rt := NewResourceRuntime(repo, operator, nil)

	imported, err := rt.ImportResource(ctx, "prov-1", "orion.io/storage.volume", "v1", "ext-42", json.RawMessage(`{"size":10}`))
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if imported.State != domain.ResourceStateAvailable || imported.ExternalID != "ext-42" {
		t.Fatalf("unexpected resource: %+v", imported)
	}
	if imported.ObservedGeneration != 1 || imported.ObservedAt == nil || string(imported.ActualState) != `{"size":10}` {
		t.Fatalf("observation not recorded: %+v", imported)
	}
	if !strings.HasPrefix(imported.ID, "orion-") {
		t.Fatalf("imported id = %q, want orion- prefix", imported.ID)
	}

	stored, err := repo.Get(ctx, imported.ID)
	if err != nil {
		t.Fatalf("get imported: %v", err)
	}
	if stored.State != domain.ResourceStateAvailable {
		t.Fatalf("stored state = %s, want AVAILABLE", stored.State)
	}
}

func TestImportResourceFailures(t *testing.T) {
	ctx := context.Background()

	createFailure := newFaultyResourceRepo()
	createFailure.createErr = fmt.Errorf("insert failed")
	if _, err := NewResourceRuntime(createFailure, successfulOperator(`{}`), nil).ImportResource(ctx, "prov-1", "kind", "v1", "ext-1", nil); err == nil {
		t.Fatal("create error must be returned")
	}

	transport := newFaultyResourceRepo()
	transportOperator := &recordingOperator{err: fmt.Errorf("plugin unreachable")}
	if _, err := NewResourceRuntime(transport, transportOperator, nil).ImportResource(ctx, "prov-1", "kind", "v1", "ext-1", nil); err == nil {
		t.Fatal("observe invocation error must be returned")
	}
	stored := transport.byID
	if len(stored) != 1 {
		t.Fatalf("import must persist the resource before observing, got %d", len(stored))
	}
	for _, res := range stored {
		if res.State != domain.ResourceStateError {
			t.Fatalf("failed import must mark the resource ERROR, got %s", res.State)
		}
	}

	observeFailure := newFaultyResourceRepo()
	failingOperator := &recordingOperator{result: &InvokeResult{Success: false, ErrorCode: "OBSERVE_FAILED", ErrorMsg: "cannot inspect"}}
	if _, err := NewResourceRuntime(observeFailure, failingOperator, nil).ImportResource(ctx, "prov-1", "kind", "v1", "ext-1", nil); err == nil {
		t.Fatal("observe failure must be returned")
	}

	readOnly := newFaultyResourceRepo()
	readOnly.updateErr = fmt.Errorf("write failed")
	if _, err := NewResourceRuntime(readOnly, successfulOperator(`{}`), nil).ImportResource(ctx, "prov-1", "kind", "v1", "ext-1", nil); err == nil {
		t.Fatal("persistence error must be returned")
	}
}
