package reconciliation

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/horizon/orion/core/domain"
)

type fakeResourceRepo struct {
	mu        sync.Mutex
	byID      map[string]*domain.Resource
	all       []*domain.Resource
	listErr   error
	updateErr error
	updates   int
}

func newFakeResourceRepo(resources ...*domain.Resource) *fakeResourceRepo {
	repo := &fakeResourceRepo{byID: make(map[string]*domain.Resource), all: resources}
	for _, res := range resources {
		repo.byID[res.ID] = res
	}
	return repo
}

func (r *fakeResourceRepo) Create(ctx context.Context, res *domain.Resource) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byID[res.ID] = res
	return nil
}

func (r *fakeResourceRepo) Get(ctx context.Context, id string) (*domain.Resource, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	res, ok := r.byID[id]
	if !ok {
		return nil, fmt.Errorf("resource not found: %s", id)
	}
	clone := *res
	return &clone, nil
}

func (r *fakeResourceRepo) Update(ctx context.Context, res *domain.Resource) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.updateErr != nil {
		return r.updateErr
	}
	clone := *res
	r.byID[res.ID] = &clone
	r.updates++
	return nil
}

func (r *fakeResourceRepo) Delete(ctx context.Context, id string) error { return nil }
func (r *fakeResourceRepo) List(ctx context.Context, tenantID, projectID string) ([]*domain.Resource, error) {
	return nil, nil
}
func (r *fakeResourceRepo) ListByKind(ctx context.Context, kind, version string) ([]*domain.Resource, error) {
	return nil, nil
}
func (r *fakeResourceRepo) ListAll(ctx context.Context) ([]*domain.Resource, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.listErr != nil {
		return nil, r.listErr
	}
	return r.all, nil
}

func (r *fakeResourceRepo) updateCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.updates
}

type fakeRuntime struct {
	mu          sync.Mutex
	observedIDs []string
	observed    *domain.Resource
	observeErr  error
	invokeRes   *ReconcileResult
	invokeErr   error
	invoked     []string
}

func (f *fakeRuntime) ObserveResource(ctx context.Context, resourceID string) (*domain.Resource, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.observedIDs = append(f.observedIDs, resourceID)
	if f.observeErr != nil {
		return nil, f.observeErr
	}
	clone := *f.observed
	return &clone, nil
}

func (f *fakeRuntime) InvokeResource(ctx context.Context, providerID, operation string, input json.RawMessage) (*ReconcileResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.invoked = append(f.invoked, operation)
	if f.invokeErr != nil {
		return nil, f.invokeErr
	}
	return f.invokeRes, nil
}

func (f *fakeRuntime) observeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.observedIDs)
}

func (f *fakeRuntime) invokeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.invoked)
}

func baseResource() *domain.Resource {
	return &domain.Resource{
		ID:          "orion-1",
		ProviderID:  "prov-1",
		State:       domain.ResourceStateAvailable,
		DesiredSpec: json.RawMessage(`{"size":10}`),
		ActualState: json.RawMessage(`{"size":10}`),
		Generation:  1,
	}
}

func TestNewReconcilerDefaults(t *testing.T) {
	r := NewReconciler(newFakeResourceRepo(), &fakeRuntime{}, ReconcileConfig{})
	if r.config.Interval != 30*time.Second {
		t.Fatalf("interval = %s, want 30s", r.config.Interval)
	}
	if r.config.Mode != ModeObserve {
		t.Fatalf("mode = %s, want OBSERVE", r.config.Mode)
	}
}

func TestStartIsIdempotentAndStopIsSafe(t *testing.T) {
	res := baseResource()
	repo := newFakeResourceRepo(res)
	rt := &fakeRuntime{observed: baseResource()}
	r := NewReconciler(repo, rt, ReconcileConfig{Interval: 5 * time.Millisecond, Mode: ModeObserve})

	r.Stop()
	if r.running {
		t.Fatal("stop on a stopped reconciler must be a no-op")
	}

	r.Start(context.Background())
	r.Start(context.Background())
	deadline := time.Now().Add(time.Second)
	for rt.observeCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	r.Stop()
	r.Stop()
	if rt.observeCount() == 0 {
		t.Fatal("running reconciler never observed a resource")
	}
}

