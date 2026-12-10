// Package kernel wires the Orion v12 microkernel — core services, adapters
// and the plugin service bus — into the orion-api HTTP process.
//
// Two storage backends are supported, selected by ORION_DB_DSN:
//
//   - set:   a pgx pool is opened, the embedded SQL migrations are applied
//     under the "orion" schema and core/adapters/postgres becomes the store;
//   - empty: core/adapters/memory is used, so the API boots with no external
//     dependency (development, tests and demos). Nothing is seeded.
//
// ORION_CONTRACTS_DIR selects the official contract specs directory
// (default "contracts/specs/v1"). A specs directory that cannot be loaded is
// not fatal: the API keeps booting with an empty contract registry and logs a
// warning, because contract discovery must not take the control plane down.
package kernel

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"

	contracts "github.com/horizon/orion/contracts/registry"
	"github.com/horizon/orion/core/adapters/memory"
	pgstore "github.com/horizon/orion/core/adapters/postgres"
	"github.com/horizon/orion/core/domain"
	"github.com/horizon/orion/core/ports"
	"github.com/horizon/orion/core/runtime"
	operationservice "github.com/horizon/orion/core/services/operation"
	coreplugins "github.com/horizon/orion/core/services/plugin_registry"
	resourceservice "github.com/horizon/orion/core/services/resource"
	"github.com/horizon/orion/core/services/servicebus"
	"github.com/horizon/orion/core/services/supervisor"
	"github.com/horizon/orion/libs/go/kit/postgres"
	"github.com/horizon/orion/migrations"
)

// DefaultContractsDir is the official specs directory relative to the
// process working directory when ORION_CONTRACTS_DIR is unset.
const DefaultContractsDir = "contracts/specs/v1"

// Kernel exposes the assembled v12 services to the HTTP adapter.
type Kernel struct {
	// ResourceService is the generic resource CRUD/lifecycle service.
	ResourceService *resourceservice.ResourceService
	// OperationService reads and cancels core operations.
	OperationService *operationservice.OperationService
	// ResourceRuntime schedules generic resource actions.
	ResourceRuntime *runtime.ResourceRuntime
	// ResourceRepo is the raw resource store; the HTTP list endpoint uses it
	// to answer project-agnostic listings (optional exposure beyond the
	// services above).
	ResourceRepo ports.ResourceRepository
	// ProviderRepo stores providers (required before creating resources).
	ProviderRepo ports.ProviderRepository
	// PluginRegistry holds registered plugins and their manifests.
	PluginRegistry *coreplugins.PluginRegistry
	// Bus routes contract invocations to registered plugins.
	Bus *servicebus.Bus
	// ContractRegistry is the official/third-party contract catalog.
	ContractRegistry *contracts.Registry
	// Supervisor performs periodic plugin health checks (report-only).
	Supervisor *supervisor.Supervisor

	// store is non-nil only in PostgreSQL mode.
	store *pgstore.Store
}

// New builds the kernel from the environment (ORION_DB_DSN,
// ORION_CONTRACTS_DIR). It only fails on a real backend error: a missing or
// unloadable contracts directory degrades to an empty registry.
func New(ctx context.Context, logger *slog.Logger) (*Kernel, error) {
	if logger == nil {
		logger = slog.Default()
	}

	k := &Kernel{}

	var resourceRepo ports.ResourceRepository
	var operationRepo ports.OperationRepository
	var providerRepo ports.ProviderRepository

	if dsn := os.Getenv("ORION_DB_DSN"); dsn != "" {
		pool, err := postgres.Connect(ctx, dsn)
		if err != nil {
			return nil, fmt.Errorf("connect to orion database: %w", err)
		}
		if err := postgres.ApplyMigrations(ctx, pool, "orion", migrations.Files, "."); err != nil {
			pool.Close()
			return nil, fmt.Errorf("apply orion migrations: %w", err)
		}
		// core/adapters/postgres owns its own pool (NewStore opens one from
		// the DSN), so the migration pool is released before the store is
		// created.
		pool.Close()

		store, err := pgstore.NewStore(dsn)
		if err != nil {
			return nil, fmt.Errorf("open orion store: %w", err)
		}
		k.store = store
		resourceRepo = store.ResourceRepository()
		operationRepo = store.OperationRepository()
		providerRepo = store.ProviderRepository()
		logger.Info("orion kernel using postgresql store")
	} else {
		resourceRepo = memory.NewResourceRepository()
		operationRepo = memory.NewOperationRepository()
		providerRepo = memory.NewProviderRepository()
		logger.Info("orion kernel using in-memory store", "reason", "ORION_DB_DSN is empty")
	}

	pluginRegistry := coreplugins.NewPluginRegistry(providerRepo)
	operations := operationservice.NewOperationService(operationRepo, resourceRepo)
	resRuntime := runtime.NewResourceRuntime(resourceRepo, newPluginOperator(providerRepo, pluginRegistry), operations)
	resources := resourceservice.NewResourceService(resourceRepo, providerRepo, resRuntime, operations)

	contractRegistry := contracts.New()
	specsDir := os.Getenv("ORION_CONTRACTS_DIR")
	if specsDir == "" {
		specsDir = DefaultContractsDir
	}
	if err := contractRegistry.LoadOfficial(specsDir); err != nil {
		logger.Warn("official contracts not loaded; continuing with an empty contract registry",
			"dir", specsDir, "error", err.Error())
	}

	k.ResourceService = resources
	k.OperationService = operations
	k.ResourceRuntime = resRuntime
	k.ResourceRepo = resourceRepo
	k.ProviderRepo = providerRepo
	k.PluginRegistry = pluginRegistry
	k.Bus = servicebus.New(pluginRegistry)
	k.ContractRegistry = contractRegistry
	k.Supervisor = supervisor.New(pluginRegistry, 0, 0)

	return k, nil
}

