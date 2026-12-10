package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/horizon/orion/core/domain"
	"github.com/horizon/orion/core/ports"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/structpb"

	v1 "github.com/horizon/orion/sdk/go/proto/plugin/v1"
)

type PluginRegistry struct {
	mu           sync.RWMutex
	plugins      map[string]*RegisteredPlugin
	providerRepo ports.ProviderRepository
}

// Health states recorded by the registry. UNKNOWN is the Register-time state
// before any health check has run.
const (
	HealthUnknown   = "UNKNOWN"
	HealthHealthy   = "HEALTHY"
	HealthUnhealthy = "UNHEALTHY"
)

type RegisteredPlugin struct {
	PluginID      string
	Name          string
	Version       string
	Vendor        string
	Manifest      *domain.PluginManifest
	Conn          *grpc.ClientConn
	Client        PluginExecutorClient
	RegisteredAt  time.Time
	LastHeartbeat time.Time
	// Endpoint is the address the plugin registered with (the same value used
	// to dial Conn). It is immutable after Register.
	Endpoint string
	// HealthState is one of HealthUnknown, HealthHealthy or HealthUnhealthy.
	HealthState string
	// LastHealthCheck is when HealthState/HealthMessage were last recorded;
	// it stays zero until the first health check runs.
	LastHealthCheck time.Time
	// HealthMessage carries the detail message of the last health check.
	HealthMessage string
	// NormalizedRequires holds the manifest requires as sorted, deduplicated
	// "kind@version" keys.
	NormalizedRequires []string
	// UnmetRequires is a Register-time snapshot of NormalizedRequires entries
	// that no registered plugin (including this one) provided at that moment.
	// It may be stale as plugins register later; use UnmetDependencies for a
	// live recomputation.
	UnmetRequires []string
}

type PluginExecutorClient interface {
	Invoke(ctx context.Context, req *InvokeRequest) (*InvokeResponse, error)
	HealthCheck(ctx context.Context, req *HealthCheckRequest) (*HealthCheckResponse, error)
}

type InvokeRequest struct {
	Kind       string
	Version    string
	ProviderID string
	Operation  string
	Input      json.RawMessage
	Metadata   map[string]string
}

type InvokeResponse struct {
	Success bool
	Output  json.RawMessage
	Error   *OrionError
}

type HealthCheckRequest struct{}
type HealthCheckResponse struct {
	Status  string
	Details map[string]string
}

type OrionError struct {
	Code    string
	Message string
	Details map[string]string
}

func NewPluginRegistry(providerRepo ports.ProviderRepository) *PluginRegistry {
	return &PluginRegistry{
		plugins:      make(map[string]*RegisteredPlugin),
		providerRepo: providerRepo,
	}
}

// Kind format rules, mirrored locally from contracts/registry so the core
// module never imports the contracts module.
var (
	kindNamespacePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	kindNamePattern      = regexp.MustCompile(`^[a-z][a-z0-9]*(\.[a-z][a-z0-9]*)*$`)
)

// validContractKind reports whether kind has the form namespace/name with a
// reverse-DNS namespace (at least one dot) and a lowercase dotted name.
func validContractKind(kind string) bool {
	separator := strings.Index(kind, "/")
	if separator <= 0 || separator == len(kind)-1 {
		return false
	}
	if strings.Index(kind[separator+1:], "/") >= 0 {
		return false
	}
	return kindNamespacePattern.MatchString(kind[:separator]) && kindNamePattern.MatchString(kind[separator+1:])
}

// contractKey normalizes a contract as "kind@version".
func contractKey(kind, version string) string {
	return kind + "@" + version
}

