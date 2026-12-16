package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/horizon/orion/core/domain"
)

type fakeProviderRepo struct {
	byID      map[string]*domain.Provider
	created   []*domain.Provider
	updated   []*domain.Provider
	deleted   []string
	createErr error
	updateErr error
	deleteErr error
	listErr   error
}

func newFakeProviderRepo() *fakeProviderRepo {
	return &fakeProviderRepo{byID: make(map[string]*domain.Provider)}
}

func (r *fakeProviderRepo) Create(ctx context.Context, p *domain.Provider) error {
	if r.createErr != nil {
		return r.createErr
	}
	clone := *p
	r.byID[p.ProviderID] = &clone
	r.created = append(r.created, p)
	return nil
}

func (r *fakeProviderRepo) Get(ctx context.Context, id string) (*domain.Provider, error) {
	p, ok := r.byID[id]
	if !ok {
		return nil, fmt.Errorf("provider not found: %s", id)
	}
	clone := *p
	return &clone, nil
}

func (r *fakeProviderRepo) Update(ctx context.Context, p *domain.Provider) error {
	if r.updateErr != nil {
		return r.updateErr
	}
	clone := *p
	r.byID[p.ProviderID] = &clone
	r.updated = append(r.updated, p)
	return nil
}

func (r *fakeProviderRepo) Delete(ctx context.Context, id string) error {
	if r.deleteErr != nil {
		return r.deleteErr
	}
	delete(r.byID, id)
	r.deleted = append(r.deleted, id)
	return nil
}

func (r *fakeProviderRepo) List(ctx context.Context) ([]*domain.Provider, error) {
	if r.listErr != nil {
		return nil, r.listErr
	}
	result := make([]*domain.Provider, 0, len(r.byID))
	for _, p := range r.byID {
		clone := *p
		result = append(result, &clone)
	}
	return result, nil
}

func (r *fakeProviderRepo) ListByPlugin(ctx context.Context, pluginID string) ([]*domain.Provider, error) {
	var result []*domain.Provider
	for _, p := range r.byID {
		if p.PluginID == pluginID {
			clone := *p
			result = append(result, &clone)
		}
	}
	return result, nil
}