func TestRunLoopStopsOnContextCancel(t *testing.T) {
	repo := newFakeResourceRepo(baseResource())
	rt := &fakeRuntime{observed: baseResource()}
	r := NewReconciler(repo, rt, ReconcileConfig{Interval: 2 * time.Millisecond, Mode: ModeObserve})
	ctx, cancel := context.WithCancel(context.Background())

	r.Start(ctx)
	deadline := time.Now().Add(time.Second)
	for rt.observeCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	count := rt.observeCount()
	time.Sleep(15 * time.Millisecond)
	if rt.observeCount() != count {
		t.Fatal("reconciler kept running after context cancellation")
	}
}

func TestReconcileAllSkipsDeletedAndReportsErrors(t *testing.T) {
	repo := newFakeResourceRepo(
		&domain.Resource{ID: "deleting", State: domain.ResourceStateDeleting},
		&domain.Resource{ID: "deleted", State: domain.ResourceStateDeleted},
		baseResource(),
	)
	rt := &fakeRuntime{observed: baseResource()}
	r := NewReconciler(repo, rt, ReconcileConfig{Interval: time.Minute, Mode: ModeObserve})

	r.reconcileAll(context.Background())
	if rt.observeCount() != 1 {
		t.Fatalf("expected only the live resource to be observed, got %d observations", rt.observeCount())
	}

	repo.listErr = fmt.Errorf("query failed")
	r.reconcileAll(context.Background())
	if rt.observeCount() != 1 {
		t.Fatal("listing failure must abort the reconciliation pass")
	}

	repo.listErr = nil
	rt.observeErr = fmt.Errorf("plugin unreachable")
	r.reconcileAll(context.Background())
	if rt.observeCount() != 2 {
		t.Fatal("observe failure must be contained per resource")
	}
}

func TestReconcileResourceNoDrift(t *testing.T) {
	res := baseResource()
	repo := newFakeResourceRepo(res)
	rt := &fakeRuntime{observed: baseResource()}
	r := NewReconciler(repo, rt, ReconcileConfig{Mode: ModeObserve})

	r.reconcileAll(context.Background())
	if repo.updateCount() != 0 {
		t.Fatalf("steady state must not write, got %d updates", repo.updateCount())
	}
}

func TestReconcileResourceObserveFailure(t *testing.T) {
	repo := newFakeResourceRepo(baseResource())
	rt := &fakeRuntime{observeErr: fmt.Errorf("plugin unreachable")}
	r := NewReconciler(repo, rt, ReconcileConfig{Mode: ModeObserve})

	if err := r.ReconcileOne(context.Background(), "orion-1"); err == nil {
		t.Fatal("observe failure must be returned")
	}
	if err := r.ReconcileOne(context.Background(), "missing"); err == nil {
		t.Fatal("unknown resource must be returned as an error")
	}
}

func TestObserveModeAdoptsObservedState(t *testing.T) {
	res := baseResource()
	res.State = domain.ResourceStateError
	repo := newFakeResourceRepo(res)
	observed := baseResource()
	observed.State = domain.ResourceStateAvailable
	observed.ActualState = json.RawMessage(`{"size":20}`)
	observed.Generation = 2
	rt := &fakeRuntime{observed: observed}
	r := NewReconciler(repo, rt, ReconcileConfig{Mode: ModeObserve})

	if err := r.ReconcileOne(context.Background(), "orion-1"); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	stored, err := repo.Get(context.Background(), "orion-1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if stored.State != domain.ResourceStateAvailable {
		t.Fatalf("state = %s, want AVAILABLE (observed state adopted)", stored.State)
	}
	if string(stored.ActualState) != `{"size":20}` || stored.ObservedGeneration != 2 || stored.ObservedAt == nil {
		t.Fatalf("observed fields not recorded: %+v", stored)
	}
}

func TestObserveModeKeepsStateWhenUnchanged(t *testing.T) {
	res := baseResource()
	res.State = domain.ResourceStateUpdating
	repo := newFakeResourceRepo(res)
	observed := baseResource()
	observed.State = domain.ResourceStateUpdating
	observed.ActualState = json.RawMessage(`{"size":10}`)
	rt := &fakeRuntime{observed: observed}
	r := NewReconciler(repo, rt, ReconcileConfig{Mode: ModeObserve})

	if err := r.ReconcileOne(context.Background(), "orion-1"); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	stored, err := repo.Get(context.Background(), "orion-1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if stored.State != domain.ResourceStateUpdating {
		t.Fatalf("state = %s, want UPDATING to be preserved", stored.State)
	}
}

