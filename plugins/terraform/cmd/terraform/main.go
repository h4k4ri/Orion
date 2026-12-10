package main

import (
	"context"
	"log"
	"os"

	terraform "github.com/horizon/orion/plugins/terraform"
	"github.com/horizon/orion/plugins/terraform/credentials"
	"github.com/horizon/orion/plugins/terraform/drift"
	"github.com/horizon/orion/plugins/terraform/execution"
	"github.com/horizon/orion/plugins/terraform/modules"
	"github.com/horizon/orion/plugins/terraform/plans"
	"github.com/horizon/orion/plugins/terraform/runner"
	"github.com/horizon/orion/plugins/terraform/state"
	"github.com/horizon/orion/plugins/terraform/workspaces"
	"github.com/horizon/orion/sdk/go/plugin"
)

// defaultEndpoint is used when ORION_PLUGIN_ENDPOINT is unset.
const defaultEndpoint = ":50067"

// engine owns the collaborators shared by every workflow handler.
type engine struct {
	state       *state.Store
	plans       *plans.Registry
	workspaces  *workspaces.Store
	modules     *modules.Registry
	credentials *credentials.Store
	runner      runner.Runner
	execution   *execution.Engine
	drift       *drift.Detector
}

// newEngineWith wires an explicit runner and state store: tests use it with
// a scripted runner and an in-memory store.
func newEngineWith(r runner.Runner, st *state.Store) *engine {
	creds := credentials.New()
	ws := workspaces.New(st)
	pr := plans.New()
	return &engine{
		state:       st,
		plans:       pr,
		workspaces:  ws,
		modules:     modules.New(),
		credentials: creds,
		runner:      r,
		execution:   execution.New(r, st, pr, ws),
		drift: &drift.Detector{
			Runner: r,
			State:  st,
			Desired: func(stack, workspace string) ([]byte, error) {
				return ws.Desired(stack)
			},
		},
	}
}

// newEngine wires the production dependencies: the state store selected by
// ORION_TERRAFORM_STATE_DIR, the plan registry, the stack/workspace store,
// the module registry, the in-memory credential store and the exec runner
// that resolves the terraform/tofu binary lazily (registering the plugin
// never requires the binary to be installed). Credential values are handed
// to the child process environment only.
func newEngine() *engine {
	st := state.NewFromEnv()
	r := runner.NewExecRunner()
	e := newEngineWith(r, st)
	r.Env = e.credentials.Env
	return e
}

// Drift reports whether the workspace diverged from the desired
// specification of the stack, comparing them through the runner.
func (e *engine) Drift(ctx context.Context, stack, workspace string) (drift.Result, error) {
	return e.drift.Drift(ctx, stack, workspace)
}

// newPlugin builds the plugin descriptor shared by main and tests.
func newPlugin() *plugin.Plugin {
	return plugin.New(plugin.Config{
		ID:      "terraform-plugin",
		Name:    "Terraform",
		Version: "1.0.0",
		Vendor:  "Orion",
	})
}

// register wires the six automation workflows into p with one handler per
// operation. Every Register call is checked, so a duplicate kind or an empty
// registration aborts the plugin instead of being silently dropped. The
// plugin declares no external requirements: it only asks for the
// workflows.execute permission.
func register(p *plugin.Plugin) error {
	return registerEngine(p, newEngine())
}

// registerEngine is register with an explicit engine, so tests can drive the
// handlers with a scripted runner.
func registerEngine(p *plugin.Plugin, e *engine) error {
	if err := p.Workflow(terraform.AutomationStackKind, terraform.ContractVersion).
		Handle("create", e.handleStackCreate).
		Handle("update", e.handleStackUpdate).
		Handle("delete", e.handleStackDelete).
		Register(); err != nil {
		return err
	}
	if err := p.Workflow(terraform.AutomationWorkspaceKind, terraform.ContractVersion).
		Handle("create", e.handleWorkspaceCreate).
		Handle("select", e.handleWorkspaceSelect).
		Handle("delete", e.handleWorkspaceDelete).
		Register(); err != nil {
		return err
	}
	if err := p.Workflow(terraform.AutomationPlanKind, terraform.ContractVersion).
		Handle("generate", e.handlePlanGenerate).
		Handle("inspect", e.handlePlanInspect).
		Handle("approve", e.handlePlanApprove).
		Register(); err != nil {
		return err
	}
	if err := p.Workflow(terraform.AutomationExecutionKind, terraform.ContractVersion).
		Handle("apply", e.handleExecutionApply).
		Handle("destroy", e.handleExecutionDestroy).
		Handle("cancel", e.handleExecutionCancel).
		Register(); err != nil {
		return err
	}
	if err := p.Workflow(terraform.AutomationStateKind, terraform.ContractVersion).
		Handle("inspect", e.handleStateInspect).
		Handle("import", e.handleStateImport).
		Register(); err != nil {
		return err
	}
	if err := p.Workflow(terraform.AutomationModuleKind, terraform.ContractVersion).
		Handle("register", e.handleModuleRegister).
		Handle("validate", e.handleModuleValidate).
		Register(); err != nil {
		return err
	}

	p.Permission("workflows.execute")
	return nil
}

func main() {
	p := newPlugin()
	if err := register(p); err != nil {
		log.Fatalf("Terraform plugin registration failed: %v", err)
	}

	endpoint := os.Getenv("ORION_PLUGIN_ENDPOINT")
	if endpoint == "" {
		endpoint = defaultEndpoint
	}
	log.Printf("Terraform plugin starting on %s...", endpoint)
	// Serve honours ORION_PLUGIN_ENDPOINT and writes the manifest declared
	// by ORION_PLUGIN_MANIFEST before accepting connections.
	if err := p.Serve(context.Background(), endpoint); err != nil {
		log.Fatalf("Failed to serve: %v", err)
	}
}
