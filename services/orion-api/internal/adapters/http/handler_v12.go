package httpadapter

// handler_v12.go exposes the generic Orion v12 API: contract/plugin/service
// discovery, generic resources and operations, service-bus invocation and
// synchronous workflow executions. Every route is mounted inside the same
// authenticated, rate-limited group as the pre-v12 routes (see Routes in
// handler.go) and therefore requires the same bearer token.
//
// Error format follows the existing handler: {"error":{"code","message"}}
// through apierror.Write.
//
// Storage is selected by the kernel (services/orion-api/internal/kernel):
// PostgreSQL when ORION_DB_DSN is set, in-memory otherwise.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/horizon/orion/core/domain"
	coreplugins "github.com/horizon/orion/core/services/plugin_registry"
	resourceservice "github.com/horizon/orion/core/services/resource"
	"github.com/horizon/orion/core/services/servicebus"
	"github.com/horizon/orion/libs/go/kit/apierror"
	"github.com/horizon/orion/libs/go/kit/authn"
	"github.com/horizon/orion/libs/go/kit/httpx"
	"github.com/horizon/orion/services/orion-api/internal/kernel"
)

// ---------------------------------------------------------------------------
// Response views
// ---------------------------------------------------------------------------

type contractSummary struct {
	Kind      string `json:"kind"`
	Version   string `json:"version"`
	Type      string `json:"type"`
	PackageID string `json:"packageId"`
}

type contractDetail struct {
	Kind       string                 `json:"kind"`
	Version    string                 `json:"version"`
	Type       string                 `json:"type"`
	PackageID  string                 `json:"packageId"`
	Definition map[string]interface{} `json:"definition"`
}

type pluginHealthView struct {
	State     string     `json:"state"`
	Message   string     `json:"message"`
	LastCheck *time.Time `json:"lastCheck"`
}

type pluginView struct {
	PluginID      string           `json:"pluginId"`
	Name          string           `json:"name"`
	Version       string           `json:"version"`
	Vendor        string           `json:"vendor"`
	Endpoint      string           `json:"endpoint"`
	Health        pluginHealthView `json:"health"`
	UnmetRequires []string         `json:"unmetRequires"`
}

type serviceView struct {
	Kind    string   `json:"kind"`
	Version string   `json:"version"`
	Plugins []string `json:"plugins"`
}

type capabilityView struct {
	Kind         string                 `json:"kind"`
	Version      string                 `json:"version"`
	Capabilities map[string]interface{} `json:"capabilities"`
}

// ---------------------------------------------------------------------------
// Workflow execution store
// ---------------------------------------------------------------------------

// ErrorDetail is the failure detail shared by service invocations and
// workflow executions: {"code","message"}.
type ErrorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func toErrorDetail(e *coreplugins.OrionError) *ErrorDetail {
	if e == nil {
		return nil
	}
	return &ErrorDetail{Code: e.Code, Message: e.Message}
}

// ExecutionRecord is the in-memory record of a workflow execution. The v12
// runtime executes workflows synchronously, so a record is always terminal
// (SUCCEEDED or FAILED) when it is stored. Asynchronous execution is a
// future milestone: cancel therefore always reports COMPLETED.
type ExecutionRecord struct {
	ExecutionID string          `json:"executionId"`
	Kind        string          `json:"kind"`
	Operation   string          `json:"operation"`
	State       string          `json:"state"`
	Result      json.RawMessage `json:"result,omitempty"`
	Error       *ErrorDetail    `json:"error"`
	CreatedAt   time.Time       `json:"createdAt"`
}

// ExecutionStore is the thread-safe in-memory map of workflow executions
// owned by the HTTP adapter.
type ExecutionStore struct {
	mu    sync.RWMutex
	items map[string]*ExecutionRecord
}

// NewExecutionStore returns an empty store.
func NewExecutionStore() *ExecutionStore {
	return &ExecutionStore{items: make(map[string]*ExecutionRecord)}
}

// Put stores a copy of the record under its execution id.
func (s *ExecutionStore) Put(rec *ExecutionRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	clone := *rec
	clone.Result = append(json.RawMessage(nil), rec.Result...)
	s.items[rec.ExecutionID] = &clone
}