func TestRegisterPersistsProvider(t *testing.T) {
	ctx := context.Background()
	repo := newFakeProviderRepo()
	registry := NewRegistry(repo)

	config := json.RawMessage(`{"pool":"tank"}`)
	id, err := registry.Register(ctx, "plugin-1", "zfs-primary", "zfs://node-1", config)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if id == "" {
		t.Fatal("register returned an empty provider id")
	}
	if len(repo.created) != 1 {
		t.Fatalf("expected one persisted provider, got %d", len(repo.created))
	}

	stored := repo.created[0]
	if stored.ProviderID != id || stored.PluginID != "plugin-1" || stored.Name != "zfs-primary" || stored.Endpoint != "zfs://node-1" {
		t.Fatalf("unexpected persisted provider: %+v", stored)
	}
	if stored.AdministrativeState != domain.ProviderStateEnabled || stored.HealthState != domain.HealthStateUnknown || stored.Generation != 1 {
		t.Fatalf("unexpected initial state: %+v", stored)
	}

	got, err := registry.Get(ctx, id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.ProviderID != id {
		t.Fatalf("get returned %q, want %q", got.ProviderID, id)
	}
	if listed := registry.List(ctx); len(listed) != 1 {
		t.Fatalf("list returned %d providers, want 1", len(listed))
	}
}

func TestRegisterReturnsPersistenceError(t *testing.T) {
	repo := newFakeProviderRepo()
	repo.createErr = fmt.Errorf("database down")
	registry := NewRegistry(repo)

	if _, err := registry.Register(context.Background(), "plugin-1", "name", "endpoint", nil); err == nil {
		t.Fatal("register must surface the repository error")
	}
	if len(registry.List(context.Background())) != 0 {
		t.Fatal("a provider must not be cached when persistence fails")
	}
}

func TestUnregisterRemovesProvider(t *testing.T) {
	ctx := context.Background()
	repo := newFakeProviderRepo()
	registry := NewRegistry(repo)
	id, err := registry.Register(ctx, "plugin-1", "name", "endpoint", nil)
	if err != nil {
		t.Fatalf("register: %v", err)
	}

	if err := registry.Unregister(ctx, id); err != nil {
		t.Fatalf("unregister: %v", err)
	}
	if len(repo.deleted) != 1 || repo.deleted[0] != id {
		t.Fatalf("expected delete of %q, got %v", id, repo.deleted)
	}
	if _, err := registry.Get(ctx, id); err == nil {
		t.Fatal("unregistered provider must not be resolvable")
	}
}

func TestUnregisterUnknownProvider(t *testing.T) {
	registry := NewRegistry(newFakeProviderRepo())
	if err := registry.Unregister(context.Background(), "missing"); err == nil {
		t.Fatal("unregister of an unknown provider must fail")
	}
}

func TestUnregisterPropagatesDeleteError(t *testing.T) {
	ctx := context.Background()
	repo := newFakeProviderRepo()
	registry := NewRegistry(repo)
	id, err := registry.Register(ctx, "plugin-1", "name", "endpoint", nil)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	repo.deleteErr = fmt.Errorf("delete failed")

	if err := registry.Unregister(ctx, id); err == nil {
		t.Fatal("unregister must surface the repository error")
	}
	if _, err := registry.Get(ctx, id); err != nil {
		t.Fatal("provider must stay cached when deletion fails")
	}
}

func TestGetUnknownProvider(t *testing.T) {
	registry := NewRegistry(newFakeProviderRepo())
	if _, err := registry.Get(context.Background(), "missing"); err == nil {
		t.Fatal("get of an unknown provider must fail")
	}
}

func TestUpdateHealthRecordsObservedGeneration(t *testing.T) {
	ctx := context.Background()
	repo := newFakeProviderRepo()
	registry := NewRegistry(repo)
	id, err := registry.Register(ctx, "plugin-1", "name", "endpoint", nil)
	if err != nil {
		t.Fatalf("register: %v", err)
	}

	if err := registry.UpdateHealth(ctx, id, domain.HealthStateHealthy); err != nil {
		t.Fatalf("update health: %v", err)
	}
	got, err := registry.Get(ctx, id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.HealthState != domain.HealthStateHealthy || got.ObservedGeneration != got.Generation {
		t.Fatalf("health not recorded: %+v", got)
	}
	if len(repo.updated) != 1 {
		t.Fatalf("expected one persisted update, got %d", len(repo.updated))
	}
}

func TestUpdateHealthUnknownProvider(t *testing.T) {
	registry := NewRegistry(newFakeProviderRepo())
	if err := registry.UpdateHealth(context.Background(), "missing", domain.HealthStateHealthy); err == nil {
		t.Fatal("health update of an unknown provider must fail")
	}
}

func TestUpdateHealthPropagatesRepositoryError(t *testing.T) {
	ctx := context.Background()
	repo := newFakeProviderRepo()
	registry := NewRegistry(repo)
	id, err := registry.Register(ctx, "plugin-1", "name", "endpoint", nil)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	repo.updateErr = fmt.Errorf("update failed")

	if err := registry.UpdateHealth(ctx, id, domain.HealthStateDegraded); err == nil {
		t.Fatal("health update must surface the repository error")
	}
}

func TestSetEnabledTogglesAdministrativeState(t *testing.T) {
	ctx := context.Background()
	registry := NewRegistry(newFakeProviderRepo())
	id, err := registry.Register(ctx, "plugin-1", "name", "endpoint", nil)
	if err != nil {
		t.Fatalf("register: %v", err)
	}

	if err := registry.SetEnabled(ctx, id, false); err != nil {
		t.Fatalf("disable: %v", err)
	}
	got, err := registry.Get(ctx, id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.AdministrativeState != domain.ProviderStateDisabled || got.Generation != 2 {
		t.Fatalf("disable did not bump generation: %+v", got)
	}

	if err := registry.SetEnabled(ctx, id, true); err != nil {
		t.Fatalf("enable: %v", err)
	}
	got, err = registry.Get(ctx, id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.AdministrativeState != domain.ProviderStateEnabled || got.Generation != 3 {
		t.Fatalf("enable did not bump generation: %+v", got)
	}
}

func TestSetEnabledUnknownProvider(t *testing.T) {
	registry := NewRegistry(newFakeProviderRepo())
	if err := registry.SetEnabled(context.Background(), "missing", true); err == nil {
		t.Fatal("state change of an unknown provider must fail")
	}
}

func TestSetEnabledPropagatesRepositoryError(t *testing.T) {
	ctx := context.Background()
	repo := newFakeProviderRepo()
	registry := NewRegistry(repo)
	id, err := registry.Register(ctx, "plugin-1", "name", "endpoint", nil)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	repo.updateErr = fmt.Errorf("update failed")

	if err := registry.SetEnabled(ctx, id, false); err == nil {
		t.Fatal("state change must surface the repository error")
	}
}