// Shutdown releases the backend resources owned by the kernel. It is safe to
// call more than once.
func (k *Kernel) Shutdown(_ context.Context) error {
	if k == nil {
		return nil
	}
	if k.store != nil {
		k.store.Close()
		k.store = nil
	}
	return nil
}

// IsNotFound reports whether err is a "row missing" error from either store
// backend (the memory sentinels or pgx's ErrNoRows), possibly wrapped by the
// services with context such as "provider not found".
func IsNotFound(err error) bool {
	return memory.IsNotFound(err) || isPgMissingRow(err)
}

// ---------------------------------------------------------------------------
// Resource operator
// ---------------------------------------------------------------------------

// pluginOperator adapts the plugin registry to runtime.ResourceOperator so
// ResourceRuntime drives generic resource lifecycle through the registered
// plugin instead of a hard-coded backend. It resolves the provider of the
// resource and forwards the operation to that provider's plugin client.
//
// It implements ResourceAwareOperator so the resource kind/version reach the
// plugin (provider names are configuration labels, never protocol kinds).
type pluginOperator struct {
	providers ports.ProviderRepository
	plugins   *coreplugins.PluginRegistry
}

func newPluginOperator(providers ports.ProviderRepository, plugins *coreplugins.PluginRegistry) *pluginOperator {
	return &pluginOperator{providers: providers, plugins: plugins}
}

// InvokeResource is the provider-only entry point. ResourceRuntime always
// takes the resource-aware path below; this variant exists to satisfy
// runtime.ResourceOperator for callers that only know the provider.
func (o *pluginOperator) InvokeResource(ctx context.Context, providerID, operation string, input json.RawMessage) (*runtime.InvokeResult, error) {
	prov, err := o.providers.Get(ctx, providerID)
	if err != nil {
		return nil, fmt.Errorf("provider not found: %w", err)
	}
	return o.invoke(ctx, prov, "", "", operation, input)
}

// InvokeResourceForResource preserves the resource kind and version.
func (o *pluginOperator) InvokeResourceForResource(ctx context.Context, res *domain.Resource, operation string, input json.RawMessage) (*runtime.InvokeResult, error) {
	prov, err := o.providers.Get(ctx, res.ProviderID)
	if err != nil {
		return nil, fmt.Errorf("provider not found: %w", err)
	}
	return o.invoke(ctx, prov, res.Kind, res.Version, operation, input)
}

func (o *pluginOperator) invoke(ctx context.Context, prov *domain.Provider, kind, version, operation string, input json.RawMessage) (*runtime.InvokeResult, error) {
	plugin, err := o.plugins.GetPlugin(ctx, prov.PluginID)
	if err != nil {
		return nil, fmt.Errorf("plugin not found: %w", err)
	}
	if plugin.Client == nil {
		return nil, fmt.Errorf("plugin %s has no executor client", prov.PluginID)
	}
	resp, err := plugin.Client.Invoke(ctx, &coreplugins.InvokeRequest{
		Kind:       kind,
		Version:    version,
		ProviderID: prov.ProviderID,
		Operation:  operation,
		Input:      input,
	})
	if err != nil {
		return nil, fmt.Errorf("invoke failed: %w", err)
	}
	result := &runtime.InvokeResult{
		Success: resp.Success,
		Output:  resp.Output,
	}
	if resp.Error != nil {
		result.ErrorCode = resp.Error.Code
		result.ErrorMsg = resp.Error.Message
	}
	return result, nil
}