// Get returns a copy of the record, or false when unknown.
func (s *ExecutionStore) Get(id string) (*ExecutionRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.items[id]
	if !ok {
		return nil, false
	}
	clone := *rec
	clone.Result = append(json.RawMessage(nil), rec.Result...)
	return &clone, true
}

// newExecutionID mints "exec-<8hex>".
func newExecutionID() string {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("exec-%08x", time.Now().UnixNano()&0xffffffff)
	}
	return "exec-" + hex.EncodeToString(buf[:])
}

// ---------------------------------------------------------------------------
// Route mounting
// ---------------------------------------------------------------------------

// mountV12 registers the generic v12 routes on r. It is only called when the
// handler has a kernel; without one the process serves the pre-v12 API.
func (h *Handler) mountV12(r chi.Router) {
	// Discovery
	r.Get("/v1/contracts", h.handleListContracts)
	r.Get("/v1/contracts/{namespace}/{name}/{version}", h.handleGetContract)

	r.Get("/v1/plugins", h.handleListPlugins)
	r.Post("/v1/plugins", h.handleCreatePlugin)
	r.Get("/v1/plugins/{pluginID}", h.handleGetPlugin)
	r.Delete("/v1/plugins/{pluginID}", h.handleDeletePlugin)

	r.Get("/v1/services", h.handleListServices)
	r.Get("/v1/capabilities", h.handleListCapabilities)

	r.Get("/v1/providers", h.handleListProviders)
	r.Post("/v1/providers", h.handleCreateProvider)
	r.Delete("/v1/providers/{providerID}", h.handleDeleteProvider)

	// Resources and operations
	r.Post("/v1/resources", h.handleCreateResource)
	r.Get("/v1/resources", h.handleListResources)
	r.Get("/v1/resources/{resourceID}", h.handleGetResource)
	r.Patch("/v1/resources/{resourceID}", h.handlePatchResource)
	r.Delete("/v1/resources/{resourceID}", h.handleDeleteResource)
	r.Post("/v1/resources/{resourceID}/actions/{action}", h.handleResourceAction)
	r.Post("/v1/operations/{operationID}/cancel", h.handleCancelOperation)

	// Services and workflows
	r.Post("/v1/services/{namespace}/{name}/{version}/invoke/{method}", h.handleInvokeService)
	r.Post("/v1/workflows/{namespace}/{name}/{version}/executions", h.handleStartWorkflowExecution)
	r.Get("/v1/executions/{executionID}", h.handleGetExecution)
	r.Post("/v1/executions/{executionID}/cancel", h.handleCancelExecution)
}

// ---------------------------------------------------------------------------
// Shared helpers
// ---------------------------------------------------------------------------

func (h *Handler) ensureKernel(w http.ResponseWriter) bool {
	if h.kernel == nil {
		apierror.Write(w, http.StatusServiceUnavailable, "kernel_unavailable", "v12 kernel is not configured")
		return false
	}
	return true
}

// requireActor returns the authenticated actor stored by withAuth.
func requireActor(w http.ResponseWriter, r *http.Request) (authn.Actor, bool) {
	actor, ok := actorFromContext(r.Context())
	if !ok {
		apierror.Write(w, http.StatusUnauthorized, "missing_actor", "missing actor context")
		return authn.Actor{}, false
	}
	return actor, true
}

// tenantFor derives the core tenant from the authenticated actor. The
// identity token carries no separate tenant claim, so the project scope the
// handler already uses for rate limiting and idempotency scoping is the
// tenant boundary; tokens without a project scope fall back to the user id.
func tenantFor(actor authn.Actor) string {
	if actor.Scope.ProjectID != "" {
		return actor.Scope.ProjectID
	}
	return actor.UserID
}

// requestProject returns the project requested by the caller, falling back
// to the project scope of the token.
func requestProject(actor authn.Actor, requested string) string {
	if requested != "" {
		return requested
	}
	return actor.Scope.ProjectID
}

// idempotencyKey validates the optional Idempotency-Key header with the same
// rules as the pre-v12 create handlers and echoes it on the response.
func idempotencyKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" {
		return "", true
	}
	if len(key) > 128 || strings.ContainsAny(key, "\r\n") {
		apierror.Write(w, http.StatusBadRequest, "invalid_idempotency_key", "invalid idempotency key")
		return "", false
	}
	w.Header().Set("Idempotency-Key", key)
	return key, true
}

