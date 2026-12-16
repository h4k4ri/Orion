package kernel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"testing"

	"github.com/horizon/orion/core/adapters/memory"
	"github.com/horizon/orion/core/domain"
	"github.com/horizon/orion/core/ports"
	coreplugins "github.com/horizon/orion/core/services/plugin_registry"
	"github.com/jackc/pgx/v5"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestNewInMemory(t *testing.T) {
	t.Setenv("ORION_DB_DSN", "")
	t.Setenv("ORION_CONTRACTS_DIR", t.TempDir())

	k, err := New(context.Background(), testLogger())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if k.ResourceService == nil || k.OperationService == nil || k.ResourceRuntime == nil {
		t.Fatalf("core services not wired: %+v", k)
	}
	if k.ResourceRepo == nil || k.ProviderRepo == nil || k.PluginRegistry == nil || k.Bus == nil || k.ContractRegistry == nil {
		t.Fatalf("core ports not wired: %+v", k)
	}
	if k.Supervisor == nil {
		t.Fatal("supervisor not wired")
	}
	if k.store != nil {
		t.Fatal("in-memory kernel must not hold a postgres store")
	}
	if err := k.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if err := k.Shutdown(context.Background()); err != nil {
		t.Fatalf("second Shutdown: %v", err)
	}
}

func TestNewNilLoggerDefaults(t *testing.T) {
	t.Setenv("ORION_DB_DSN", "")
	t.Setenv("ORION_CONTRACTS_DIR", t.TempDir())

	k, err := New(context.Background(), nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = k.Shutdown(context.Background()) })
}

func TestNewRejectsUnparseableDSN(t *testing.T) {
	t.Setenv("ORION_DB_DSN", "://not-a-dsn")

	if k, err := New(context.Background(), testLogger()); err == nil {
		_ = k.Shutdown(context.Background())
		t.Fatal("New with an invalid DSN: got nil error")
	}
}

func TestNewDegradesOnUnloadableContracts(t *testing.T) {
	t.Setenv("ORION_DB_DSN", "")
	t.Setenv("ORION_CONTRACTS_DIR", "/nonexistent/contracts-dir")

	k, err := New(context.Background(), testLogger())
	if err != nil {
		t.Fatalf("New must not fail on an unloadable contracts dir: %v", err)
	}
	t.Cleanup(func() { _ = k.Shutdown(context.Background()) })
	if got := len(k.ContractRegistry.List()); got != 0 {
		t.Fatalf("contracts: got %d entries, want 0", got)
	}
}

func TestNilKernelShutdown(t *testing.T) {
	var k *Kernel
	if err := k.Shutdown(context.Background()); err != nil {
		t.Fatalf("nil kernel Shutdown: %v", err)
	}
}

