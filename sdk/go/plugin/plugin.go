package plugin

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"
)

type Config struct {
	ID      string
	Name    string
	Version string
	Vendor  string
}

// ContractRef uniquely identifies a contract implementation by kind and
// version. Registration keys use the full reference so a plugin can register
// multiple versions of the same contract without overwriting them.
type ContractRef struct {
	Kind    string
	Version string
}

func (r ContractRef) String() string {
	if r.Version == "" {
		return r.Kind
	}
	return r.Kind + "@" + r.Version
}

// RelationshipRef identifies one side of a relationship contract. The same
// kind can be implemented by both roles, in multiple versions.
type RelationshipRef struct {
	ContractRef
	Role string
}

func (r RelationshipRef) String() string {
	return r.ContractRef.String() + "#" + r.Role
}

type Plugin struct {
	config Config
	mu     sync.RWMutex

	resources     map[ContractRef]*ResourceHandler
	relationships map[RelationshipRef]*RelationshipHandler
	services      map[ContractRef]*ServiceHandler
	events        map[ContractRef]*EventHandler
	workflows     map[ContractRef]*WorkflowHandler

	requires      map[ContractRef]struct{}
	permissions   map[string]struct{}
	publishes     map[ContractRef]struct{}
	configuration map[string]interface{}
	persistence   map[string]interface{}
	compatibility []string
	execution     map[string]interface{}
	endpoints     []map[string]interface{}
	lifecycle     map[string]interface{}
}

type ResourceHandler struct {
	Kind         string
	Version      string
	Ops          map[string]ResourceOperationHandler
	Capabilities map[string]interface{}
}

type ResourceOperationHandler func(ctx context.Context, req *ResourceRequest) (*ResourceResponse, error)

type RelationshipHandler struct {
	Kind    string
	Version string
	Role    string
	Ops     map[string]RelationshipOperationHandler
}

type RelationshipOperationHandler func(ctx context.Context, req *RelationshipRequest) (*RelationshipResponse, error)

// ServiceHandler registers RPC-style service methods (for example billing or
// IAM operations) under a contract reference. Service methods are dispatched
// through the same Invoke protocol as resource operations.
type ServiceHandler struct {
	Kind    string
	Version string
	Ops     map[string]ServiceOperationHandler
}

type ServiceOperationHandler func(ctx context.Context, req *ServiceRequest) (*ServiceResponse, error)

// EventHandler registers a consumer for a versioned event contract.
type EventHandler struct {
	Event   string
	Version string
	Handler EventHandlerFunc
}

type EventHandlerFunc func(ctx context.Context, event *Event) error

// Event is the durable event envelope shared by every plugin consumer.
type Event struct {
	ID            string
	Type          string
	Version       string
	Source        string
	ProjectID     string
	ResourceID    string
	Timestamp     time.Time
	CorrelationID string
	Data          []byte
}

// WorkflowHandler registers compound operation steps (for example Terraform
// apply or stack operations) under a contract reference.
type WorkflowHandler struct {
	Kind    string
	Version string
	Ops     map[string]WorkflowOperationHandler
}

type WorkflowOperationHandler func(ctx context.Context, req *WorkflowRequest) (*WorkflowResponse, error)

type ResourceRequest struct {
	RequestID  string
	ProviderID string
	Operation  string
	Payload    []byte
}

type ResourceResponse struct {
	Success bool
	Result  []byte
	Error   *Error
}

type RelationshipRequest struct {
	RequestID        string
	ProviderID       string
	Operation        string
	SourceResourceID string
	TargetResourceID string
	Payload          []byte
}

type RelationshipResponse struct {
	Success bool
	Result  []byte
	Error   *Error
}

type ServiceRequest struct {
	RequestID  string
	ProviderID string
	Service    string
	Version    string
	Method     string
	Payload    []byte
	Metadata   map[string]string
}

type ServiceResponse struct {
	Success bool
	Result  []byte
	Error   *Error
}

type WorkflowRequest struct {
	RequestID  string
	ProviderID string
	Workflow   string
	Version    string
	Operation  string
	Payload    []byte
	Metadata   map[string]string
}

type WorkflowResponse struct {
	Success bool
	Result  []byte
	Error   *Error
}

type Error struct {
	Code    string
	Message string
}