// decodeOptionalJSON decodes an optional request body; an empty body is not
// an error.
func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	if r.ContentLength == 0 {
		return true
	}
	if err := httpx.DecodeJSON(r, into); err != nil && !errors.Is(err, io.EOF) {
		apierror.Write(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return false
	}
	return true
}

// writeKernelError maps core service/runtime errors onto HTTP statuses:
// missing rows are 404 and state conflicts (already deleted, invalid state,
// operation already running) are 409.
func (h *Handler) writeKernelError(w http.ResponseWriter, err error, op string) {
	switch {
	case kernel.IsNotFound(err):
		apierror.Write(w, http.StatusNotFound, "not_found", err.Error())
	case strings.Contains(err.Error(), "already has running operation"):
		apierror.Write(w, http.StatusConflict, "operation_in_progress", err.Error())
	case strings.Contains(err.Error(), "must be in AVAILABLE state"):
		apierror.Write(w, http.StatusConflict, "invalid_state", err.Error())
	case strings.Contains(err.Error(), "cannot cancel completed operation"):
		apierror.Write(w, http.StatusConflict, "invalid_state", err.Error())
	case strings.Contains(err.Error(), "already being deleted or deleted"):
		apierror.Write(w, http.StatusConflict, "already_deleted", err.Error())
	case strings.Contains(err.Error(), "already exists"):
		apierror.Write(w, http.StatusConflict, "already_exists", err.Error())
	default:
		h.logger.Error(op+" failed", "error", err.Error())
		apierror.Write(w, http.StatusInternalServerError, "internal_error", "internal error")
	}
}

// writeBusError maps the service-bus sentinel errors onto the documented
// statuses: invalid contract 400, no implementation 404, unauthorized 403
// and unmet dependency 409.
func (h *Handler) writeBusError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, servicebus.ErrInvalidContract):
		apierror.Write(w, http.StatusBadRequest, "invalid_contract", err.Error())
	case errors.Is(err, servicebus.ErrNoImplementation):
		apierror.Write(w, http.StatusNotFound, "no_implementation", err.Error())
	case errors.Is(err, servicebus.ErrUnauthorized):
		apierror.Write(w, http.StatusForbidden, "unauthorized", err.Error())
	case errors.Is(err, servicebus.ErrUnmetDependency):
		apierror.Write(w, http.StatusConflict, "unmet_dependency", err.Error())
	default:
		h.logger.Error("service bus invoke failed", "error", err.Error())
		apierror.Write(w, http.StatusInternalServerError, "internal_error", "internal error")
	}
}

// ---------------------------------------------------------------------------
// Discovery: contracts
// ---------------------------------------------------------------------------

func (h *Handler) handleListContracts(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	registered := h.kernel.ContractRegistry.List()
	out := make([]contractSummary, 0, len(registered))
	for _, c := range registered {
		out = append(out, contractSummary{Kind: c.Kind, Version: c.Version, Type: c.Type, PackageID: c.PackageID})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"contracts": out})
}

func (h *Handler) handleGetContract(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	kind := chi.URLParam(r, "namespace") + "/" + chi.URLParam(r, "name")
	c, err := h.kernel.ContractRegistry.Get(kind, chi.URLParam(r, "version"))
	if err != nil {
		apierror.Write(w, http.StatusNotFound, "contract_not_found", err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"contract": contractDetail{
		Kind:       c.Kind,
		Version:    c.Version,
		Type:       c.Type,
		PackageID:  c.PackageID,
		Definition: c.Definition,
	}})
}

// ---------------------------------------------------------------------------
// Discovery: plugins
// ---------------------------------------------------------------------------

// pluginView builds the API view of a registered plugin. Health is read
// through the registry lock (the supervisor may be updating it
// concurrently); a plugin unregistered between listing and reading is
// reported with an empty view.
func (h *Handler) pluginView(p *coreplugins.RegisteredPlugin) pluginView {
	view := pluginView{
		PluginID: p.PluginID,
		Name:     p.Name,
		Version:  p.Version,
		Vendor:   p.Vendor,
		Endpoint: p.Endpoint,
	}
	state, message, lastCheck, err := h.kernel.PluginRegistry.Health(p.PluginID)
	if err != nil {
		return view
	}
	if !lastCheck.IsZero() {
		check := lastCheck
		view.Health.LastCheck = &check
	}
	view.Health.State = state
	view.Health.Message = message
	view.UnmetRequires = h.kernel.PluginRegistry.UnmetDependencies(p.PluginID)
	return view
}

