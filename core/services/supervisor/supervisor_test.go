package supervisor

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/horizon/orion/core/domain"
	registry "github.com/horizon/orion/core/services/plugin_registry"
)

// fakeHealthClient replaces the gRPC client the registry attaches during
// Register. Its HealthCheck is scriptable: fixed response, transport error,
// or blocking until the check context is done (timeout simulation).
type fakeHealthClient struct {
	mu    sync.Mutex
	resp  *registry.HealthCheckResponse
	err   error
	block bool
	calls int
}

func (f *fakeHealthClient) Invoke(ctx context.Context, req *registry.InvokeRequest) (*registry.InvokeResponse, error) {
	return &registry.InvokeResponse{Success: true}, nil
}

func (f *fakeHealthClient) HealthCheck(ctx context.Context, req *registry.HealthCheckRequest) (*registry.HealthCheckResponse, error) {
	f.mu.Lock()
	f.calls++
	block, resp, err := f.block, f.resp, f.err
	f.mu.Unlock()

	if block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	if resp != nil {
		return resp, nil
	}
	return &registry.HealthCheckResponse{Status: registry.HealthHealthy}, nil
}

func (f *fakeHealthClient) setResponse(resp *registry.HealthCheckResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resp, f.err = resp, nil
}

func (f *fakeHealthClient) setError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err, f.resp = err, nil
}

func (f *fakeHealthClient) setBlock(block bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.block = block
}

func (f *fakeHealthClient) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// register registers a plugin with a dummy endpoint (grpc.NewClient is lazy,
// no I/O happens) and swaps in a scriptable fake executor client.
func register(t *testing.T, reg *registry.PluginRegistry, name string) (string, *fakeHealthClient) {
	t.Helper()
	pluginID, err := reg.Register(context.Background(), name, "1.0.0", "test-vendor", &domain.PluginManifest{
		Name:    name,
		Version: "1.0.0",
		ImplementsServices: []domain.ServiceDeclaration{
			{Kind: "orion.io/echo", Version: "v1", Methods: []string{"ping"}},
		},
	}, "127.0.0.1:1")
	if err != nil {
		t.Fatalf("register %s: %v", name, err)
	}
	plugin, err := reg.GetPlugin(context.Background(), pluginID)
	if err != nil {
		t.Fatalf("get %s: %v", name, err)
	}
	fake := &fakeHealthClient{}
	plugin.Client = fake
	return pluginID, fake
}

func mustHealth(t *testing.T, reg *registry.PluginRegistry, pluginID string) (state, message string, lastCheck time.Time) {
	t.Helper()
	state, message, lastCheck, err := reg.Health(pluginID)
	if err != nil {
		t.Fatalf("Health(%s): %v", pluginID, err)
	}
	return state, message, lastCheck
}

// (1) a successful check records HEALTHY, refreshes LastHealthCheck and
// updates LastHeartbeat.
func TestCheckOnceMarksHealthy(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	pluginID, fake := register(t, reg, "healthy-plugin")
	fake.setResponse(&registry.HealthCheckResponse{
		Status:  registry.HealthHealthy,
		Details: map[string]string{"message": "all good"},
	})

	// An old heartbeat: the successful check must refresh it.
	fixed := time.Now().Add(-time.Hour)
	plugin, err := reg.GetPlugin(context.Background(), pluginID)
	if err != nil {
		t.Fatalf("get plugin: %v", err)
	}
	plugin.LastHeartbeat = fixed

	sup := New(reg, time.Minute, time.Second)
	results := sup.CheckOnce(context.Background())
	if len(results) != 1 {
		t.Fatalf("CheckOnce returned %d results, want 1", len(results))
	}
	if results[0].PluginID != pluginID || results[0].State != registry.HealthHealthy {
		t.Fatalf("result = %+v, want plugin %s HEALTHY", results[0], pluginID)
	}
	if results[0].Err != nil {
		t.Fatalf("healthy result carries err %v, want nil", results[0].Err)
	}
	if results[0].Message != "all good" {
		t.Fatalf("result message = %q, want %q", results[0].Message, "all good")
	}

	state, message, lastCheck := mustHealth(t, reg, pluginID)
	if state != registry.HealthHealthy || message != "all good" {
		t.Fatalf("registry health = (%q, %q), want (HEALTHY, %q)", state, message, "all good")
	}
	if lastCheck.IsZero() {
		t.Fatal("LastHealthCheck was not stamped")
	}
	if age := time.Since(lastCheck); age < 0 || age > time.Minute {
		t.Fatalf("LastHealthCheck age = %s, want a fresh timestamp", age)
	}

	plugin, err = reg.GetPlugin(context.Background(), pluginID)
	if err != nil {
		t.Fatalf("get plugin: %v", err)
	}
	if !plugin.LastHeartbeat.After(fixed) {
		t.Fatalf("LastHeartbeat = %v, want refreshed after %v", plugin.LastHeartbeat, fixed)
	}
	if fake.callCount() != 1 {
		t.Fatalf("health check called %d times, want 1", fake.callCount())
	}
}