func New(cfg Config) *Plugin {
	return &Plugin{
		config:        cfg,
		resources:     make(map[ContractRef]*ResourceHandler),
		relationships: make(map[RelationshipRef]*RelationshipHandler),
		services:      make(map[ContractRef]*ServiceHandler),
		events:        make(map[ContractRef]*EventHandler),
		workflows:     make(map[ContractRef]*WorkflowHandler),
		requires:      make(map[ContractRef]struct{}),
		permissions:   make(map[string]struct{}),
		publishes:     make(map[ContractRef]struct{}),
	}
}

func (p *Plugin) Resource(kind, version string) *ResourceBuilder {
	return &ResourceBuilder{
		plugin: p,
		handler: &ResourceHandler{
			Kind:         kind,
			Version:      version,
			Ops:          make(map[string]ResourceOperationHandler),
			Capabilities: make(map[string]interface{}),
		},
	}
}

type ResourceBuilder struct {
	plugin  *Plugin
	handler *ResourceHandler
}

func (rb *ResourceBuilder) Handle(operation string, h ResourceOperationHandler) *ResourceBuilder {
	rb.handler.Ops[operation] = h
	return rb
}

func (rb *ResourceBuilder) AddCapability(name string, value interface{}) *ResourceBuilder {
	rb.handler.Capabilities[name] = value
	return rb
}

// Register stores the resource handler under its full contract reference and
// rejects duplicate registrations instead of silently overwriting them.
func (rb *ResourceBuilder) Register() error {
	if rb.handler.Kind == "" {
		return fmt.Errorf("resource kind is required")
	}
	if rb.handler.Version == "" {
		return fmt.Errorf("resource version is required for %s", rb.handler.Kind)
	}
	if len(rb.handler.Ops) == 0 {
		return fmt.Errorf("resource %s must register at least one operation", ContractRef{Kind: rb.handler.Kind, Version: rb.handler.Version})
	}
	rb.plugin.mu.Lock()
	defer rb.plugin.mu.Unlock()
	ref := ContractRef{Kind: rb.handler.Kind, Version: rb.handler.Version}
	if _, exists := rb.plugin.resources[ref]; exists {
		return fmt.Errorf("duplicate resource registration for %s", ref)
	}
	rb.plugin.resources[ref] = rb.handler
	return nil
}

// Relationship registers relationship handlers for kind and role, defaulting
// to contract version v1. Use RelationshipBuilder.Version to register another
// contract version of the same kind and role.
func (p *Plugin) Relationship(kind, role string) *RelationshipBuilder {
	return &RelationshipBuilder{
		plugin: p,
		handler: &RelationshipHandler{
			Kind:    kind,
			Version: "v1",
			Role:    role,
			Ops:     make(map[string]RelationshipOperationHandler),
		},
	}
}

type RelationshipBuilder struct {
	plugin  *Plugin
	handler *RelationshipHandler
}

func (rb *RelationshipBuilder) Handle(operation string, h RelationshipOperationHandler) *RelationshipBuilder {
	rb.handler.Ops[operation] = h
	return rb
}

// Version selects the contract version implemented by this relationship.
func (rb *RelationshipBuilder) Version(version string) *RelationshipBuilder {
	rb.handler.Version = version
	return rb
}

// Register stores the relationship handler under kind, version and role and
// rejects duplicate registrations instead of silently overwriting them. Both
// sides of the same relationship kind can be registered by one plugin.
func (rb *RelationshipBuilder) Register() error {
	if rb.handler.Kind == "" {
		return fmt.Errorf("relationship kind is required")
	}
	if rb.handler.Version == "" {
		return fmt.Errorf("relationship version is required for %s", rb.handler.Kind)
	}
	if rb.handler.Role == "" {
		return fmt.Errorf("relationship role is required for %s", rb.handler.Kind)
	}
	if len(rb.handler.Ops) == 0 {
		return fmt.Errorf("relationship %s must register at least one operation", RelationshipRef{
			ContractRef: ContractRef{Kind: rb.handler.Kind, Version: rb.handler.Version},
			Role:        rb.handler.Role,
		})
	}
	rb.plugin.mu.Lock()
	defer rb.plugin.mu.Unlock()
	ref := RelationshipRef{
		ContractRef: ContractRef{Kind: rb.handler.Kind, Version: rb.handler.Version},
		Role:        rb.handler.Role,
	}
	if _, exists := rb.plugin.relationships[ref]; exists {
		return fmt.Errorf("duplicate relationship registration for %s", ref)
	}
	rb.plugin.relationships[ref] = rb.handler
	return nil
}

