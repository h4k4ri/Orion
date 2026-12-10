// Package workflows holds the official automation workflow contracts: the
// versioned compound operations that an infrastructure-as-code plugin (for
// example Terraform/OpenTofu) exposes to the control plane. Every workflow is
// dispatched by kind@version and lists the operations it supports.
package workflows

const (
	AutomationStackKind     = "orion.io/automation.stack"
	AutomationWorkspaceKind = "orion.io/automation.workspace"
	AutomationPlanKind      = "orion.io/automation.plan"
	AutomationExecutionKind = "orion.io/automation.execution"
	AutomationStateKind     = "orion.io/automation.state"
	AutomationModuleKind    = "orion.io/automation.module"
)