// (2) a response reporting the plugin as not healthy becomes UNHEALTHY with
// the plugin's own message.
func TestCheckOnceUnhealthyResponse(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	pluginID, fake := register(t, reg, "degraded-plugin")
	fake.setResponse(&registry.HealthCheckResponse{
		Status:  registry.HealthUnhealthy,
		Details: map[string]string{"message": "degraded: disk almost full"},
	})

	results := New(reg, 0, 0).CheckOnce(context.Background())
	if len(results) != 1 {
		t.Fatalf("CheckOnce returned %d results, want 1", len(results))
	}
	if results[0].State != registry.HealthUnhealthy {
		t.Fatalf("state = %q, want UNHEALTHY", results[0].State)
	}
	if results[0].Message != "degraded: disk almost full" {
		t.Fatalf("message = %q, want the plugin's message", results[0].Message)
	}
	if results[0].Err != nil {
		t.Fatalf("unhealthy response must report the failure in State/Message, not Err (got %v)", results[0].Err)
	}

	state, message, _ := mustHealth(t, reg, pluginID)
	if state != registry.HealthUnhealthy || message != "degraded: disk almost full" {
		t.Fatalf("registry health = (%q, %q), want UNHEALTHY with message", state, message)
	}
}

// (3) a transport error becomes UNHEALTHY carrying the error text, and the
// heartbeat is left untouched because only successful checks refresh it.
func TestCheckOnceTransportError(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	pluginID, fake := register(t, reg, "broken-plugin")
	fake.setError(errors.New("connection refused"))

	// A failed check must not touch the heartbeat.
	fixed := time.Now().Add(-time.Hour)
	plugin, err := reg.GetPlugin(context.Background(), pluginID)
	if err != nil {
		t.Fatalf("get plugin: %v", err)
	}
	plugin.LastHeartbeat = fixed

	results := New(reg, 0, 0).CheckOnce(context.Background())
	if len(results) != 1 {
		t.Fatalf("CheckOnce returned %d results, want 1", len(results))
	}
	res := results[0]
	if res.State != registry.HealthUnhealthy {
		t.Fatalf("state = %q, want UNHEALTHY", res.State)
	}
	if res.Err == nil || !strings.Contains(res.Err.Error(), "connection refused") {
		t.Fatalf("err = %v, want the transport error", res.Err)
	}
	if !strings.Contains(res.Message, "connection refused") {
		t.Fatalf("message = %q, want the transport error text", res.Message)
	}

	state, message, _ := mustHealth(t, reg, pluginID)
	if state != registry.HealthUnhealthy || !strings.Contains(message, "connection refused") {
		t.Fatalf("registry health = (%q, %q), want UNHEALTHY with error text", state, message)
	}

	plugin, err = reg.GetPlugin(context.Background(), pluginID)
	if err != nil {
		t.Fatalf("get plugin: %v", err)
	}
	if !plugin.LastHeartbeat.Equal(fixed) {
		t.Fatalf("LastHeartbeat = %v, want unchanged %v after a failed check", plugin.LastHeartbeat, fixed)
	}
}

// (4) results come back sorted by PluginID regardless of registration order.
func TestCheckOnceDeterministicOrder(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	var ids []string
	for _, name := range []string{"alpha-plugin", "beta-plugin", "gamma-plugin", "delta-plugin"} {
		id, _ := register(t, reg, name)
		ids = append(ids, id)
	}
	sort.Strings(ids)

	results := New(reg, 0, 0).CheckOnce(context.Background())
	if len(results) != len(ids) {
		t.Fatalf("CheckOnce returned %d results, want %d", len(results), len(ids))
	}
	for i, res := range results {
		if res.PluginID != ids[i] {
			t.Fatalf("results[%d].PluginID = %s, want %s (sorted order)", i, res.PluginID, ids[i])
		}
		if res.State != registry.HealthHealthy {
			t.Fatalf("results[%d].State = %q, want HEALTHY", i, res.State)
		}
	}
}

