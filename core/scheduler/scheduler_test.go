package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/horizon/orion/core/domain"
)

type fakeProviderLister struct {
	providers []*domain.Provider
	err       error
}

func (f *fakeProviderLister) Create(ctx context.Context, p *domain.Provider) error { return nil }
func (f *fakeProviderLister) Get(ctx context.Context, id string) (*domain.Provider, error) {
	for _, p := range f.providers {
		if p.ProviderID == id {
			return p, nil
		}
	}
	return nil, fmt.Errorf("provider not found: %s", id)
}
func (f *fakeProviderLister) Update(ctx context.Context, p *domain.Provider) error { return nil }
func (f *fakeProviderLister) Delete(ctx context.Context, id string) error          { return nil }
func (f *fakeProviderLister) List(ctx context.Context) ([]*domain.Provider, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.providers, nil
}
func (f *fakeProviderLister) ListByPlugin(ctx context.Context, pluginID string) ([]*domain.Provider, error) {
	return nil, nil
}

type noopResourceRepo struct{}

func (noopResourceRepo) Create(ctx context.Context, r *domain.Resource) error { return nil }
func (noopResourceRepo) Get(ctx context.Context, id string) (*domain.Resource, error) {
	return nil, fmt.Errorf("resource not found: %s", id)
}
func (noopResourceRepo) Update(ctx context.Context, r *domain.Resource) error { return nil }
func (noopResourceRepo) Delete(ctx context.Context, id string) error          { return nil }
func (noopResourceRepo) List(ctx context.Context, tenantID, projectID string) ([]*domain.Resource, error) {
	return nil, nil
}
func (noopResourceRepo) ListByKind(ctx context.Context, kind, version string) ([]*domain.Resource, error) {
	return nil, nil
}
func (noopResourceRepo) ListAll(ctx context.Context) ([]*domain.Resource, error) { return nil, nil }

func provider(id, nodeID string, state domain.ProviderState, health domain.HealthState, caps string) *domain.Provider {
	return &domain.Provider{
		ProviderID:            id,
		NodeID:                nodeID,
		AdministrativeState:   state,
		HealthState:           health,
		EffectiveCapabilities: json.RawMessage(caps),
	}
}

func TestSelectProviderRequiresCandidates(t *testing.T) {
	repo := &fakeProviderLister{}
	s := NewScheduler(repo, noopResourceRepo{})

	if _, err := s.SelectProvider(context.Background(), "orion.io/storage.volume", "v1", nil); err == nil {
		t.Fatal("select without providers must fail")
	}

	repo.err = fmt.Errorf("query failed")
	if _, err := s.SelectProvider(context.Background(), "orion.io/storage.volume", "v1", nil); err == nil {
		t.Fatal("select must surface the repository error")
	}
}

func TestFindCandidatesFiltersStateAndHealth(t *testing.T) {
	repo := &fakeProviderLister{providers: []*domain.Provider{
		provider("disabled", "node-1", domain.ProviderStateDisabled, domain.HealthStateHealthy, `{}`),
		provider("unhealthy", "node-1", domain.ProviderStateEnabled, domain.HealthStateUnhealthy, `{}`),
		provider("degraded", "node-1", domain.ProviderStateEnabled, domain.HealthStateDegraded, `{}`),
		provider("enabled", "node-1", domain.ProviderStateEnabled, domain.HealthStateHealthy, `{}`),
		provider("unknown-health", "node-2", domain.ProviderStateEnabled, domain.HealthStateUnknown, `{}`),
	}}
	s := NewScheduler(repo, noopResourceRepo{})

	candidates, err := s.FindCandidates(context.Background(), "orion.io/storage.volume", "v1", &Requirements{})
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if len(candidates) != 2 {
		t.Fatalf("expected only enabled providers with healthy/unknown health, got %d", len(candidates))
	}
	scores := map[string]float64{}
	for _, c := range candidates {
		scores[c.Provider.ProviderID] = c.Score
	}
	if scores["enabled"] != 120 || scores["unknown-health"] != 100 {
		t.Fatalf("unexpected scores: %v", scores)
	}
}

func TestFindCandidatesWithoutRequirementsUsesBaselineScore(t *testing.T) {
	repo := &fakeProviderLister{providers: []*domain.Provider{
		provider("healthy", "node-1", domain.ProviderStateEnabled, domain.HealthStateHealthy, `{}`),
	}}
	s := NewScheduler(repo, noopResourceRepo{})

	candidates, err := s.FindCandidates(context.Background(), "orion.io/storage.volume", "v1", nil)
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if len(candidates) != 1 || candidates[0].Score != 100 {
		t.Fatalf("unexpected candidates: %+v", candidates)
	}
}

func TestFindCandidatesSkipsInvalidCapabilities(t *testing.T) {
	repo := &fakeProviderLister{providers: []*domain.Provider{
		provider("broken", "node-1", domain.ProviderStateEnabled, domain.HealthStateHealthy, `{not-json`),
	}}
	s := NewScheduler(repo, noopResourceRepo{})

	candidates, err := s.FindCandidates(context.Background(), "orion.io/storage.volume", "v1", nil)
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if len(candidates) != 0 {
		t.Fatalf("provider with invalid capabilities must be skipped, got %d", len(candidates))
	}
}