func TestReportModeMarksDriftAsUpdating(t *testing.T) {
	res := baseResource()
	repo := newFakeResourceRepo(res)
	observed := baseResource()
	observed.ActualState = json.RawMessage(`{"size":99}`)
	rt := &fakeRuntime{observed: observed}
	r := NewReconciler(repo, rt, ReconcileConfig{Mode: ModeReport})

	if err := r.ReconcileOne(context.Background(), "orion-1"); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	stored, err := repo.Get(context.Background(), "orion-1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if stored.State != domain.ResourceStateUpdating {
		t.Fatalf("state = %s, want UPDATING after reported drift", stored.State)
	}
	if rt.invokeCount() != 0 {
		t.Fatal("report mode must not invoke the provider")
	}
}

func TestReportModeKeepsErrorState(t *testing.T) {
	res := baseResource()
	res.State = domain.ResourceStateError
	repo := newFakeResourceRepo(res)
	observed := baseResource()
	observed.State = domain.ResourceStateAvailable
	observed.ActualState = json.RawMessage(`{"size":10}`)
	rt := &fakeRuntime{observed: observed}
	r := NewReconciler(repo, rt, ReconcileConfig{Mode: ModeReport})

	if err := r.ReconcileOne(context.Background(), "orion-1"); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	stored, err := repo.Get(context.Background(), "orion-1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if stored.State != domain.ResourceStateAvailable {
		t.Fatalf("state = %s, want the observed state because drift was reported", stored.State)
	}
}

func TestEnforceModeAppliesUpdate(t *testing.T) {
	res := baseResource()
	repo := newFakeResourceRepo(res)
	observed := baseResource()
	observed.ActualState = json.RawMessage(`{"size":99}`)
	rt := &fakeRuntime{
		observed:  observed,
		invokeRes: &ReconcileResult{Success: true, Output: json.RawMessage(`{"size":10}`)},
	}
	r := NewReconciler(repo, rt, ReconcileConfig{Mode: ModeEnforce})

	if err := r.ReconcileOne(context.Background(), "orion-1"); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	stored, err := repo.Get(context.Background(), "orion-1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if stored.State != domain.ResourceStateAvailable || string(stored.ActualState) != `{"size":10}` {
		t.Fatalf("enforce did not converge: %+v", stored)
	}
	if rt.invokeCount() != 1 {
		t.Fatalf("expected one provider invocation, got %d", rt.invokeCount())
	}
}

func TestEnforceModeWithoutDriftOnlyPersistsObservation(t *testing.T) {
	res := baseResource()
	res.State = domain.ResourceStateError
	repo := newFakeResourceRepo(res)
	observed := baseResource()
	observed.State = domain.ResourceStateError
	rt := &fakeRuntime{observed: observed}
	r := NewReconciler(repo, rt, ReconcileConfig{Mode: ModeEnforce})

	if err := r.ReconcileOne(context.Background(), "orion-1"); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	stored, err := repo.Get(context.Background(), "orion-1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if stored.State != domain.ResourceStateError || stored.ObservedAt == nil {
		t.Fatalf("observation not persisted: %+v", stored)
	}
	if rt.invokeCount() != 0 {
		t.Fatal("steady state must not invoke the provider")
	}
}

func TestEnforceModeSkipsProviderForSteadyAvailableResource(t *testing.T) {
	res := baseResource()
	repo := newFakeResourceRepo(res)
	rt := &fakeRuntime{observed: baseResource()}
	r := NewReconciler(repo, rt, ReconcileConfig{Mode: ModeEnforce})

	r.reconcileAll(context.Background())
	if repo.updateCount() != 0 {
		t.Fatalf("a steady AVAILABLE resource must not be written, got %d updates", repo.updateCount())
	}
	if rt.invokeCount() != 0 {
		t.Fatal("a steady AVAILABLE resource must not invoke the provider")
	}
}