// Service registers RPC-style service methods under a contract reference.
func (p *Plugin) Service(kind, version string) *ServiceBuilder {
	return &ServiceBuilder{
		plugin: p,
		handler: &ServiceHandler{
			Kind:    kind,
			Version: version,
			Ops:     make(map[string]ServiceOperationHandler),
		},
	}
}

type ServiceBuilder struct {
	plugin  *Plugin
	handler *ServiceHandler
}

func (sb *ServiceBuilder) Handle(method string, h ServiceOperationHandler) *ServiceBuilder {
	sb.handler.Ops[method] = h
	return sb
}

// Register stores the service handler under its full contract reference and
// rejects duplicate registrations instead of silently overwriting them.
func (sb *ServiceBuilder) Register() error {
	if sb.handler.Kind == "" {
		return fmt.Errorf("service kind is required")
	}
	if sb.handler.Version == "" {
		return fmt.Errorf("service version is required for %s", sb.handler.Kind)
	}
	if len(sb.handler.Ops) == 0 {
		return fmt.Errorf("service %s must register at least one method", ContractRef{Kind: sb.handler.Kind, Version: sb.handler.Version})
	}
	sb.plugin.mu.Lock()
	defer sb.plugin.mu.Unlock()
	ref := ContractRef{Kind: sb.handler.Kind, Version: sb.handler.Version}
	if _, exists := sb.plugin.services[ref]; exists {
		return fmt.Errorf("duplicate service registration for %s", ref)
	}
	sb.plugin.services[ref] = sb.handler
	return nil
}

// Event registers a consumer for a versioned event contract. The registration
// also declares the event as a subscription in the plugin manifest.
func (p *Plugin) Event(event, version string) *EventBuilder {
	return &EventBuilder{
		plugin: p,
		handler: &EventHandler{
			Event:   event,
			Version: version,
		},
	}
}

type EventBuilder struct {
	plugin  *Plugin
	handler *EventHandler
}

func (eb *EventBuilder) Handle(h EventHandlerFunc) *EventBuilder {
	eb.handler.Handler = h
	return eb
}

// Register stores the event consumer under its full contract reference and
// rejects duplicate registrations instead of silently overwriting them.
func (eb *EventBuilder) Register() error {
	if eb.handler.Event == "" {
		return fmt.Errorf("event kind is required")
	}
	if eb.handler.Version == "" {
		return fmt.Errorf("event version is required for %s", eb.handler.Event)
	}
	if eb.handler.Handler == nil {
		return fmt.Errorf("event %s@%s must register a handler", eb.handler.Event, eb.handler.Version)
	}
	eb.plugin.mu.Lock()
	defer eb.plugin.mu.Unlock()
	ref := ContractRef{Kind: eb.handler.Event, Version: eb.handler.Version}
	if _, exists := eb.plugin.events[ref]; exists {
		return fmt.Errorf("duplicate event registration for %s", ref)
	}
	eb.plugin.events[ref] = eb.handler
	return nil
}

// Workflow registers compound operation steps under a contract reference.
func (p *Plugin) Workflow(kind, version string) *WorkflowBuilder {
	return &WorkflowBuilder{
		plugin: p,
		handler: &WorkflowHandler{
			Kind:    kind,
			Version: version,
			Ops:     make(map[string]WorkflowOperationHandler),
		},
	}
}

type WorkflowBuilder struct {
	plugin  *Plugin
	handler *WorkflowHandler
}

func (wb *WorkflowBuilder) Handle(operation string, h WorkflowOperationHandler) *WorkflowBuilder {
	wb.handler.Ops[operation] = h
	return wb
}

// Register stores the workflow handler under its full contract reference and
// rejects duplicate registrations instead of silently overwriting them.
func (wb *WorkflowBuilder) Register() error {
	if wb.handler.Kind == "" {
		return fmt.Errorf("workflow kind is required")
	}
	if wb.handler.Version == "" {
		return fmt.Errorf("workflow version is required for %s", wb.handler.Kind)
	}
	if len(wb.handler.Ops) == 0 {
		return fmt.Errorf("workflow %s must register at least one operation", ContractRef{Kind: wb.handler.Kind, Version: wb.handler.Version})
	}
	wb.plugin.mu.Lock()
	defer wb.plugin.mu.Unlock()
	ref := ContractRef{Kind: wb.handler.Kind, Version: wb.handler.Version}
	if _, exists := wb.plugin.workflows[ref]; exists {
		return fmt.Errorf("duplicate workflow registration for %s", ref)
	}
	wb.plugin.workflows[ref] = wb.handler
	return nil
}