func TestSelectProviderOrdersByScore(t *testing.T) {
	repo := &fakeProviderLister{providers: []*domain.Provider{
		provider("unknown", "node-1", domain.ProviderStateEnabled, domain.HealthStateUnknown, `{}`),
		provider("healthy", "node-2", domain.ProviderStateEnabled, domain.HealthStateHealthy, `{}`),
	}}
	s := NewScheduler(repo, noopResourceRepo{})

	selected, err := s.SelectProvider(context.Background(), "orion.io/storage.volume", "v1", &Requirements{})
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if selected.ProviderID != "healthy" {
		t.Fatalf("selected %s, want the healthy provider", selected.ProviderID)
	}
}

func TestRequirementsFiltering(t *testing.T) {
	repo := &fakeProviderLister{providers: []*domain.Provider{
		provider("node-a", "node-1", domain.ProviderStateEnabled, domain.HealthStateHealthy, `{"snapshots":true,"encryption":true}`),
		provider("node-b", "node-2", domain.ProviderStateEnabled, domain.HealthStateHealthy, `{"snapshots":false}`),
		provider("node-c", "node-3", domain.ProviderStateEnabled, domain.HealthStateHealthy, `{}`),
	}}
	s := NewScheduler(repo, noopResourceRepo{})

	yes := true
	tests := []struct {
		name string
		req  *Requirements
		want []string
	}{
		{
			name: "node id match",
			req:  &Requirements{NodeID: "node-2"},
			want: []string{"node-b"},
		},
		{
			name: "node id mismatch",
			req:  &Requirements{NodeID: "node-9"},
			want: nil,
		},
		{
			name: "affinity match",
			req:  &Requirements{Affinity: []string{"node-3", "node-1"}},
			want: []string{"node-a", "node-c"},
		},
		{
			name: "affinity mismatch",
			req:  &Requirements{Affinity: []string{"node-9"}},
			want: nil,
		},
		{
			name: "snapshots supported only",
			req:  &Requirements{Snapshots: &yes},
			want: []string{"node-a"},
		},
		{
			name: "encryption supported only",
			req:  &Requirements{Encryption: &yes},
			want: []string{"node-a"},
		},
		{
			name: "snapshots optional when false",
			req:  &Requirements{Snapshots: new(bool)},
			want: []string{"node-a", "node-b", "node-c"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			candidates, err := s.FindCandidates(context.Background(), "orion.io/storage.volume", "v1", tc.req)
			if err != nil {
				t.Fatalf("find: %v", err)
			}
			got := make([]string, len(candidates))
			for i, c := range candidates {
				got[i] = c.Provider.ProviderID
			}
			if len(got) != len(tc.want) {
				t.Fatalf("candidates = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("candidates = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestAffinityAddsScoreAndReason(t *testing.T) {
	repo := &fakeProviderLister{providers: []*domain.Provider{
		provider("node-a", "node-1", domain.ProviderStateEnabled, domain.HealthStateHealthy, `{}`),
	}}
	s := NewScheduler(repo, noopResourceRepo{})

	candidates, err := s.FindCandidates(context.Background(), "orion.io/storage.volume", "v1", &Requirements{Affinity: []string{"node-1"}})
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if len(candidates) != 1 {
		t.Fatalf("expected one candidate, got %d", len(candidates))
	}
	if candidates[0].Score != 150 {
		t.Fatalf("score = %v, want 150 (baseline + affinity + healthy)", candidates[0].Score)
	}
	if len(candidates[0].Reasons) != 2 {
		t.Fatalf("reasons = %v, want affinity and health", candidates[0].Reasons)
	}
}

func TestSelectMultipleRespectsCount(t *testing.T) {
	repo := &fakeProviderLister{providers: []*domain.Provider{
		provider("p1", "node-1", domain.ProviderStateEnabled, domain.HealthStateHealthy, `{}`),
		provider("p2", "node-2", domain.ProviderStateEnabled, domain.HealthStateUnknown, `{}`),
		provider("p3", "node-3", domain.ProviderStateEnabled, domain.HealthStateUnknown, `{}`),
	}}
	s := NewScheduler(repo, noopResourceRepo{})

	selected, err := s.SelectMultiple(context.Background(), "orion.io/storage.volume", "v1", nil, 2)
	if err != nil {
		t.Fatalf("select multiple: %v", err)
	}
	if len(selected) != 2 || selected[0].ProviderID != "p1" {
		t.Fatalf("unexpected selection: %+v", selected)
	}

	all, err := s.SelectMultiple(context.Background(), "orion.io/storage.volume", "v1", nil, 10)
	if err != nil {
		t.Fatalf("select multiple: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("count above the candidate set must be clamped, got %d", len(all))
	}

	empty := NewScheduler(&fakeProviderLister{}, noopResourceRepo{})
	if _, err := empty.SelectMultiple(context.Background(), "orion.io/storage.volume", "v1", nil, 1); err == nil {
		t.Fatal("select multiple without candidates must fail")
	}
}
