package service

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/horizon/orion/core/domain"
)

type fakeRelationshipRepo struct {
	byID      map[string]*domain.ResourceRelationship
	createErr error
	getErr    error
	updateErr error
	listErr   error
	list      []*domain.ResourceRelationship
}

func newFakeRelationshipRepo() *fakeRelationshipRepo {
	return &fakeRelationshipRepo{byID: make(map[string]*domain.ResourceRelationship)}
}

func (r *fakeRelationshipRepo) Create(ctx context.Context, rel *domain.ResourceRelationship) error {
	if r.createErr != nil {
		return r.createErr
	}
	clone := *rel
	r.byID[rel.ID] = &clone
	return nil
}

func (r *fakeRelationshipRepo) Get(ctx context.Context, id string) (*domain.ResourceRelationship, error) {
	if r.getErr != nil {
		return nil, r.getErr
	}
	rel, ok := r.byID[id]
	if !ok {
		return nil, fmt.Errorf("relationship not found: %s", id)
	}
	clone := *rel
	return &clone, nil
}

func (r *fakeRelationshipRepo) Update(ctx context.Context, rel *domain.ResourceRelationship) error {
	if r.updateErr != nil {
		return r.updateErr
	}
	clone := *rel
	r.byID[rel.ID] = &clone
	return nil
}

func (r *fakeRelationshipRepo) Delete(ctx context.Context, id string) error {
	delete(r.byID, id)
	return nil
}

func (r *fakeRelationshipRepo) List(ctx context.Context, tenantID, projectID string) ([]*domain.ResourceRelationship, error) {
	if r.listErr != nil {
		return nil, r.listErr
	}
	return r.list, nil
}

type fakeResourceRepo struct {
	byID map[string]*domain.Resource
	err  error
}

func (r *fakeResourceRepo) Create(ctx context.Context, res *domain.Resource) error { return nil }

func (r *fakeResourceRepo) Get(ctx context.Context, id string) (*domain.Resource, error) {
	if r.err != nil {
		return nil, r.err
	}
	res, ok := r.byID[id]
	if !ok {
		return nil, fmt.Errorf("resource not found: %s", id)
	}
	clone := *res
	return &clone, nil
}

func (r *fakeResourceRepo) Update(ctx context.Context, res *domain.Resource) error { return nil }
func (r *fakeResourceRepo) Delete(ctx context.Context, id string) error            { return nil }
func (r *fakeResourceRepo) List(ctx context.Context, tenantID, projectID string) ([]*domain.Resource, error) {
	return nil, nil
}
func (r *fakeResourceRepo) ListByKind(ctx context.Context, kind, version string) ([]*domain.Resource, error) {
	return nil, nil
}
func (r *fakeResourceRepo) ListAll(ctx context.Context) ([]*domain.Resource, error) {
	return nil, nil
}

func newRelationshipFixtures() (*fakeRelationshipRepo, *fakeResourceRepo) {
	resources := &fakeResourceRepo{byID: map[string]*domain.Resource{
		"res-a":   {ID: "res-a", State: domain.ResourceStateAvailable},
		"res-b":   {ID: "res-b", State: domain.ResourceStateAvailable},
		"res-off": {ID: "res-off", State: domain.ResourceStateError},
	}}
	return newFakeRelationshipRepo(), resources
}

func TestCreateRelationshipValidatesResources(t *testing.T) {
	ctx := context.Background()
	relRepo, resRepo := newRelationshipFixtures()
	svc := NewRelationshipService(relRepo, resRepo, nil, &fakeSagaExecutor{})

	tests := []struct {
		name    string
		req     *CreateRelationshipRequest
		resErr  error
		wantErr string
	}{
		{
			name:    "missing source",
			req:     &CreateRelationshipRequest{SourceResourceID: "nope", TargetResourceID: "res-b"},
			wantErr: "source resource not found",
		},
		{
			name:    "missing target",
			req:     &CreateRelationshipRequest{SourceResourceID: "res-a", TargetResourceID: "nope"},
			wantErr: "target resource not found",
		},
		{
			name:    "source not available",
			req:     &CreateRelationshipRequest{SourceResourceID: "res-off", TargetResourceID: "res-b"},
			wantErr: "source resource must be AVAILABLE",
		},
		{
			name:    "target not available",
			req:     &CreateRelationshipRequest{SourceResourceID: "res-a", TargetResourceID: "res-off"},
			wantErr: "target resource must be AVAILABLE",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.CreateRelationship(ctx, tc.req); err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
		})
	}
}

