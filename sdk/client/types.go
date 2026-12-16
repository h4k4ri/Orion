package orion

import (
	"encoding/json"
	"fmt"
	"time"
)

// Resource mirrors resourceservice.ResourceResponse, the envelope payload
// of GET/POST/PATCH /v1/resources.
type Resource struct {
	ID          string          `json:"id"`
	TenantID    string          `json:"tenantId"`
	ProjectID   string          `json:"projectId"`
	Kind        string          `json:"kind"`
	Version     string          `json:"version"`
	ProviderID  string          `json:"providerId"`
	State       string          `json:"state"`
	DesiredSpec json.RawMessage `json:"desiredSpec,omitempty"`
	ActualState json.RawMessage `json:"actualState,omitempty"`
	// OperationID is populated on create responses with the operation that
	// is provisioning the resource. Read/list responses omit it.
	OperationID string    `json:"operationId,omitempty"`
	Generation  int64     `json:"generation"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Operation mirrors core/domain.Operation, the payload of
// GET/POST /v1/operations/{operationID}[...].
type Operation struct {
	OperationID     string     `json:"operationId"`
	RequestID       string     `json:"requestId"`
	IdempotencyKey  string     `json:"idempotencyKey,omitempty"`
	TenantID        string     `json:"tenantId"`
	ProjectID       string     `json:"projectId"`
	ProviderID      string     `json:"providerId"`
	Resource        string     `json:"resource"`
	ResourceVersion string     `json:"resourceVersion"`
	OperationName   string     `json:"operationName"`
	State           string     `json:"state"`
	Attempt         int        `json:"attempt"`
	MaxAttempts     int        `json:"maxAttempts"`
	ErrorCode       string     `json:"errorCode,omitempty"`
	ErrorMessage    string     `json:"errorMessage,omitempty"`
	StartedAt       *time.Time `json:"startedAt,omitempty"`
	DeadlineAt      *time.Time `json:"deadlineAt,omitempty"`
	CompletedAt     *time.Time `json:"completedAt,omitempty"`
	CreatedAt       time.Time  `json:"createdAt"`
}

// Contract is a contract summary (GET /v1/contracts) or detail
// (GET /v1/contracts/{namespace}/{name}/{version}); Definition is only
// present on details.
type Contract struct {
	Kind       string         `json:"kind"`
	Version    string         `json:"version"`
	Type       string         `json:"type"`
	PackageID  string         `json:"packageId"`
	Definition map[string]any `json:"definition,omitempty"`
}

// PluginHealth is the health block of a plugin view.
type PluginHealth struct {
	State     string     `json:"state"`
	Message   string     `json:"message"`
	LastCheck *time.Time `json:"lastCheck,omitempty"`
}

// Plugin mirrors the pluginView of handler_v12.go.
type Plugin struct {
	PluginID      string       `json:"pluginId"`
	Name          string       `json:"name"`
	Version       string       `json:"version"`
	Vendor        string       `json:"vendor"`
	Endpoint      string       `json:"endpoint"`
	Health        PluginHealth `json:"health"`
	UnmetRequires []string     `json:"unmetRequires"`
}

// ServiceInfo is one entry of GET /v1/services: a contract kind/version
// with the plugin ids implementing it.
type ServiceInfo struct {
	Kind    string   `json:"kind"`
	Version string   `json:"version"`
	Plugins []string `json:"plugins"`
}

// Provider mirrors core/domain.Provider, the payload of
// GET/POST /v1/providers.
type Provider struct {
	ProviderID            string          `json:"providerId"`
	PluginID              string          `json:"pluginId"`
	NodeID                string          `json:"nodeId"`
	Name                  string          `json:"name"`
	Endpoint              string          `json:"endpoint"`
	Config                json.RawMessage `json:"config"`
	EffectiveCapabilities json.RawMessage `json:"effectiveCapabilities"`
	AdministrativeState   string          `json:"administrativeState"`
	HealthState           string          `json:"healthState"`
	Generation            int64           `json:"generation"`
	ObservedGeneration    int64           `json:"observedGeneration"`
	CreatedAt             time.Time       `json:"createdAt"`
	LastSeenAt            time.Time       `json:"lastSeenAt"`
}

// Capability is one entry of GET /v1/capabilities.
type Capability struct {
	Kind         string         `json:"kind"`
	Version      string         `json:"version"`
	Capabilities map[string]any `json:"capabilities"`
}

// OrionError is the failure detail shared by service invocations and
// workflow executions: {"code","message"}.
type OrionError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Error implements the error interface so an invocation failure can be
// returned directly as an error value.
func (e *OrionError) Error() string {
	if e == nil {
		return "orion: <nil> OrionError"
	}
	if e.Code != "" {
		return fmt.Sprintf("orion: %s: %s", e.Code, e.Message)
	}
	return "orion: " + e.Message
}

// Execution is a workflow execution. Start answers with
// {executionId,state,success,result,error} while GET /v1/executions/{id}
// returns the stored record {executionId,kind,operation,state,result,error,
// createdAt}; executionWire covers both shapes and Success falls back to
// the terminal state when the key is absent.
type Execution struct {
	ExecutionID string          `json:"executionId"`
	Kind        string          `json:"kind,omitempty"`
	Operation   string          `json:"operation,omitempty"`
	State       string          `json:"state"`
	Success     bool            `json:"success"`
	Result      json.RawMessage `json:"result,omitempty"`
	Error       *OrionError     `json:"error"`
	CreatedAt   time.Time       `json:"createdAt,omitempty"`
}

// executionWire is the union of the two execution payloads the API emits.
type executionWire struct {
	ExecutionID string          `json:"executionId"`
	Kind        string          `json:"kind"`
	Operation   string          `json:"operation"`
	State       string          `json:"state"`
	Success     *bool           `json:"success"`
	Result      json.RawMessage `json:"result"`
	Error       *OrionError     `json:"error"`
	CreatedAt   time.Time       `json:"createdAt"`
}

func (w executionWire) toExecution() *Execution {
	success := w.State == "SUCCEEDED"
	if w.Success != nil {
		success = *w.Success
	}
	return &Execution{
		ExecutionID: w.ExecutionID,
		Kind:        w.Kind,
		Operation:   w.Operation,
		State:       w.State,
		Success:     success,
		Result:      w.Result,
		Error:       w.Error,
		CreatedAt:   w.CreatedAt,
	}
}
