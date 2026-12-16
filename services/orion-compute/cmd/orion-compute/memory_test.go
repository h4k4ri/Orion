package main

import (
	"context"
	"errors"
	"testing"

	"github.com/horizon/orion/libs/go/kit/compute"
	"github.com/horizon/orion/libs/go/kit/task"
	"github.com/horizon/orion/services/orion-compute/internal/ports"
)

func TestMemoryStoreServers(t *testing.T) {
	t.Parallel()

	store := newMemoryStore()
	ctx := context.Background()

	if _, err := store.GetServer(ctx, "srv-1"); !errors.Is(err, ports.ErrServerNotFound) {
		t.Fatalf("expected ErrServerNotFound, got %v", err)
	}
	if items, err := store.ListServers(ctx); err != nil || len(items) != 0 {
		t.Fatalf("unexpected list: %#v %v", items, err)
	}

	server := compute.Server{ID: "srv-1", ProjectID: "proj-1"}
	if err := store.SaveServer(ctx, server); err != nil {
		t.Fatalf("SaveServer returned error: %v", err)
	}
	got, err := store.GetServer(ctx, "srv-1")
	if err != nil || got.ProjectID != "proj-1" {
		t.Fatalf("unexpected server: %#v %v", got, err)
	}
	items, err := store.ListServers(ctx)
	if err != nil || len(items) != 1 {
		t.Fatalf("unexpected list: %#v %v", items, err)
	}

	if err := store.DeleteServer(ctx, "srv-1"); err != nil {
		t.Fatalf("DeleteServer returned error: %v", err)
	}
	if _, err := store.GetServer(ctx, "srv-1"); !errors.Is(err, ports.ErrServerNotFound) {
		t.Fatalf("expected ErrServerNotFound, got %v", err)
	}
}

func TestMemoryStoreTasks(t *testing.T) {
	t.Parallel()

	store := newMemoryStore()
	ctx := context.Background()

	if _, err := store.GetTask(ctx, "tsk-1"); !errors.Is(err, ports.ErrTaskNotFound) {
		t.Fatalf("expected ErrTaskNotFound, got %v", err)
	}

	if err := store.SaveTask(ctx, task.Task{ID: "tsk-1", Status: task.StatusRunning}); err != nil {
		t.Fatalf("SaveTask returned error: %v", err)
	}
	got, err := store.GetTask(ctx, "tsk-1")
	if err != nil || got.Status != task.StatusRunning {
		t.Fatalf("unexpected task: %#v %v", got, err)
	}

	if err := store.SaveTask(ctx, task.Task{ID: "tsk-1", Status: task.StatusSucceeded}); err != nil {
		t.Fatalf("SaveTask returned error: %v", err)
	}
	got, err = store.GetTask(ctx, "tsk-1")
	if err != nil || got.Status != task.StatusSucceeded {
		t.Fatalf("unexpected task: %#v %v", got, err)
	}
}