func TestCreateRelationshipPersistsPendingRelationship(t *testing.T) {
	ctx := context.Background()
	relRepo, resRepo := newRelationshipFixtures()
	svc := NewRelationshipService(relRepo, resRepo, nil, &fakeSagaExecutor{})

	config := json.RawMessage(`{"mode":"rw"}`)
	got, err := svc.CreateRelationship(ctx, &CreateRelationshipRequest{
		TenantID:         "tenant-1",
		ProjectID:        "project-1",
		RelationshipKind: "orion.io/storage.attachment",
		SourceResourceID: "res-a",
		TargetResourceID: "res-b",
		Config:           config,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if got.ID == "" || got.State != string(domain.RelationshipStatePending) || got.Generation != 1 {
		t.Fatalf("unexpected response: %+v", got)
	}
	if got.TenantID != "tenant-1" || got.ProjectID != "project-1" || got.SourceResourceID != "res-a" || got.TargetResourceID != "res-b" {
		t.Fatalf("response lost fields: %+v", got)
	}
	if string(got.Config) != string(config) {
		t.Fatalf("config = %s, want %s", got.Config, config)
	}
	if _, err := relRepo.Get(ctx, got.ID); err != nil {
		t.Fatalf("relationship was not persisted: %v", err)
	}
}

func TestCreateRelationshipPropagatesCreateError(t *testing.T) {
	relRepo, resRepo := newRelationshipFixtures()
	relRepo.createErr = fmt.Errorf("insert failed")
	svc := NewRelationshipService(relRepo, resRepo, nil, &fakeSagaExecutor{})

	_, err := svc.CreateRelationship(context.Background(), &CreateRelationshipRequest{
		SourceResourceID: "res-a",
		TargetResourceID: "res-b",
	})
	if err == nil {
		t.Fatal("create must surface the repository error")
	}
}

func TestGetRelationship(t *testing.T) {
	ctx := context.Background()
	relRepo, resRepo := newRelationshipFixtures()
	relRepo.byID["rel-1"] = &domain.ResourceRelationship{
		ID: "rel-1", RelationshipKind: "orion.io/storage.attachment",
		State: domain.RelationshipStateActive, Generation: 2,
	}
	svc := NewRelationshipService(relRepo, resRepo, nil, &fakeSagaExecutor{})

	got, err := svc.GetRelationship(ctx, "rel-1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.ID != "rel-1" || got.State != string(domain.RelationshipStateActive) || got.Generation != 2 {
		t.Fatalf("unexpected response: %+v", got)
	}

	if _, err := svc.GetRelationship(ctx, "missing"); err == nil {
		t.Fatal("get of an unknown relationship must fail")
	}
}

func TestListRelationships(t *testing.T) {
	ctx := context.Background()
	relRepo, resRepo := newRelationshipFixtures()
	relRepo.list = []*domain.ResourceRelationship{
		{ID: "rel-1", State: domain.RelationshipStatePending},
		{ID: "rel-2", State: domain.RelationshipStateActive},
	}
	svc := NewRelationshipService(relRepo, resRepo, nil, &fakeSagaExecutor{})

	got, err := svc.ListRelationships(ctx, "tenant-1", "project-1")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(got) != 2 || got[0].ID != "rel-1" || got[1].State != string(domain.RelationshipStateActive) {
		t.Fatalf("unexpected list response: %+v", got)
	}

	relRepo.listErr = fmt.Errorf("query failed")
	if _, err := svc.ListRelationships(ctx, "tenant-1", "project-1"); err == nil {
		t.Fatal("list must surface the repository error")
	}
}