func TestEnforceModeMarksProviderFailures(t *testing.T) {
	tests := []struct {
		name      string
		invokeRes *ReconcileResult
		invokeErr error
	}{
		{
			name:      "invocation error",
			invokeErr: fmt.Errorf("plugin unreachable"),
		},
		{
			name:      "plugin failure",
			invokeRes: &ReconcileResult{Success: false, ErrorCode: "PLUGIN_ERROR", ErrorMsg: "boom"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := baseResource()
			repo := newFakeResourceRepo(res)
			observed := baseResource()
			observed.ActualState = json.RawMessage(`{"size":99}`)
			rt := &fakeRuntime{observed: observed, invokeRes: tc.invokeRes, invokeErr: tc.invokeErr}
			r := NewReconciler(repo, rt, ReconcileConfig{Mode: ModeEnforce})

			if err := r.ReconcileOne(context.Background(), "orion-1"); err != nil {
				t.Fatalf("reconcile: %v", err)
			}
			stored, err := repo.Get(context.Background(), "orion-1")
			if err != nil {
				t.Fatalf("get: %v", err)
			}
			if stored.State != domain.ResourceStateError {
				t.Fatalf("state = %s, want ERROR", stored.State)
			}
			if stored.Generation != 2 {
				t.Fatalf("generation = %d, want 2", stored.Generation)
			}
		})
	}
}

func TestRecordedDriftModesPropagateUpdateErrors(t *testing.T) {
	modes := []Mode{ModeObserve, ModeReport}
	for _, mode := range modes {
		t.Run(string(mode), func(t *testing.T) {
			res := baseResource()
			res.State = domain.ResourceStateError
			repo := newFakeResourceRepo(res)
			repo.updateErr = fmt.Errorf("write failed")
			observed := baseResource()
			observed.State = domain.ResourceStateAvailable
			rt := &fakeRuntime{observed: observed}
			r := NewReconciler(repo, rt, ReconcileConfig{Mode: mode})

			if err := r.ReconcileOne(context.Background(), "orion-1"); err == nil {
				t.Fatal("update failure must be returned")
			}
		})
	}
}

func TestEnforceModePropagatesUpdateErrors(t *testing.T) {
	res := baseResource()
	repo := newFakeResourceRepo(res)
	repo.updateErr = fmt.Errorf("write failed")
	observed := baseResource()
	observed.ActualState = json.RawMessage(`{"size":99}`)
	rt := &fakeRuntime{observed: observed}
	r := NewReconciler(repo, rt, ReconcileConfig{Mode: ModeEnforce})

	if err := r.ReconcileOne(context.Background(), "orion-1"); err == nil {
		t.Fatal("update failure must be returned")
	}
}

func TestDetectDrift(t *testing.T) {
	r := NewReconciler(nil, nil, ReconcileConfig{})

	drifted, details := r.detectDrift(&domain.Resource{State: domain.ResourceStateAvailable, DesiredSpec: json.RawMessage(`{"a":1}`)}, &domain.Resource{State: domain.ResourceStateError, ActualState: json.RawMessage(`{"a":2}`)})
	if !drifted || !details.StateChanged || !details.SpecDrifted {
		t.Fatalf("expected full drift: %+v", details)
	}
	if details.OldState != string(domain.ResourceStateAvailable) || details.NewState != string(domain.ResourceStateError) {
		t.Fatalf("unexpected state transition: %+v", details)
	}

	drifted, details = r.detectDrift(&domain.Resource{State: domain.ResourceStateAvailable}, &domain.Resource{State: domain.ResourceStateAvailable})
	if drifted || details.StateChanged || details.SpecDrifted {
		t.Fatalf("expected no drift: %+v", details)
	}
}

func TestJSONEqual(t *testing.T) {
	if !jsonEqual(nil, nil) {
		t.Fatal("nil specs are equal")
	}
	if jsonEqual(nil, json.RawMessage(`{}`)) || jsonEqual(json.RawMessage(`{}`), nil) {
		t.Fatal("nil and non-nil specs differ")
	}
	if !jsonEqual(json.RawMessage(`{"a":1}`), json.RawMessage(`{"a":1}`)) {
		t.Fatal("identical specs are equal")
	}
	if jsonEqual(json.RawMessage(`{"a":1}`), json.RawMessage(`{"a":2}`)) {
		t.Fatal("different specs differ")
	}
}
