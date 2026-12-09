package service

import (
	"context"
	"testing"

	"github.com/horizon/orion/core/domain"
)

// fakeSagaExecutor records which workflow the service delegated to.
type fakeSagaExecutor struct {
	attached string
	detached string
}

func (f *fakeSagaExecutor) AttachResources(ctx context.Context, relationshipID string) (*domain.RelationshipExecution, error) {
	f.attached = relationshipID
	return &domain.RelationshipExecution{RelationshipID: relationshipID, Operation: "attach"}, nil
}

func (f *fakeSagaExecutor) DetachResources(ctx context.Context, relationshipID string) (*domain.RelationshipExecution, error) {
	f.detached = relationshipID
	return &domain.RelationshipExecution{RelationshipID: relationshipID, Operation: "detach"}, nil
}

// TestAttachAndDetachDelegateToSagaExecutor proves the consolidation: the
// service is a thin facade and the executor is the single saga
// implementation for both directions.
func TestAttachAndDetachDelegateToSagaExecutor(t *testing.T) {
	executor := &fakeSagaExecutor{}
	svc := NewRelationshipService(nil, nil, nil, executor)

	attachExec, err := svc.Attach(context.Background(), "rel-1")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	if executor.attached != "rel-1" || attachExec.Operation != "attach" {
		t.Fatalf("attach not delegated: executor=%q exec=%#v", executor.attached, attachExec)
	}

	detachExec, err := svc.Detach(context.Background(), "rel-1")
	if err != nil {
		t.Fatalf("detach: %v", err)
	}
	if executor.detached != "rel-1" || detachExec.Operation != "detach" {
		t.Fatalf("detach not delegated: executor=%q exec=%#v", executor.detached, detachExec)
	}
}

// TestAttachAndDetachRequireSagaExecutor proves the failure mode stays
// explicit when no executor is wired.
func TestAttachAndDetachRequireSagaExecutor(t *testing.T) {
	svc := NewRelationshipService(nil, nil, nil)

	if _, err := svc.Attach(context.Background(), "rel-1"); err == nil {
		t.Fatal("attach without executor must fail")
	}
	if _, err := svc.Detach(context.Background(), "rel-1"); err == nil {
		t.Fatal("detach without executor must fail")
	}
}