func TestIsNotFound(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"memory sentinel", memory.ErrNotFound, true},
		{"wrapped memory sentinel", fmt.Errorf("provider not found: %w", memory.ErrNotFound), true},
		{"pgx no rows", pgx.ErrNoRows, true},
		{"wrapped pgx no rows", fmt.Errorf("resource not found: %w", pgx.ErrNoRows), true},
		{"unrelated", errors.New("connection reset"), false},
		{"nil", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsNotFound(tc.err); got != tc.want {
				t.Fatalf("IsNotFound(%v): got %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

type fakeExecutor struct {
	response *coreplugins.InvokeResponse
	err      error
	last     *coreplugins.InvokeRequest
}

func (f *fakeExecutor) Invoke(_ context.Context, req *coreplugins.InvokeRequest) (*coreplugins.InvokeResponse, error) {
	f.last = req
	if f.err != nil {
		return nil, f.err
	}
	return f.response, nil
}

func (f *fakeExecutor) HealthCheck(context.Context, *coreplugins.HealthCheckRequest) (*coreplugins.HealthCheckResponse, error) {
	return &coreplugins.HealthCheckResponse{Status: "HEALTHY"}, nil
}

type operatorFixture struct {
	operator  *pluginOperator
	registry  *coreplugins.PluginRegistry
	providers ports.ProviderRepository
	provider  *domain.Provider
	executor  *fakeExecutor
}

func newOperatorFixture(t *testing.T) *operatorFixture {
	t.Helper()
	t.Setenv("ORION_DB_DSN", "")
	t.Setenv("ORION_CONTRACTS_DIR", t.TempDir())

	k, err := New(context.Background(), testLogger())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = k.Shutdown(context.Background()) })

	provider := &domain.Provider{
		ProviderID:          "prov-1",
		PluginID:            "plugin-placeholder",
		NodeID:              "node-1",
		AdministrativeState: domain.ProviderStateEnabled,
		HealthState:         domain.HealthStateUnknown,
		Generation:          1,
	}
	if err := k.ProviderRepo.Create(context.Background(), provider); err != nil {
		t.Fatalf("create provider: %v", err)
	}
	return &operatorFixture{
		operator:  newPluginOperator(k.ProviderRepo, k.PluginRegistry),
		registry:  k.PluginRegistry,
		providers: k.ProviderRepo,
		provider:  provider,
		executor:  &fakeExecutor{},
	}
}

func (f *operatorFixture) registerPlugin(t *testing.T) string {
	t.Helper()
	pluginID, err := f.registry.Register(context.Background(), "test-plugin", "1.0.0", "vendor", &domain.PluginManifest{
		Name:    "test-plugin",
		Version: "1.0.0",
		Implements: []domain.ResourceDeclaration{
			{Kind: "orion.io/test.widget", Version: "v1"},
		},
	}, "127.0.0.1:1")
	if err != nil {
		t.Fatalf("register plugin: %v", err)
	}
	return pluginID
}

func (f *operatorFixture) attachExecutor(t *testing.T, pluginID string) {
	t.Helper()
	plugin, err := f.registry.GetPlugin(context.Background(), pluginID)
	if err != nil {
		t.Fatalf("get plugin: %v", err)
	}
	plugin.Client = f.executor
}

func TestInvokeResource(t *testing.T) {
	fixture := newOperatorFixture(t)
	pluginID := fixture.registerPlugin(t)
	fixture.attachExecutor(t, pluginID)
	fixture.provider.PluginID = pluginID
	if err := memoryProviderUpdate(t, fixture); err != nil {
		t.Fatalf("update provider: %v", err)
	}

	fixture.executor.response = &coreplugins.InvokeResponse{
		Success: true,
		Output:  json.RawMessage(`{"id":"widget-1"}`),
	}
	result, err := fixture.operator.InvokeResource(context.Background(), "prov-1", "create", json.RawMessage(`{"size":1}`))
	if err != nil {
		t.Fatalf("InvokeResource: %v", err)
	}
	if !result.Success || string(result.Output) != `{"id":"widget-1"}` {
		t.Fatalf("unexpected result: %+v", result)
	}
	if fixture.executor.last.ProviderID != "prov-1" || fixture.executor.last.Operation != "create" {
		t.Fatalf("unexpected invoke request: %+v", fixture.executor.last)
	}
	if string(fixture.executor.last.Input) != `{"size":1}` {
		t.Fatalf("unexpected input: %s", fixture.executor.last.Input)
	}
}

func TestInvokeResourceMapsPluginError(t *testing.T) {
	fixture := newOperatorFixture(t)
	pluginID := fixture.registerPlugin(t)
	fixture.attachExecutor(t, pluginID)
	fixture.provider.PluginID = pluginID
	if err := memoryProviderUpdate(t, fixture); err != nil {
		t.Fatalf("update provider: %v", err)
	}

	fixture.executor.response = &coreplugins.InvokeResponse{
		Success: false,
		Error:   &coreplugins.OrionError{Code: "quota_exceeded", Message: "project quota exceeded"},
	}
	result, err := fixture.operator.InvokeResource(context.Background(), "prov-1", "create", nil)
	if err != nil {
		t.Fatalf("InvokeResource: %v", err)
	}
	if result.Success || result.ErrorCode != "quota_exceeded" || result.ErrorMsg != "project quota exceeded" {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestInvokeResourceForResourcePreservesKind(t *testing.T) {
	fixture := newOperatorFixture(t)
	pluginID := fixture.registerPlugin(t)
	fixture.attachExecutor(t, pluginID)
	fixture.provider.PluginID = pluginID
	if err := memoryProviderUpdate(t, fixture); err != nil {
		t.Fatalf("update provider: %v", err)
	}

	fixture.executor.response = &coreplugins.InvokeResponse{Success: true, Output: json.RawMessage(`{}`)}
	resource := &domain.Resource{ID: "res-1", ProviderID: "prov-1", Kind: "orion.io/test.widget", Version: "v1"}
	if _, err := fixture.operator.InvokeResourceForResource(context.Background(), resource, "resize", json.RawMessage(`{"size":2}`)); err != nil {
		t.Fatalf("InvokeResourceForResource: %v", err)
	}
	if fixture.executor.last.Kind != "orion.io/test.widget" || fixture.executor.last.Version != "v1" {
		t.Fatalf("kind/version not forwarded: %+v", fixture.executor.last)
	}
	if fixture.executor.last.Operation != "resize" {
		t.Fatalf("unexpected operation: %+v", fixture.executor.last)
	}
}

func TestOperatorErrors(t *testing.T) {
	fixture := newOperatorFixture(t)
	pluginID := fixture.registerPlugin(t)

	t.Run("provider missing", func(t *testing.T) {
		if _, err := fixture.operator.InvokeResource(context.Background(), "prov-missing", "create", nil); err == nil {
			t.Fatal("got nil error")
		}
	})

	t.Run("resource provider missing", func(t *testing.T) {
		resource := &domain.Resource{ID: "res-1", ProviderID: "prov-missing"}
		if _, err := fixture.operator.InvokeResourceForResource(context.Background(), resource, "create", nil); err == nil {
			t.Fatal("got nil error")
		}
	})

	t.Run("plugin missing", func(t *testing.T) {
		fixture.provider.PluginID = "plugin-missing"
		if err := memoryProviderUpdate(t, fixture); err != nil {
			t.Fatalf("update provider: %v", err)
		}
		if _, err := fixture.operator.InvokeResource(context.Background(), "prov-1", "create", nil); err == nil {
			t.Fatal("got nil error")
		}
	})

	t.Run("executor client missing", func(t *testing.T) {
		fixture.provider.PluginID = pluginID
		if err := memoryProviderUpdate(t, fixture); err != nil {
			t.Fatalf("update provider: %v", err)
		}
		if _, err := fixture.operator.InvokeResource(context.Background(), "prov-1", "create", nil); err == nil {
			t.Fatal("got nil error")
		}
	})

	t.Run("invoke failure", func(t *testing.T) {
		fixture.attachExecutor(t, pluginID)
		fixture.executor.err = errors.New("plugin crashed")
		if _, err := fixture.operator.InvokeResource(context.Background(), "prov-1", "create", nil); err == nil {
			t.Fatal("got nil error")
		}
	})
}

func memoryProviderUpdate(t *testing.T, fixture *operatorFixture) error {
	t.Helper()
	return fixture.providers.Update(context.Background(), fixture.provider)
}