// (5) Run performs checks on each tick and returns promptly once the context
// is cancelled, leaving no goroutine behind.
func TestRunStopsOnCancel(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	pluginID, fake := register(t, reg, "loop-plugin")

	sup := New(reg, 5*time.Millisecond, time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		sup.Run(ctx)
		close(done)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for fake.callCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if fake.callCount() == 0 {
		t.Fatal("Run never performed a health check")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after ctx cancellation")
	}

	state, _, _ := mustHealth(t, reg, pluginID)
	if state != registry.HealthHealthy {
		t.Fatalf("state after Run = %q, want HEALTHY", state)
	}
}

// (6) Healthy/Unhealthy list the plugin IDs of each state, sorted.
func TestHealthyAndUnhealthyLists(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	idA, _ := register(t, reg, "a-plugin")
	idB, _ := register(t, reg, "b-plugin")
	idC, _ := register(t, reg, "c-plugin")
	idD, _ := register(t, reg, "d-plugin")

	if err := reg.SetHealth(idA, registry.HealthHealthy, "ok"); err != nil {
		t.Fatalf("SetHealth a: %v", err)
	}
	if err := reg.SetHealth(idC, registry.HealthHealthy, "ok"); err != nil {
		t.Fatalf("SetHealth c: %v", err)
	}
	if err := reg.SetHealth(idB, registry.HealthUnhealthy, "down"); err != nil {
		t.Fatalf("SetHealth b: %v", err)
	}
	// idD stays UNKNOWN.

	wantHealthy := []string{idA, idC}
	sort.Strings(wantHealthy)

	sup := New(reg, 0, 0)
	healthy := sup.Healthy()
	if len(healthy) != 2 || healthy[0] != wantHealthy[0] || healthy[1] != wantHealthy[1] {
		t.Fatalf("Healthy() = %v, want %v", healthy, wantHealthy)
	}
	unhealthy := sup.Unhealthy()
	if len(unhealthy) != 1 || unhealthy[0] != idB {
		t.Fatalf("Unhealthy() = %v, want [%s]", unhealthy, idB)
	}
	for _, id := range append(append([]string{}, healthy...), unhealthy...) {
		if id == idD {
			t.Fatal("UNKNOWN plugin must appear in neither list")
		}
	}
}

// (7) a freshly registered plugin starts UNKNOWN with no health check yet.
func TestInitialStateUnknown(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	pluginID, _ := register(t, reg, "fresh-plugin")

	state, message, lastCheck := mustHealth(t, reg, pluginID)
	if state != registry.HealthUnknown {
		t.Fatalf("initial state = %q, want UNKNOWN", state)
	}
	if message != "" {
		t.Fatalf("initial message = %q, want empty", message)
	}
	if !lastCheck.IsZero() {
		t.Fatalf("initial LastHealthCheck = %v, want zero (never checked)", lastCheck)
	}
}

// (8) a check that exceeds the timeout is reported UNHEALTHY within the
// timeout bound.
func TestCheckOnceTimeout(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	pluginID, fake := register(t, reg, "slow-plugin")
	fake.setBlock(true)

	sup := New(reg, time.Minute, 10*time.Millisecond)
	start := time.Now()
	results := sup.CheckOnce(context.Background())
	elapsed := time.Since(start)

	if len(results) != 1 {
		t.Fatalf("CheckOnce returned %d results, want 1", len(results))
	}
	res := results[0]
	if res.PluginID != pluginID || res.State != registry.HealthUnhealthy {
		t.Fatalf("result = %+v, want %s UNHEALTHY", res, pluginID)
	}
	if !errors.Is(res.Err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", res.Err)
	}
	if elapsed > time.Second {
		t.Fatalf("check took %s, want to be bounded by the 10ms timeout", elapsed)
	}

	state, _, _ := mustHealth(t, reg, pluginID)
	if state != registry.HealthUnhealthy {
		t.Fatalf("registry state = %q, want UNHEALTHY after timeout", state)
	}
}

// The registry stores the registration endpoint; New applies the documented
// defaults and always installs a clock.
func TestRegisterStoresEndpointAndNewDefaults(t *testing.T) {
	reg := registry.NewPluginRegistry(nil)
	pluginID, _ := register(t, reg, "endpoint-plugin")

	plugin, err := reg.GetPlugin(context.Background(), pluginID)
	if err != nil {
		t.Fatalf("get plugin: %v", err)
	}
	if plugin.Endpoint != "127.0.0.1:1" {
		t.Fatalf("Endpoint = %q, want 127.0.0.1:1", plugin.Endpoint)
	}
	if got := reg.EndpointValue(pluginID); got != "127.0.0.1:1" {
		t.Fatalf("EndpointValue = %q, want 127.0.0.1:1", got)
	}
	if got := reg.EndpointValue("ghost"); got != "" {
		t.Fatalf("EndpointValue(ghost) = %q, want empty", got)
	}

	sup := New(reg, 0, -time.Second)
	if sup.interval != 30*time.Second {
		t.Fatalf("interval = %s, want the 30s default", sup.interval)
	}
	if sup.timeout != 5*time.Second {
		t.Fatalf("timeout = %s, want the 5s default", sup.timeout)
	}
	if sup.now == nil || sup.now().IsZero() {
		t.Fatal("New must install a clock")
	}
}
