package node

import (
	"context"
	"sync"
	"testing"
	"time"
)

func newNode(id string, status NodeStatus, capabilities map[string]interface{}) *Node {
	return &Node{
		ID:           id,
		Name:         id,
		Address:      "127.0.0.1",
		Port:         8443,
		Status:       status,
		Capabilities: capabilities,
	}
}

func TestRegistryRegisterGetAndList(t *testing.T) {
	ctx := context.Background()
	registry := NewInMemoryRegistry()

	before := time.Now()
	a := newNode("node-a", NodeStatusOnline, map[string]interface{}{"storage": true})
	b := newNode("node-b", NodeStatusOffline, map[string]interface{}{"compute": true})

	for _, n := range []*Node{a, b} {
		if err := registry.Register(ctx, n); err != nil {
			t.Fatalf("register %s: %v", n.ID, err)
		}
		if n.LastSeen.Before(before) {
			t.Fatalf("register %s did not stamp LastSeen", n.ID)
		}
	}

	got, err := registry.Get(ctx, "node-a")
	if err != nil {
		t.Fatalf("get node-a: %v", err)
	}
	if got != a {
		t.Fatalf("get returned %p, want registered pointer %p", got, a)
	}

	all, err := registry.List(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("list returned %d nodes, want 2", len(all))
	}

	// Re-registering an existing id updates the record in place.
	updated := newNode("node-a", NodeStatusDraining, nil)
	if err := registry.Register(ctx, updated); err != nil {
		t.Fatalf("re-register node-a: %v", err)
	}
	got, err = registry.Get(ctx, "node-a")
	if err != nil || got.Status != NodeStatusDraining {
		t.Fatalf("get after re-register: %+v, %v", got, err)
	}
	if all, _ := registry.List(ctx); len(all) != 2 {
		t.Fatalf("re-register must not duplicate nodes, got %d", len(all))
	}
}

func TestRegistryDeregister(t *testing.T) {
	ctx := context.Background()
	registry := NewInMemoryRegistry()

	if err := registry.Register(ctx, newNode("node-a", NodeStatusOnline, nil)); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := registry.Deregister(ctx, "node-a"); err != nil {
		t.Fatalf("deregister: %v", err)
	}
	if _, err := registry.Get(ctx, "node-a"); err == nil {
		t.Fatal("get after deregister must fail")
	}
	// Deregistering an unknown node is a no-op.
	if err := registry.Deregister(ctx, "missing"); err != nil {
		t.Fatalf("deregister unknown: %v", err)
	}
}

func TestRegistryGetUnknown(t *testing.T) {
	registry := NewInMemoryRegistry()
	if _, err := registry.Get(context.Background(), "missing"); err == nil {
		t.Fatal("get unknown node must fail")
	}
}

func TestRegistryListByCapabilityFiltersStatusAndCapability(t *testing.T) {
	ctx := context.Background()
	registry := NewInMemoryRegistry()

	nodes := []*Node{
		newNode("online-storage", NodeStatusOnline, map[string]interface{}{"storage": true}),
		newNode("online-compute", NodeStatusOnline, map[string]interface{}{"compute": true}),
		newNode("offline-storage", NodeStatusOffline, map[string]interface{}{"storage": true}),
		newNode("draining-storage", NodeStatusDraining, map[string]interface{}{"storage": true}),
		newNode("online-no-caps", NodeStatusOnline, nil),
	}
	for _, n := range nodes {
		if err := registry.Register(ctx, n); err != nil {
			t.Fatalf("register %s: %v", n.ID, err)
		}
	}

	got, err := registry.ListByCapability(ctx, "storage")
	if err != nil {
		t.Fatalf("list by capability: %v", err)
	}
	if len(got) != 1 || got[0].ID != "online-storage" {
		t.Fatalf("expected only the online storage node, got %+v", got)
	}

	none, err := registry.ListByCapability(ctx, "gpu")
	if err != nil {
		t.Fatalf("list unknown capability: %v", err)
	}
	if len(none) != 0 {
		t.Fatalf("expected no nodes for unknown capability, got %d", len(none))
	}
}

func TestRegistryUpdateStatusAndPlugins(t *testing.T) {
	ctx := context.Background()
	registry := NewInMemoryRegistry()

	if err := registry.Register(ctx, newNode("node-a", NodeStatusOnline, nil)); err != nil {
		t.Fatalf("register: %v", err)
	}

	if err := registry.UpdateStatus(ctx, "node-a", NodeStatusDraining); err != nil {
		t.Fatalf("update status: %v", err)
	}
	got, _ := registry.Get(ctx, "node-a")
	if got.Status != NodeStatusDraining {
		t.Fatalf("status = %q, want %q", got.Status, NodeStatusDraining)
	}

	plugins := []string{"storage.zfs", "network.vpc"}
	if err := registry.UpdatePlugins(ctx, "node-a", plugins); err != nil {
		t.Fatalf("update plugins: %v", err)
	}
	got, _ = registry.Get(ctx, "node-a")
	if len(got.Plugins) != 2 || got.Plugins[0] != "storage.zfs" {
		t.Fatalf("plugins = %v, want %v", got.Plugins, plugins)
	}

	if err := registry.UpdateStatus(ctx, "missing", NodeStatusOnline); err == nil {
		t.Fatal("update status of unknown node must fail")
	}
	if err := registry.UpdatePlugins(ctx, "missing", nil); err == nil {
		t.Fatal("update plugins of unknown node must fail")
	}
}

func TestRegistryHeartbeatMarksOnline(t *testing.T) {
	ctx := context.Background()
	registry := NewInMemoryRegistry()

	node := newNode("node-a", NodeStatusOffline, nil)
	node.LastSeen = time.Now().Add(-time.Hour)
	if err := registry.Register(ctx, node); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := registry.UpdateStatus(ctx, "node-a", NodeStatusDraining); err != nil {
		t.Fatalf("update status: %v", err)
	}

	before := time.Now()
	if err := registry.Heartbeat(ctx, "node-a"); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	got, _ := registry.Get(ctx, "node-a")
	if got.Status != NodeStatusOnline {
		t.Fatalf("heartbeat status = %q, want online", got.Status)
	}
	if got.LastSeen.Before(before) {
		t.Fatal("heartbeat did not refresh LastSeen")
	}

	if err := registry.Heartbeat(ctx, "missing"); err == nil {
		t.Fatal("heartbeat of unknown node must fail")
	}
}

func TestRegistryConcurrentAccess(t *testing.T) {
	ctx := context.Background()
	registry := NewInMemoryRegistry()

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := "node-" + string(rune('a'+i))
			if err := registry.Register(ctx, newNode(id, NodeStatusOnline, map[string]interface{}{"compute": true})); err != nil {
				t.Errorf("register %s: %v", id, err)
				return
			}
			_, _ = registry.List(ctx)
			_, _ = registry.ListByCapability(ctx, "compute")
			_ = registry.Heartbeat(ctx, id)
			_ = registry.UpdatePlugins(ctx, id, []string{"p"})
		}(i)
	}
	wg.Wait()

	all, err := registry.List(ctx)
	if err != nil || len(all) != 16 {
		t.Fatalf("list after concurrent registration: %d, %v", len(all), err)
	}
}