// Requires declares a contract the plugin needs from another plugin.
func (p *Plugin) Requires(kind, version string) *Plugin {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requires[ContractRef{Kind: kind, Version: version}] = struct{}{}
	return p
}

// Permission declares a permission the plugin needs from the runtime.
func (p *Plugin) Permission(permissions ...string) *Plugin {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, permission := range permissions {
		p.permissions[permission] = struct{}{}
	}
	return p
}

// Publishes declares an event the plugin emits to the event bus.
func (p *Plugin) Publishes(event, version string) *Plugin {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.publishes[ContractRef{Kind: event, Version: version}] = struct{}{}
	return p
}

// Configuration declares the schema used to validate plugin configuration.
func (p *Plugin) Configuration(schema map[string]interface{}) *Plugin {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.configuration = schema
	return p
}

// Persistence declares the storage needs of the plugin (for example
// {"mode": "managed", "namespace": "billing"}).
func (p *Plugin) Persistence(fields map[string]interface{}) *Plugin {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.persistence = fields
	return p
}

// Compatibility declares the runtime versions the plugin supports.
func (p *Plugin) Compatibility(runtimes ...string) *Plugin {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.compatibility = append([]string{}, runtimes...)
	return p
}

// Execution declares execution restrictions and requirements of the plugin.
func (p *Plugin) Execution(rules map[string]interface{}) *Plugin {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.execution = rules
	return p
}

// Endpoint declares an interface exposed by the plugin (HTTP, gRPC or data
// plane).
func (p *Plugin) Endpoint(fields map[string]interface{}) *Plugin {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.endpoints = append(p.endpoints, fields)
	return p
}

// Lifecycle declares initialization, upgrade and shutdown hooks.
func (p *Plugin) Lifecycle(hooks map[string]interface{}) *Plugin {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lifecycle = hooks
	return p
}

// resolveVersion picks the contract version for a lookup. An explicit version
// must match exactly. An empty version keeps the legacy behaviour: a single
// registered version wins, otherwise v1 is preferred.
func resolveVersion(kind string, requested string, versions []string) (string, error) {
	if requested != "" {
		for _, v := range versions {
			if v == requested {
				return requested, nil
			}
		}
		return "", fmt.Errorf("no handler registered for %s version %s", kind, requested)
	}
	if len(versions) == 1 {
		return versions[0], nil
	}
	for _, v := range versions {
		if v == "v1" {
			return v, nil
		}
	}
	if len(versions) == 0 {
		return "", fmt.Errorf("no handler registered for %s", kind)
	}
	return "", fmt.Errorf("ambiguous version for %s: specify a version (registered: %v)", kind, versions)
}

