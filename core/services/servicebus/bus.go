// Package servicebus implements the logical Orion service bus: contract
// discovery over the plugin registry, caller authorization between plugins,
// unmet-dependency detection and deterministic, health-aware invocation.
package servicebus

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	registry "github.com/horizon/orion/core/services/plugin_registry"
)

// callerMetadataKey carries the invoking plugin ID to every provider.
const callerMetadataKey = "orion-caller-plugin"

// Bus routes contract invocations through the plugin registry.
type Bus struct {
	registry *registry.PluginRegistry
	now      func() time.Time
}

// Caller identifies the plugin issuing an Invoke. An empty PluginID means the
// invocation comes from the core itself and is always trusted.
type Caller struct {
	PluginID string
}

// New builds a Bus on top of reg.
func New(reg *registry.PluginRegistry) *Bus {
	return &Bus{registry: reg, now: time.Now}
}

// splitContractKey splits a "kind@version" index key. Kinds never contain "@"
// (validated at Register), so the first separator is authoritative.
func splitContractKey(key string) (kind, version string) {
	if i := strings.IndexByte(key, '@'); i >= 0 {
		return key[:i], key[i+1:]
	}
	return key, ""
}

func contractLabel(kind, version string) string {
	if version == "" {
		return kind + "@*"
	}
	return kind + "@" + version
}

// Resolve lists the plugin IDs providing kind@version, sorted by PluginID for
// deterministic selection. An empty version matches any version of kind.
// Returns ErrNoImplementation when nobody provides the contract and
// ErrInvalidContract when kind is empty.
func (b *Bus) Resolve(ctx context.Context, kind, version string) ([]string, error) {
	if kind == "" {
		return nil, fmt.Errorf("%w: contract kind is required", ErrInvalidContract)
	}
	index := b.registry.Provides()
	seen := make(map[string]bool)
	providers := make([]string, 0)
	for key, ids := range index {
		keyKind, keyVersion := splitContractKey(key)
		if keyKind != kind {
			continue
		}
		if version != "" && keyVersion != version {
			continue
		}
		for _, id := range ids {
			if seen[id] {
				continue
			}
			seen[id] = true
			providers = append(providers, id)
		}
	}
	if len(providers) == 0 {
		return nil, fmt.Errorf("%w: no plugin provides %s", ErrNoImplementation, contractLabel(kind, version))
	}
	sort.Strings(providers)
	return providers, nil
}

// authorize enforces the inter-plugin authorization rule: the core (empty
// caller) is trusted; a caller providing the contract itself may invoke it;
// otherwise the caller's manifest must declare the contract in requires or
// hold the "services.invoke" permission.
func (b *Bus) authorize(ctx context.Context, caller Caller, providers []string, kind, version string) error {
	if caller.PluginID == "" {
		return nil
	}
	for _, id := range providers {
		if id == caller.PluginID {
			return nil
		}
	}
	plugin, err := b.registry.GetPlugin(ctx, caller.PluginID)
	if err != nil || plugin == nil || plugin.Manifest == nil {
		return fmt.Errorf("%w: unknown caller %q", ErrUnauthorized, caller.PluginID)
	}
	for _, requirement := range plugin.Manifest.Requires {
		if requirement.Kind != kind {
			continue
		}
		if version == "" || requirement.Version == version {
			return nil
		}
	}
	for _, permission := range plugin.Manifest.Permissions {
		if permission == "services.invoke" {
			return nil
		}
	}
	return fmt.Errorf("%w: plugin %q may not invoke %s", ErrUnauthorized, caller.PluginID, contractLabel(kind, version))
}

// Invoke resolves, authorizes, checks dependencies, picks a healthy provider
// and forwards the call to it.
func (b *Bus) Invoke(ctx context.Context, caller Caller, kind, version, method string, payload json.RawMessage, metadata map[string]string) (*registry.InvokeResponse, error) {
	if kind == "" || method == "" {
		return nil, fmt.Errorf("%w: kind and method are required", ErrInvalidContract)
	}

	// a) discovery
	providers, err := b.Resolve(ctx, kind, version)
	if err != nil {
		return nil, err
	}

	// b) authorization
	if err := b.authorize(ctx, caller, providers, kind, version); err != nil {
		return nil, err
	}

	// c) unmet dependency: the caller declares a requirement on this kind
	// that nobody satisfies. Resolve already proved kind@version exists, so
	// the unmet requirement can only be a different declared version of the
	// same kind; refuse instead of routing around a broken dependency.
	if caller.PluginID != "" {
		for _, key := range b.registry.UnmetDependencies(caller.PluginID) {
			if requiredKind, _ := splitContractKey(key); requiredKind == kind {
				return nil, fmt.Errorf("%w: caller %q requires %s but no plugin provides it", ErrUnmetDependency, caller.PluginID, key)
			}
		}
	}

	// d) deterministic selection: first sorted provider with a fresh heartbeat
	now := b.now()
	var target *registry.RegisteredPlugin
	for _, id := range providers {
		plugin, getErr := b.registry.GetPlugin(ctx, id)
		if getErr != nil || plugin == nil {
			continue
		}
		if IsHealthy(plugin, now) {
			target = plugin
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("%w: all implementations of %s are unavailable", ErrNoImplementation, contractLabel(kind, version))
	}
	if target.Client == nil {
		return nil, fmt.Errorf("%w: implementation %q of %s has no executor client", ErrNoImplementation, target.PluginID, contractLabel(kind, version))
	}

	// e) forward the call
	callMetadata := make(map[string]string, len(metadata)+1)
	for key, value := range metadata {
		callMetadata[key] = value
	}
	callMetadata[callerMetadataKey] = caller.PluginID

	return target.Client.Invoke(ctx, &registry.InvokeRequest{
		Kind:       kind,
		Version:    version,
		ProviderID: "",
		Operation:  method,
		Input:      payload,
		Metadata:   callMetadata,
	})
}