// normalizeRequires returns manifest requires as sorted, deduplicated
// "kind@version" keys.
func normalizeRequires(requires []domain.ContractDeclaration) []string {
	if len(requires) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(requires))
	keys := make([]string, 0, len(requires))
	for _, req := range requires {
		if req.Kind == "" || req.Version == "" {
			continue
		}
		key := contractKey(req.Kind, req.Version)
		if seen[key] {
			continue
		}
		seen[key] = true
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func (r *PluginRegistry) Register(ctx context.Context, name, version, vendor string, manifest *domain.PluginManifest, endpoint string) (string, error) {
	if manifest == nil {
		return "", fmt.Errorf("plugin manifest is required")
	}
	if name == "" || version == "" || endpoint == "" {
		return "", fmt.Errorf("plugin name, version and endpoint are required")
	}
	for _, resource := range manifest.Implements {
		if resource.Kind == "" || resource.Version == "" {
			return "", fmt.Errorf("plugin manifest contains an invalid resource declaration")
		}
		if !validContractKind(resource.Kind) {
			return "", fmt.Errorf("plugin manifest contains an invalid resource kind %q", resource.Kind)
		}
	}
	for _, relationship := range manifest.ImplementsRelationships {
		if relationship.Kind == "" || relationship.Version == "" {
			return "", fmt.Errorf("plugin manifest contains an invalid relationship declaration")
		}
		if !validContractKind(relationship.Kind) {
			return "", fmt.Errorf("plugin manifest contains an invalid relationship kind %q", relationship.Kind)
		}
	}
	for _, service := range manifest.ImplementsServices {
		if service.Kind == "" || service.Version == "" || len(service.Methods) == 0 {
			return "", fmt.Errorf("plugin manifest contains an invalid service declaration: kind, version and methods are required")
		}
		if !validContractKind(service.Kind) {
			return "", fmt.Errorf("plugin manifest contains an invalid service kind %q", service.Kind)
		}
	}
	for _, workflow := range manifest.ImplementsWorkflows {
		if workflow.Kind == "" || workflow.Version == "" {
			return "", fmt.Errorf("plugin manifest contains an invalid workflow declaration")
		}
		if !validContractKind(workflow.Kind) {
			return "", fmt.Errorf("plugin manifest contains an invalid workflow kind %q", workflow.Kind)
		}
	}
	for _, subscription := range manifest.Subscriptions {
		if subscription.Event == "" || subscription.Version == "" {
			return "", fmt.Errorf("plugin manifest contains an invalid subscription declaration: event and version are required")
		}
	}
	for _, publication := range manifest.Publishes {
		if publication.Event == "" || publication.Version == "" {
			return "", fmt.Errorf("plugin manifest contains an invalid publication declaration: event and version are required")
		}
	}
	for _, requirement := range manifest.Requires {
		if requirement.Kind == "" || requirement.Version == "" {
			return "", fmt.Errorf("plugin manifest contains an invalid requirement declaration: kind and version are required")
		}
		if !validContractKind(requirement.Kind) {
			return "", fmt.Errorf("plugin manifest contains an invalid requirement kind %q", requirement.Kind)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	pluginID := uuid.New().String()

	conn, err := grpc.NewClient(endpoint, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return "", fmt.Errorf("failed to connect to plugin: %w", err)
	}

	plugin := &RegisteredPlugin{
		PluginID:      pluginID,
		Name:          name,
		Version:       version,
		Vendor:        vendor,
		Manifest:      manifest,
		Conn:          conn,
		Client:        &grpcClient{client: v1.NewPluginExecutorClient(conn)},
		RegisteredAt:  time.Now(),
		LastHeartbeat: time.Now(),
		Endpoint:      endpoint,
		HealthState:   HealthUnknown,
	}
	r.plugins[pluginID] = plugin

	// Snapshot the normalized requires and mark those nobody provides yet
	// (the plugin's own provides count, so self-satisfied requirements are
	// not unmet).
	plugin.NormalizedRequires = normalizeRequires(manifest.Requires)
	provided := r.providesLocked()
	for _, key := range plugin.NormalizedRequires {
		if _, ok := provided[key]; !ok {
			plugin.UnmetRequires = append(plugin.UnmetRequires, key)
		}
	}

	return pluginID, nil
}

type grpcClient struct{ client v1.PluginExecutorClient }

func (c *grpcClient) Invoke(ctx context.Context, req *InvokeRequest) (*InvokeResponse, error) {
	payload := &structpb.Struct{Fields: map[string]*structpb.Value{}}
	if len(req.Input) > 0 {
		var object map[string]interface{}
		if err := json.Unmarshal(req.Input, &object); err != nil {
			return nil, fmt.Errorf("invalid plugin input: %w", err)
		}
		payload, _ = structpb.NewStruct(object)
	}
	resp, err := c.client.Invoke(ctx, &v1.InvokeRequest{
		ProviderId: req.ProviderID, Resource: req.Kind, ResourceVersion: req.Version,
		Operation: req.Operation, Payload: payload, Metadata: req.Metadata,
	})
	if err != nil {
		return nil, err
	}
	output, _ := json.Marshal(map[string]interface{}{})
	if resp.Result != nil {
		output, _ = json.Marshal(resp.Result.AsMap())
	}
	var pluginErr *OrionError
	if resp.Error != nil {
		pluginErr = &OrionError{Code: resp.Error.Code, Message: resp.Error.Message}
	}
	return &InvokeResponse{Success: resp.Success, Output: output, Error: pluginErr}, nil
}

func (c *grpcClient) HealthCheck(ctx context.Context, req *HealthCheckRequest) (*HealthCheckResponse, error) {
	resp, err := c.client.HealthCheck(ctx, &v1.HealthCheckRequest{})
	if err != nil {
		return nil, err
	}
	state := "UNHEALTHY"
	if resp.Healthy {
		state = "HEALTHY"
	}
	return &HealthCheckResponse{Status: state, Details: map[string]string{"message": resp.Message}}, nil
}

func (r *PluginRegistry) Unregister(ctx context.Context, pluginID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	p, ok := r.plugins[pluginID]
	if !ok {
		return fmt.Errorf("plugin not found: %s", pluginID)
	}
	p.Conn.Close()
	delete(r.plugins, pluginID)
	return nil
}

func (r *PluginRegistry) GetPlugin(ctx context.Context, pluginID string) (*RegisteredPlugin, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	p, ok := r.plugins[pluginID]
	if !ok {
		return nil, fmt.Errorf("plugin not found: %s", pluginID)
	}
	return p, nil
}

func (r *PluginRegistry) ListPlugins(ctx context.Context) []*RegisteredPlugin {
	r.mu.RLock()
	defer r.mu.RUnlock()

	result := make([]*RegisteredPlugin, 0, len(r.plugins))
	for _, p := range r.plugins {
		result = append(result, p)
	}
	return result
}

func (r *PluginRegistry) UpdateHeartbeat(ctx context.Context, pluginID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	p, ok := r.plugins[pluginID]
	if !ok {
		return fmt.Errorf("plugin not found: %s", pluginID)
	}
	p.LastHeartbeat = time.Now()
	return nil
}

// SetHealth records the health state and message for pluginID and stamps
// LastHealthCheck with the current time. It runs under the registry lock, the
// same lock that guards every other RegisteredPlugin mutation.
func (r *PluginRegistry) SetHealth(pluginID, state, message string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	p, ok := r.plugins[pluginID]
	if !ok {
		return fmt.Errorf("plugin not found: %s", pluginID)
	}
	p.HealthState = state
	p.HealthMessage = message
	p.LastHealthCheck = time.Now()
	return nil
}

// Health returns copies of the recorded health state, detail message and
// timestamp for pluginID (strings and time.Time are values, so no internal
// pointer escapes). It returns an error when the plugin is not registered.
func (r *PluginRegistry) Health(pluginID string) (state string, message string, lastCheck time.Time, err error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	p, ok := r.plugins[pluginID]
	if !ok {
		return "", "", time.Time{}, fmt.Errorf("plugin not found: %s", pluginID)
	}
	return p.HealthState, p.HealthMessage, p.LastHealthCheck, nil
}

// EndpointValue returns the endpoint the plugin registered with, or "" when
// the plugin is not registered.
func (r *PluginRegistry) EndpointValue(pluginID string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	p, ok := r.plugins[pluginID]
	if !ok {
		return ""
	}
	return p.Endpoint
}

// providesLocked builds the kind@version → plugin IDs index. Callers must hold
// r.mu. Implemented contracts come from "implements", "implementsServices" and
// "implementsWorkflows"; "implementsRelationships" is intentionally excluded
// because relationships are not invokable services.
func (r *PluginRegistry) providesLocked() map[string]map[string]struct{} {
	idx := make(map[string]map[string]struct{})
	add := func(kind, version, pluginID string) {
		if kind == "" || version == "" {
			return
		}
		key := contractKey(kind, version)
		ids := idx[key]
		if ids == nil {
			ids = make(map[string]struct{})
			idx[key] = ids
		}
		ids[pluginID] = struct{}{}
	}
	for id, p := range r.plugins {
		if p == nil || p.Manifest == nil {
			continue
		}
		for _, resource := range p.Manifest.Implements {
			add(resource.Kind, resource.Version, id)
		}
		for _, service := range p.Manifest.ImplementsServices {
			add(service.Kind, service.Version, id)
		}
		for _, workflow := range p.Manifest.ImplementsWorkflows {
			add(workflow.Kind, workflow.Version, id)
		}
	}
	return idx
}

// Provides returns an index of every implemented contract as "kind@version" →
// sorted list of plugin IDs providing it.
func (r *PluginRegistry) Provides() map[string][]string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	raw := r.providesLocked()
	out := make(map[string][]string, len(raw))
	for key, idSet := range raw {
		ids := make([]string, 0, len(idSet))
		for id := range idSet {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		out[key] = ids
	}
	return out
}

// UnmetDependencies returns the sorted "kind@version" requires of pluginID
// that no registered plugin (including pluginID itself) provides. It
// recomputes against the live registry, unlike RegisteredPlugin.UnmetRequires.
func (r *PluginRegistry) UnmetDependencies(pluginID string) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	p, ok := r.plugins[pluginID]
	if !ok || p == nil {
		return nil
	}
	requires := p.NormalizedRequires
	if requires == nil && p.Manifest != nil {
		requires = normalizeRequires(p.Manifest.Requires)
	}
	if len(requires) == 0 {
		return nil
	}
	provided := r.providesLocked()
	seen := make(map[string]bool, len(requires))
	unmet := make([]string, 0, len(requires))
	for _, key := range requires {
		if _, ok := provided[key]; ok || seen[key] {
			continue
		}
		seen[key] = true
		unmet = append(unmet, key)
	}
	sort.Strings(unmet)
	return unmet
}