func sortedStrings(set map[string]struct{}) []string {
	result := make([]string, 0, len(set))
	for value := range set {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

// GetResourceHandler returns the resource handler for kind. When version is
// empty the lookup falls back to the only registered version, preferring v1.
func (p *Plugin) GetResourceHandler(kind, version string) (*ResourceHandler, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	versions := make([]string, 0, 2)
	for ref := range p.resources {
		if ref.Kind == kind {
			versions = append(versions, ref.Version)
		}
	}
	resolved, err := resolveVersion(kind, version, versions)
	if err != nil {
		return nil, err
	}
	return p.resources[ContractRef{Kind: kind, Version: resolved}], nil
}

// GetRelationshipHandler returns the relationship handler for kind, version
// and role. When version is empty the lookup falls back to the only
// registered version for that kind and role, preferring v1.
func (p *Plugin) GetRelationshipHandler(kind, version, role string) (*RelationshipHandler, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	versions := make([]string, 0, 2)
	for ref := range p.relationships {
		if ref.Kind == kind && ref.Role == role {
			versions = append(versions, ref.Version)
		}
	}
	resolved, err := resolveVersion(kind+"/"+role, version, versions)
	if err != nil {
		return nil, err
	}
	return p.relationships[RelationshipRef{
		ContractRef: ContractRef{Kind: kind, Version: resolved},
		Role:        role,
	}], nil
}

// GetServiceHandler returns the service handler for kind. When version is
// empty the lookup falls back to the only registered version, preferring v1.
func (p *Plugin) GetServiceHandler(kind, version string) (*ServiceHandler, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	versions := make([]string, 0, 2)
	for ref := range p.services {
		if ref.Kind == kind {
			versions = append(versions, ref.Version)
		}
	}
	resolved, err := resolveVersion(kind, version, versions)
	if err != nil {
		return nil, err
	}
	return p.services[ContractRef{Kind: kind, Version: resolved}], nil
}

// GetEventHandler returns the event consumer for kind. When version is empty
// the lookup falls back to the only registered version, preferring v1.
func (p *Plugin) GetEventHandler(kind, version string) (*EventHandler, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	versions := make([]string, 0, 2)
	for ref := range p.events {
		if ref.Kind == kind {
			versions = append(versions, ref.Version)
		}
	}
	resolved, err := resolveVersion(kind, version, versions)
	if err != nil {
		return nil, err
	}
	return p.events[ContractRef{Kind: kind, Version: resolved}], nil
}

// GetWorkflowHandler returns the workflow handler for kind. When version is
// empty the lookup falls back to the only registered version, preferring v1.
func (p *Plugin) GetWorkflowHandler(kind, version string) (*WorkflowHandler, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	versions := make([]string, 0, 2)
	for ref := range p.workflows {
		if ref.Kind == kind {
			versions = append(versions, ref.Version)
		}
	}
	resolved, err := resolveVersion(kind, version, versions)
	if err != nil {
		return nil, err
	}
	return p.workflows[ContractRef{Kind: kind, Version: resolved}], nil
}

// HasRelationship reports whether any relationship side is registered for
// kind, optionally restricted to a contract version. It is used to tell a
// role mismatch apart from an unsupported contract.
func (p *Plugin) HasRelationship(kind, version string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	for ref := range p.relationships {
		if ref.Kind != kind {
			continue
		}
		if version == "" || ref.Version == version {
			return true
		}
	}
	return false
}

func (p *Plugin) GetConfig() Config {
	return p.config
}

func (p *Plugin) ListResources() []*ResourceHandler {
	p.mu.RLock()
	defer p.mu.RUnlock()
	result := make([]*ResourceHandler, 0, len(p.resources))
	for _, h := range p.resources {
		result = append(result, h)
	}
	return result
}

func (p *Plugin) ListRelationships() []*RelationshipHandler {
	p.mu.RLock()
	defer p.mu.RUnlock()
	result := make([]*RelationshipHandler, 0, len(p.relationships))
	for _, h := range p.relationships {
		result = append(result, h)
	}
	return result
}

func (p *Plugin) ListServices() []*ServiceHandler {
	p.mu.RLock()
	defer p.mu.RUnlock()
	result := make([]*ServiceHandler, 0, len(p.services))
	for _, h := range p.services {
		result = append(result, h)
	}
	return result
}

func (p *Plugin) ListEvents() []*EventHandler {
	p.mu.RLock()
	defer p.mu.RUnlock()
	result := make([]*EventHandler, 0, len(p.events))
	for _, h := range p.events {
		result = append(result, h)
	}
	return result
}

func (p *Plugin) ListWorkflows() []*WorkflowHandler {
	p.mu.RLock()
	defer p.mu.RUnlock()
	result := make([]*WorkflowHandler, 0, len(p.workflows))
	for _, h := range p.workflows {
		result = append(result, h)
	}
	return result
}

// Manifest returns a deterministic, machine-readable description of the
// plugin and all handlers registered with it. It is safe to call while the
// plugin is serving requests.
func (p *Plugin) Manifest() map[string]interface{} {
	p.mu.RLock()
	defer p.mu.RUnlock()

	manifest := NewManifest(p.config)

	resourceKeys := make([]ContractRef, 0, len(p.resources))
	for ref := range p.resources {
		resourceKeys = append(resourceKeys, ref)
	}
	sort.Slice(resourceKeys, func(i, j int) bool {
		if resourceKeys[i].Kind != resourceKeys[j].Kind {
			return resourceKeys[i].Kind < resourceKeys[j].Kind
		}
		return resourceKeys[i].Version < resourceKeys[j].Version
	})
	for _, ref := range resourceKeys {
		h := p.resources[ref]
		ops := sortedOperationNames(h.Ops)
		capabilities := make(map[string]interface{}, len(h.Capabilities))
		for name, value := range h.Capabilities {
			capabilities[name] = value
		}
		manifest.AddResource(h.Kind, h.Version, ops, capabilities)
	}

	relationshipKeys := make([]RelationshipRef, 0, len(p.relationships))
	for ref := range p.relationships {
		relationshipKeys = append(relationshipKeys, ref)
	}
	sort.Slice(relationshipKeys, func(i, j int) bool {
		if relationshipKeys[i].Kind != relationshipKeys[j].Kind {
			return relationshipKeys[i].Kind < relationshipKeys[j].Kind
		}
		if relationshipKeys[i].Version != relationshipKeys[j].Version {
			return relationshipKeys[i].Version < relationshipKeys[j].Version
		}
		return relationshipKeys[i].Role < relationshipKeys[j].Role
	})
	for _, ref := range relationshipKeys {
		h := p.relationships[ref]
		manifest.AddRelationship(h.Kind, h.Version, h.Role, sortedOperationNames(h.Ops))
	}

	serviceKeys := make([]ContractRef, 0, len(p.services))
	for ref := range p.services {
		serviceKeys = append(serviceKeys, ref)
	}
	sort.Slice(serviceKeys, func(i, j int) bool {
		if serviceKeys[i].Kind != serviceKeys[j].Kind {
			return serviceKeys[i].Kind < serviceKeys[j].Kind
		}
		return serviceKeys[i].Version < serviceKeys[j].Version
	})
	for _, ref := range serviceKeys {
		h := p.services[ref]
		manifest.AddService(h.Kind, h.Version, sortedOperationNames(h.Ops))
	}

	eventKeys := make([]ContractRef, 0, len(p.events))
	for ref := range p.events {
		eventKeys = append(eventKeys, ref)
	}
	sort.Slice(eventKeys, func(i, j int) bool {
		if eventKeys[i].Kind != eventKeys[j].Kind {
			return eventKeys[i].Kind < eventKeys[j].Kind
		}
		return eventKeys[i].Version < eventKeys[j].Version
	})
	for _, ref := range eventKeys {
		manifest.AddSubscription(ref.Kind, ref.Version)
	}

	workflowKeys := make([]ContractRef, 0, len(p.workflows))
	for ref := range p.workflows {
		workflowKeys = append(workflowKeys, ref)
	}
	sort.Slice(workflowKeys, func(i, j int) bool {
		if workflowKeys[i].Kind != workflowKeys[j].Kind {
			return workflowKeys[i].Kind < workflowKeys[j].Kind
		}
		return workflowKeys[i].Version < workflowKeys[j].Version
	})
	for _, ref := range workflowKeys {
		h := p.workflows[ref]
		manifest.AddWorkflow(h.Kind, h.Version, sortedOperationNames(h.Ops))
	}

	for _, ref := range sortedContractRefs(p.requires) {
		manifest.AddRequire(ref.Kind, ref.Version)
	}
	for _, permission := range sortedStrings(p.permissions) {
		manifest.AddPermission(permission)
	}
	for _, ref := range sortedContractRefs(p.publishes) {
		manifest.AddPublish(ref.Kind, ref.Version)
	}
	if p.configuration != nil {
		manifest.SetConfiguration(p.configuration)
	}
	if p.persistence != nil {
		manifest.SetPersistence(p.persistence)
	}
	if len(p.compatibility) > 0 {
		compatibility := append([]string{}, p.compatibility...)
		sort.Strings(compatibility)
		manifest.SetCompatibility(compatibility)
	}
	if p.execution != nil {
		manifest.SetExecution(p.execution)
	}
	for _, endpoint := range p.endpoints {
		manifest.AddEndpoint(endpoint)
	}
	if p.lifecycle != nil {
		manifest.SetLifecycle(p.lifecycle)
	}

	return manifest.Build()
}

func sortedOperationNames[T any](ops map[string]T) []string {
	result := make([]string, 0, len(ops))
	for name := range ops {
		result = append(result, name)
	}
	sort.Strings(result)
	return result
}

func sortedContractRefs(set map[ContractRef]struct{}) []ContractRef {
	result := make([]ContractRef, 0, len(set))
	for ref := range set {
		result = append(result, ref)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Kind != result[j].Kind {
			return result[i].Kind < result[j].Kind
		}
		return result[i].Version < result[j].Version
	})
	return result
}
