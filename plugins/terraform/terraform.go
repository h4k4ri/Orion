// Package terraform is the Orion Terraform/OpenTofu automation plugin. It
// implements the six official automation workflow contracts (stack,
// workspace, plan, execution, state and module) through the SDK workflow
// registration.
//
// The package holds the contract references implemented by the plugin — they
// mirror the official specs in contracts/specs/v1/workflows — plus the small
// response helpers shared by the command handlers.
package terraform

import (
	"encoding/json"

	"github.com/horizon/orion/sdk/go/plugin"
)

// Contract references implemented by the plugin. They mirror the official
// specs in contracts/specs/v1/workflows/automation.*.yaml.
const (
	AutomationStackKind     = "orion.io/automation.stack"
	AutomationWorkspaceKind = "orion.io/automation.workspace"
	AutomationPlanKind      = "orion.io/automation.plan"
	AutomationExecutionKind = "orion.io/automation.execution"
	AutomationStateKind     = "orion.io/automation.state"
	AutomationModuleKind    = "orion.io/automation.module"
	ContractVersion         = "v1"
)

// JSON encodes a handler result. Encoding errors cannot happen for the
// plain maps used by this plugin, so an empty object is returned instead.
func JSON(value interface{}) []byte {
	encoded, err := json.Marshal(value)
	if err != nil {
		return []byte("{}")
	}
	return encoded
}

// WorkflowOK builds a successful workflow response.
func WorkflowOK(result interface{}) *plugin.WorkflowResponse {
	return &plugin.WorkflowResponse{Success: true, Result: JSON(result)}
}

// WorkflowError builds a failed workflow response carrying the workflow
// error code (for example PLAN_NOT_APPROVED or NOT_RUNNING).
func WorkflowError(code string, err error) *plugin.WorkflowResponse {
	return &plugin.WorkflowResponse{
		Success: false,
		Error:   &plugin.Error{Code: code, Message: err.Error()},
	}
}