func (h *Handler) handleListPlugins(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	plugins := h.kernel.PluginRegistry.ListPlugins(r.Context())
	views := make([]pluginView, 0, len(plugins))
	for _, p := range plugins {
		views = append(views, h.pluginView(p))
	}
	sort.Slice(views, func(i, j int) bool {
		if views[i].Name != views[j].Name {
			return views[i].Name < views[j].Name
		}
		return views[i].PluginID < views[j].PluginID
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"plugins": views})
}

func (h *Handler) handleGetPlugin(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	p, err := h.kernel.PluginRegistry.GetPlugin(r.Context(), chi.URLParam(r, "pluginID"))
	if err != nil {
		apierror.Write(w, http.StatusNotFound, "plugin_not_found", err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"plugin": h.pluginView(p)})
}

func (h *Handler) handleDeletePlugin(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	if err := h.kernel.PluginRegistry.Unregister(r.Context(), chi.URLParam(r, "pluginID")); err != nil {
		apierror.Write(w, http.StatusNotFound, "plugin_not_found", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleCreatePlugin registers a plugin from its manifest. The endpoint dial
// is lazy (grpc.NewClient performs no I/O), so an unreachable endpoint is
// accepted at registration time and reported later by the supervisor.
func (h *Handler) handleCreatePlugin(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	var req struct {
		Name     string                 `json:"name"`
		Version  string                 `json:"version"`
		Vendor   string                 `json:"vendor"`
		Endpoint string                 `json:"endpoint"`
		Manifest *domain.PluginManifest `json:"manifest"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		apierror.Write(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	pluginID, err := h.kernel.PluginRegistry.Register(r.Context(), req.Name, req.Version, req.Vendor, req.Manifest, req.Endpoint)
	if err != nil {
		apierror.Write(w, http.StatusBadRequest, "invalid_plugin", err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{"pluginId": pluginID})
}

// ---------------------------------------------------------------------------
// Discovery: services and capabilities
// ---------------------------------------------------------------------------

// handleListServices aggregates the "implementsServices" declarations of
// every registered manifest into kind/version entries with the plugins that
// implement them.
func (h *Handler) handleListServices(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	type contractKey struct{ kind, version string }
	index := make(map[contractKey][]string)
	for _, p := range h.kernel.PluginRegistry.ListPlugins(r.Context()) {
		if p.Manifest == nil {
			continue
		}
		for _, svc := range p.Manifest.ImplementsServices {
			key := contractKey{svc.Kind, svc.Version}
			index[key] = append(index[key], p.PluginID)
		}
	}
	keys := make([]contractKey, 0, len(index))
	for key := range index {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].kind != keys[j].kind {
			return keys[i].kind < keys[j].kind
		}
		return keys[i].version < keys[j].version
	})
	out := make([]serviceView, 0, len(keys))
	for _, key := range keys {
		plugins := append([]string(nil), index[key]...)
		sort.Strings(plugins)
		out = append(out, serviceView{Kind: key.kind, Version: key.version, Plugins: plugins})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"services": out})
}

// handleListCapabilities aggregates the "implements" declarations (with the
// capability map emitted by the SDK manifest builder) of every registered
// manifest. One entry per kind@version, first registration wins.
func (h *Handler) handleListCapabilities(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	plugins := h.kernel.PluginRegistry.ListPlugins(r.Context())
	sort.Slice(plugins, func(i, j int) bool { return plugins[i].PluginID < plugins[j].PluginID })

	seen := make(map[string]bool)
	out := make([]capabilityView, 0)
	for _, p := range plugins {
		if p.Manifest == nil {
			continue
		}
		for _, decl := range p.Manifest.Implements {
			key := decl.Kind + "@" + decl.Version
			if seen[key] {
				continue
			}
			seen[key] = true
			capabilities := decl.Capabilities
			if capabilities == nil {
				capabilities = map[string]interface{}{}
			}
			out = append(out, capabilityView{Kind: decl.Kind, Version: decl.Version, Capabilities: capabilities})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Version < out[j].Version
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"capabilities": out})
}

// ---------------------------------------------------------------------------
// Discovery: providers
// ---------------------------------------------------------------------------

// handleListProviders lists the providers of the provider repository.
func (h *Handler) handleListProviders(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	providers, err := h.kernel.ProviderRepo.List(r.Context())
	if err != nil {
		h.writeKernelError(w, err, "list providers")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"providers": providers})
}

// handleCreateProvider persists a provider. Providers are the bridge between
// a registered plugin and the resources created through it, so a resource
// cannot be created before its provider exists here (POST /v1/providers).
func (h *Handler) handleCreateProvider(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	var req struct {
		ProviderID string          `json:"providerId"`
		PluginID   string          `json:"pluginId"`
		NodeID     string          `json:"nodeId"`
		Endpoint   string          `json:"endpoint"`
		Config     json.RawMessage `json:"config"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		apierror.Write(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	if req.ProviderID == "" || req.PluginID == "" {
		apierror.Write(w, http.StatusBadRequest, "invalid_request", "providerId and pluginId are required")
		return
	}
	now := time.Now()
	provider := &domain.Provider{
		ProviderID:          req.ProviderID,
		PluginID:            req.PluginID,
		NodeID:              req.NodeID,
		Endpoint:            req.Endpoint,
		Config:              req.Config,
		AdministrativeState: domain.ProviderStateEnabled,
		HealthState:         domain.HealthStateUnknown,
		Generation:          1,
		CreatedAt:           now,
		LastSeenAt:          now,
	}
	if err := h.kernel.ProviderRepo.Create(r.Context(), provider); err != nil {
		h.writeKernelError(w, err, "create provider")
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{"provider": provider})
}

// handleDeleteProvider removes a provider. The v12 roadmap section only
// listed GET /v1/providers, but POST and DELETE are required to manage the
// providers that resources are created against.
func (h *Handler) handleDeleteProvider(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	if err := h.kernel.ProviderRepo.Delete(r.Context(), chi.URLParam(r, "providerID")); err != nil {
		h.writeKernelError(w, err, "delete provider")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// Resources
// ---------------------------------------------------------------------------

func (h *Handler) handleCreateResource(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	actor, ok := requireActor(w, r)
	if !ok {
		return
	}
	key, ok := idempotencyKey(w, r)
	if !ok {
		return
	}
	var req struct {
		Kind       string          `json:"kind"`
		Version    string          `json:"version"`
		ProviderID string          `json:"providerId"`
		ProjectID  string          `json:"projectId"`
		Spec       json.RawMessage `json:"spec"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		apierror.Write(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	if req.Kind == "" || req.ProviderID == "" {
		apierror.Write(w, http.StatusBadRequest, "invalid_request", "kind and providerId are required")
		return
	}
	if req.Version == "" {
		req.Version = "v1"
	}

	// The provisioning goroutine outlives this request: it must not be
	// cancelled when the response is written.
	ctx := context.WithoutCancel(r.Context())
	resource, err := h.kernel.ResourceService.CreateResource(ctx, &resourceservice.CreateResourceRequest{
		TenantID:       tenantFor(actor),
		ProjectID:      requestProject(actor, req.ProjectID),
		Kind:           req.Kind,
		Version:        req.Version,
		ProviderID:     req.ProviderID,
		DesiredSpec:    req.Spec,
		IdempotencyKey: key,
	})
	if err != nil {
		h.writeKernelError(w, err, "create resource")
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"resource": resource})
}

func (h *Handler) handleListResources(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	actor, ok := requireActor(w, r)
	if !ok {
		return
	}
	kind := r.URL.Query().Get("kind")
	project := r.URL.Query().Get("projectId")
	tenant := tenantFor(actor)

	ctx := r.Context()
	var list []*resourceservice.ResourceResponse
	if project != "" {
		responses, err := h.kernel.ResourceService.ListResources(ctx, tenant, project)
		if err != nil {
			h.writeKernelError(w, err, "list resources")
			return
		}
		list = responses
	} else {
		// No project filter: list the whole tenant so resources created with
		// an explicit project id remain visible to the same token.
		all, err := h.kernel.ResourceRepo.ListAll(ctx)
		if err != nil {
			h.writeKernelError(w, err, "list resources")
			return
		}
		list = make([]*resourceservice.ResourceResponse, 0, len(all))
		for _, res := range all {
			if res.TenantID != tenant {
				continue
			}
			list = append(list, toResourceResponse(res))
		}
	}

	if kind != "" {
		filtered := list[:0]
		for _, res := range list {
			if res.Kind == kind {
				filtered = append(filtered, res)
			}
		}
		list = filtered
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"resources": list})
}

func (h *Handler) handleGetResource(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	actor, ok := requireActor(w, r)
	if !ok {
		return
	}
	resource, err := h.kernel.ResourceService.GetResource(r.Context(), chi.URLParam(r, "resourceID"))
	if err != nil {
		h.writeKernelError(w, err, "get resource")
		return
	}
	if !h.visibleTo(actor, resource.TenantID) {
		apierror.Write(w, http.StatusNotFound, "not_found", "resource not found")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"resource": resource})
}

func (h *Handler) handlePatchResource(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	actor, ok := requireActor(w, r)
	if !ok {
		return
	}
	var req struct {
		Spec json.RawMessage `json:"spec"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		apierror.Write(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	resourceID := chi.URLParam(r, "resourceID")
	existing, err := h.kernel.ResourceService.GetResource(r.Context(), resourceID)
	if err != nil {
		h.writeKernelError(w, err, "update resource")
		return
	}
	if !h.visibleTo(actor, existing.TenantID) {
		apierror.Write(w, http.StatusNotFound, "not_found", "resource not found")
		return
	}

	ctx := context.WithoutCancel(r.Context())
	resource, err := h.kernel.ResourceService.UpdateResource(ctx, resourceID, req.Spec)
	if err != nil {
		h.writeKernelError(w, err, "update resource")
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"resource": resource})
}

func (h *Handler) handleDeleteResource(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	actor, ok := requireActor(w, r)
	if !ok {
		return
	}
	resourceID := chi.URLParam(r, "resourceID")
	existing, err := h.kernel.ResourceService.GetResource(r.Context(), resourceID)
	if err != nil {
		h.writeKernelError(w, err, "delete resource")
		return
	}
	if !h.visibleTo(actor, existing.TenantID) {
		apierror.Write(w, http.StatusNotFound, "not_found", "resource not found")
		return
	}

	ctx := context.WithoutCancel(r.Context())
	if err := h.kernel.ResourceService.DeleteResource(ctx, resourceID); err != nil {
		h.writeKernelError(w, err, "delete resource")
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"resourceId": resourceID})
}

// handleResourceAction starts a generic resource action through
// ResourceRuntime.StartResource. A resource that already has an operation in
// flight answers 409 instead of queueing a second one.
func (h *Handler) handleResourceAction(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	actor, ok := requireActor(w, r)
	if !ok {
		return
	}
	key, ok := idempotencyKey(w, r)
	if !ok {
		return
	}
	var req struct {
		Spec json.RawMessage `json:"spec"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return
	}

	resourceID := chi.URLParam(r, "resourceID")
	action := chi.URLParam(r, "action")
	existing, err := h.kernel.ResourceService.GetResource(r.Context(), resourceID)
	if err != nil {
		h.writeKernelError(w, err, "start resource action")
		return
	}
	if !h.visibleTo(actor, existing.TenantID) {
		apierror.Write(w, http.StatusNotFound, "not_found", "resource not found")
		return
	}
	if _, running := h.kernel.ResourceRuntime.GetRunning(r.Context(), resourceID); running {
		apierror.Write(w, http.StatusConflict, "operation_in_progress", "resource already has a running operation")
		return
	}

	ctx := context.WithoutCancel(r.Context())
	if err := h.kernel.ResourceRuntime.StartResource(ctx, resourceID, action, req.Spec, key); err != nil {
		h.writeKernelError(w, err, "start resource action")
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

// visibleTo applies the tenant boundary derived from the token. An empty
// derived tenant (anonymous actor) does not restrict the lookup.
func (h *Handler) visibleTo(actor authn.Actor, tenantID string) bool {
	tenant := tenantFor(actor)
	return tenant == "" || tenantID == tenant
}

// ---------------------------------------------------------------------------
// Operations
// ---------------------------------------------------------------------------

func (h *Handler) handleCancelOperation(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	operation, err := h.kernel.OperationService.CancelOperation(r.Context(), chi.URLParam(r, "operationID"))
	if err != nil {
		h.writeKernelError(w, err, "cancel operation")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"operation": operation})
}

// ---------------------------------------------------------------------------
// Services: synchronous invocation
// ---------------------------------------------------------------------------

func (h *Handler) handleInvokeService(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	var req struct {
		Input    json.RawMessage   `json:"input"`
		Metadata map[string]string `json:"metadata"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return
	}
	kind := chi.URLParam(r, "namespace") + "/" + chi.URLParam(r, "name")
	version := chi.URLParam(r, "version")
	method := chi.URLParam(r, "method")

	// Empty caller: the HTTP API is the core and is always trusted.
	resp, err := h.kernel.Bus.Invoke(r.Context(), servicebus.Caller{}, kind, version, method, req.Input, req.Metadata)
	if err != nil {
		h.writeBusError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, invokeResponseBody(resp.Success, resp.Output, toErrorDetail(resp.Error)))
}

// invokeResponseBody builds the {"success","result","error"} envelope used
// by both service invocation and workflow executions; result is present only
// on success.
func invokeResponseBody(success bool, output json.RawMessage, pluginErr *ErrorDetail) map[string]any {
	body := map[string]any{
		"success": success,
		"error":   nil,
	}
	if success {
		if output == nil {
			output = json.RawMessage("null")
		}
		body["result"] = output
	} else if pluginErr != nil {
		body["error"] = pluginErr
	}
	return body
}

// toResourceResponse mirrors the core service view for the resources the
// handler reads straight from the repository (project-agnostic listing).
func toResourceResponse(r *domain.Resource) *resourceservice.ResourceResponse {
	return &resourceservice.ResourceResponse{
		ID:          r.ID,
		TenantID:    r.TenantID,
		ProjectID:   r.ProjectID,
		Kind:        r.Kind,
		Version:     r.Version,
		ProviderID:  r.ProviderID,
		State:       string(r.State),
		DesiredSpec: r.DesiredSpec,
		ActualState: r.ActualState,
		Generation:  r.Generation,
		CreatedAt:   r.CreatedAt,
		UpdatedAt:   r.UpdatedAt,
	}
}

// ---------------------------------------------------------------------------
// Workflows: synchronous executions
// ---------------------------------------------------------------------------

func (h *Handler) handleStartWorkflowExecution(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	var req struct {
		Operation string            `json:"operation"`
		Input     json.RawMessage   `json:"input"`
		Metadata  map[string]string `json:"metadata"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		apierror.Write(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	if req.Operation == "" {
		apierror.Write(w, http.StatusBadRequest, "invalid_request", "operation is required")
		return
	}
	kind := chi.URLParam(r, "namespace") + "/" + chi.URLParam(r, "name")
	version := chi.URLParam(r, "version")

	resp, err := h.kernel.Bus.Invoke(r.Context(), servicebus.Caller{}, kind, version, req.Operation, req.Input, req.Metadata)
	if err != nil {
		h.writeBusError(w, err)
		return
	}

	record := &ExecutionRecord{
		ExecutionID: newExecutionID(),
		Kind:        kind,
		Operation:   req.Operation,
		CreatedAt:   time.Now().UTC(),
	}
	if resp.Success {
		record.State = "SUCCEEDED"
		record.Result = resp.Output
	} else {
		record.State = "FAILED"
		record.Error = toErrorDetail(resp.Error)
	}
	h.executions.Put(record)

	body := invokeResponseBody(record.State == "SUCCEEDED", record.Result, record.Error)
	body["executionId"] = record.ExecutionID
	body["state"] = record.State
	httpx.WriteJSON(w, http.StatusOK, body)
}

func (h *Handler) handleGetExecution(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	record, ok := h.executions.Get(chi.URLParam(r, "executionID"))
	if !ok {
		apierror.Write(w, http.StatusNotFound, "execution_not_found", "execution not found")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, record)
}

// handleCancelExecution refuses cancellation: the v12 runtime executes
// workflows synchronously, so an execution is already terminal when it can
// be read. Asynchronous workflow execution is a future milestone.
func (h *Handler) handleCancelExecution(w http.ResponseWriter, r *http.Request) {
	if !h.ensureKernel(w) {
		return
	}
	if _, ok := h.executions.Get(chi.URLParam(r, "executionID")); !ok {
		apierror.Write(w, http.StatusNotFound, "execution_not_found", "execution not found")
		return
	}
	apierror.Write(w, http.StatusConflict, "COMPLETED", "execution is already completed")
}
