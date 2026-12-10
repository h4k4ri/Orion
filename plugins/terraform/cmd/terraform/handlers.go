package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	terraform "github.com/horizon/orion/plugins/terraform"
	"github.com/horizon/orion/plugins/terraform/execution"
	"github.com/horizon/orion/plugins/terraform/modules"
	"github.com/horizon/orion/plugins/terraform/plans"
	"github.com/horizon/orion/plugins/terraform/state"
	"github.com/horizon/orion/plugins/terraform/workspaces"
	"github.com/horizon/orion/sdk/go/plugin"
)

// Payloads of the sixteen workflow operations. Every handler validates the
// fields it needs and reports failures through the workflow error code.
type (
	stackInput struct {
		Name string `json:"name"`
		Spec string `json:"spec"`
	}
	workspaceInput struct {
		Stack     string `json:"stack"`
		Workspace string `json:"workspace"`
		Force     bool   `json:"force"`
	}
	planGenerateInput struct {
		Stack     string `json:"stack"`
		Workspace string `json:"workspace"`
		Desired   string `json:"desired"`
	}
	planIDInput struct {
		PlanID string `json:"planId"`
	}
	planDecisionInput struct {
		PlanID  string `json:"planId"`
		Approve *bool  `json:"approve"`
	}
	executionApplyInput struct {
		Stack     string `json:"stack"`
		Workspace string `json:"workspace"`
		PlanID    string `json:"planId"`
	}
	executionDestroyInput struct {
		Stack     string `json:"stack"`
		Workspace string `json:"workspace"`
	}
	executionCancelInput struct {
		Workspace string `json:"workspace"`
	}
	stateInspectInput struct {
		Workspace string `json:"workspace"`
	}
	stateImportInput struct {
		Workspace string `json:"workspace"`
		State     string `json:"state"`
	}
	moduleInput struct {
		Name    string `json:"name"`
		Source  string `json:"source"`
		Version string `json:"version"`
	}
)

// decodePayload reads the request payload. An absent payload is treated as
// an empty object so required-field checks produce the specific error.
func decodePayload(req *plugin.WorkflowRequest, into interface{}) error {
	if len(req.Payload) == 0 {
		return nil
	}
	if err := json.Unmarshal(req.Payload, into); err != nil {
		return fmt.Errorf("invalid payload: %w", err)
	}
	return nil
}

// requireWorkspace rejects payloads without the identifying fields.
func requireWorkspace(stack, workspace string) error {
	if workspace == "" {
		return errors.New("workspace is required")
	}
	if stack == "" {
		return errors.New("stack is required")
	}
	return nil
}

// checkWorkspace verifies that the workspace belongs to an existing stack.
func (e *engine) checkWorkspace(stack, workspace string) error {
	if err := requireWorkspace(stack, workspace); err != nil {
		return err
	}
	if _, ok := e.workspaces.GetStack(stack); !ok {
		return fmt.Errorf("%w: %s", workspaces.ErrStackNotFound, stack)
	}
	if !e.workspaces.Has(stack, workspace) {
		return fmt.Errorf("%w: %s/%s", workspaces.ErrWorkspaceNotFound, stack, workspace)
	}
	return nil
}

// errorCode maps a handler failure onto the workflow error code reported to
// the control plane.
func errorCode(err error) string {
	if workflowErr, ok := execution.AsError(err); ok {
		return workflowErr.Code
	}
	switch {
	case errors.Is(err, workspaces.ErrStackExists):
		return "STACK_EXISTS"
	case errors.Is(err, workspaces.ErrStackNotFound):
		return "STACK_NOT_FOUND"
	case errors.Is(err, workspaces.ErrWorkspaceExists):
		return "WORKSPACE_EXISTS"
	case errors.Is(err, workspaces.ErrWorkspaceNotFound):
		return "WORKSPACE_NOT_FOUND"
	case errors.Is(err, workspaces.ErrWorkspaceNotEmpty):
		return "WORKSPACE_NOT_EMPTY"
	case errors.Is(err, plans.ErrNotFound):
		return "PLAN_NOT_FOUND"
	case errors.Is(err, plans.ErrInvalidTransition):
		return "PLAN_INVALID_TRANSITION"
	case errors.Is(err, modules.ErrNameRequired), errors.Is(err, modules.ErrSourceRequired), errors.Is(err, modules.ErrInvalidVersion):
		return "INVALID_MODULE"
	case errors.Is(err, state.ErrNotJSON):
		return "STATE_INVALID"
	default:
		return "EXEC_ERROR"
	}
}

// fail builds the failed response for an error with its workflow code.
func fail(err error) *plugin.WorkflowResponse {
	return terraform.WorkflowError(errorCode(err), err)
}

// required rejects a payload without the required value.
func required(field string) *plugin.WorkflowResponse {
	return terraform.WorkflowError("INVALID_PAYLOAD", fmt.Errorf("%s is required", field))
}

// --- stack -----------------------------------------------------------------

func (e *engine) handleStackCreate(ctx context.Context, req *plugin.WorkflowRequest) (*plugin.WorkflowResponse, error) {
	var in stackInput
	if err := decodePayload(req, &in); err != nil {
		return terraform.WorkflowError("INVALID_PAYLOAD", err), nil
	}
	if in.Name == "" {
		return required("name"), nil
	}
	stack, err := e.workspaces.CreateStack(in.Name, in.Spec)
	if err != nil {
		return fail(err), nil
	}
	return terraform.WorkflowOK(map[string]interface{}{"name": stack.Name, "spec": stack.Spec}), nil
}

func (e *engine) handleStackUpdate(ctx context.Context, req *plugin.WorkflowRequest) (*plugin.WorkflowResponse, error) {
	var in stackInput
	if err := decodePayload(req, &in); err != nil {
		return terraform.WorkflowError("INVALID_PAYLOAD", err), nil
	}
	if in.Name == "" {
		return required("name"), nil
	}
	stack, err := e.workspaces.UpdateStack(in.Name, in.Spec)
	if err != nil {
		return fail(err), nil
	}
	return terraform.WorkflowOK(map[string]interface{}{"name": stack.Name, "spec": stack.Spec}), nil
}

func (e *engine) handleStackDelete(ctx context.Context, req *plugin.WorkflowRequest) (*plugin.WorkflowResponse, error) {
	var in stackInput
	if err := decodePayload(req, &in); err != nil {
		return terraform.WorkflowError("INVALID_PAYLOAD", err), nil
	}
	if in.Name == "" {
		return required("name"), nil
	}
	if err := e.workspaces.DeleteStack(in.Name); err != nil {
		return fail(err), nil
	}
	return terraform.WorkflowOK(map[string]interface{}{"name": in.Name, "deleted": true}), nil
}

// --- workspace -------------------------------------------------------------

func (e *engine) handleWorkspaceCreate(ctx context.Context, req *plugin.WorkflowRequest) (*plugin.WorkflowResponse, error) {
	var in workspaceInput
	if err := decodePayload(req, &in); err != nil {
		return terraform.WorkflowError("INVALID_PAYLOAD", err), nil
	}
	if in.Workspace == "" {
		return required("workspace"), nil
	}
	if in.Stack == "" {
		return required("stack"), nil
	}
	if err := e.workspaces.Create(in.Stack, in.Workspace); err != nil {
		return fail(err), nil
	}
	active, _ := e.workspaces.Active(in.Stack)
	return terraform.WorkflowOK(map[string]interface{}{
		"stack": in.Stack, "workspace": in.Workspace, "active": active == in.Workspace,
	}), nil
}

func (e *engine) handleWorkspaceSelect(ctx context.Context, req *plugin.WorkflowRequest) (*plugin.WorkflowResponse, error) {
	var in workspaceInput
	if err := decodePayload(req, &in); err != nil {
		return terraform.WorkflowError("INVALID_PAYLOAD", err), nil
	}
	if in.Workspace == "" {
		return required("workspace"), nil
	}
	if in.Stack == "" {
		return required("stack"), nil
	}
	if err := e.workspaces.Select(in.Stack, in.Workspace); err != nil {
		return fail(err), nil
	}
	active, _ := e.workspaces.Active(in.Stack)
	return terraform.WorkflowOK(map[string]interface{}{
		"stack": in.Stack, "workspace": in.Workspace, "active": active == in.Workspace,
	}), nil
}

func (e *engine) handleWorkspaceDelete(ctx context.Context, req *plugin.WorkflowRequest) (*plugin.WorkflowResponse, error) {
	var in workspaceInput
	if err := decodePayload(req, &in); err != nil {
		return terraform.WorkflowError("INVALID_PAYLOAD", err), nil
	}
	if err := e.checkWorkspace(in.Stack, in.Workspace); err != nil {
		return fail(err), nil
	}
	if err := e.workspaces.Delete(in.Stack, in.Workspace, in.Force); err != nil {
		return fail(err), nil
	}
	return terraform.WorkflowOK(map[string]interface{}{
		"stack": in.Stack, "workspace": in.Workspace, "deleted": true,
	}), nil
}

// --- plan ------------------------------------------------------------------

func (e *engine) handlePlanGenerate(ctx context.Context, req *plugin.WorkflowRequest) (*plugin.WorkflowResponse, error) {
	var in planGenerateInput
	if err := decodePayload(req, &in); err != nil {
		return terraform.WorkflowError("INVALID_PAYLOAD", err), nil
	}
	if err := e.checkWorkspace(in.Stack, in.Workspace); err != nil {
		return fail(err), nil
	}
	diff, err := e.runner.PlanDiff(ctx, in.Workspace, []byte(in.Desired))
	if err != nil {
		return terraform.WorkflowError("PLAN_DIFF_FAILED", err), nil
	}
	plan := e.plans.Generate(in.Stack, in.Workspace, diff)
	return terraform.WorkflowOK(map[string]interface{}{
		"planId": plan.ID, "stack": plan.Stack, "workspace": plan.Workspace,
		"status": plan.Status, "diff": plan.Diff,
	}), nil
}

func (e *engine) handlePlanInspect(ctx context.Context, req *plugin.WorkflowRequest) (*plugin.WorkflowResponse, error) {
	var in planIDInput
	if err := decodePayload(req, &in); err != nil {
		return terraform.WorkflowError("INVALID_PAYLOAD", err), nil
	}
	if in.PlanID == "" {
		return required("planId"), nil
	}
	plan, ok := e.plans.Get(in.PlanID)
	if !ok {
		return fail(fmt.Errorf("%w: %s", plans.ErrNotFound, in.PlanID)), nil
	}
	return terraform.WorkflowOK(map[string]interface{}{
		"planId": plan.ID, "stack": plan.Stack, "workspace": plan.Workspace,
		"status": plan.Status, "diff": plan.Diff,
		"createdAt": plan.CreatedAt, "updatedAt": plan.UpdatedAt,
	}), nil
}

func (e *engine) handlePlanApprove(ctx context.Context, req *plugin.WorkflowRequest) (*plugin.WorkflowResponse, error) {
	var in planDecisionInput
	if err := decodePayload(req, &in); err != nil {
		return terraform.WorkflowError("INVALID_PAYLOAD", err), nil
	}
	if in.PlanID == "" {
		return required("planId"), nil
	}
	// A missing decision approves: approve=false rejects the plan.
	approve := in.Approve == nil || *in.Approve
	transition := e.plans.Approve
	status := plans.StatusApproved
	if !approve {
		transition = e.plans.Reject
		status = plans.StatusRejected
	}
	plan, err := transition(in.PlanID)
	if err != nil {
		return fail(err), nil
	}
	return terraform.WorkflowOK(map[string]interface{}{"planId": plan.ID, "status": status}), nil
}

// --- execution -------------------------------------------------------------

func (e *engine) handleExecutionApply(ctx context.Context, req *plugin.WorkflowRequest) (*plugin.WorkflowResponse, error) {
	var in executionApplyInput
	if err := decodePayload(req, &in); err != nil {
		return terraform.WorkflowError("INVALID_PAYLOAD", err), nil
	}
	if in.PlanID == "" {
		return required("planId"), nil
	}
	if err := e.checkWorkspace(in.Stack, in.Workspace); err != nil {
		return fail(err), nil
	}
	if err := e.execution.Apply(ctx, in.Stack, in.Workspace, in.PlanID); err != nil {
		return fail(err), nil
	}
	return terraform.WorkflowOK(map[string]interface{}{
		"planId": in.PlanID, "workspace": in.Workspace, "applied": true,
	}), nil
}

func (e *engine) handleExecutionDestroy(ctx context.Context, req *plugin.WorkflowRequest) (*plugin.WorkflowResponse, error) {
	var in executionDestroyInput
	if err := decodePayload(req, &in); err != nil {
		return terraform.WorkflowError("INVALID_PAYLOAD", err), nil
	}
	if err := e.checkWorkspace(in.Stack, in.Workspace); err != nil {
		return fail(err), nil
	}
	if err := e.execution.Destroy(ctx, in.Stack, in.Workspace); err != nil {
		return fail(err), nil
	}
	return terraform.WorkflowOK(map[string]interface{}{
		"workspace": in.Workspace, "destroyed": true,
	}), nil
}

func (e *engine) handleExecutionCancel(ctx context.Context, req *plugin.WorkflowRequest) (*plugin.WorkflowResponse, error) {
	var in executionCancelInput
	if err := decodePayload(req, &in); err != nil {
		return terraform.WorkflowError("INVALID_PAYLOAD", err), nil
	}
	if in.Workspace == "" {
		return required("workspace"), nil
	}
	if err := e.execution.Cancel(in.Workspace); err != nil {
		return fail(err), nil
	}
	return terraform.WorkflowOK(map[string]interface{}{"workspace": in.Workspace, "cancelled": true}), nil
}

// --- state -----------------------------------------------------------------

func (e *engine) handleStateInspect(ctx context.Context, req *plugin.WorkflowRequest) (*plugin.WorkflowResponse, error) {
	var in stateInspectInput
	if err := decodePayload(req, &in); err != nil {
		return terraform.WorkflowError("INVALID_PAYLOAD", err), nil
	}
	if in.Workspace == "" {
		return required("workspace"), nil
	}
	doc, ok := e.state.Get(in.Workspace)
	if !ok {
		return terraform.WorkflowError("STATE_NOT_FOUND", fmt.Errorf("no state for workspace %s", in.Workspace)), nil
	}
	return terraform.WorkflowOK(map[string]interface{}{"workspace": in.Workspace, "state": string(doc)}), nil
}

func (e *engine) handleStateImport(ctx context.Context, req *plugin.WorkflowRequest) (*plugin.WorkflowResponse, error) {
	var in stateImportInput
	if err := decodePayload(req, &in); err != nil {
		return terraform.WorkflowError("INVALID_PAYLOAD", err), nil
	}
	if in.Workspace == "" {
		return required("workspace"), nil
	}
	if in.State == "" {
		return required("state"), nil
	}
	if err := e.state.Put(in.Workspace, []byte(in.State)); err != nil {
		return fail(err), nil
	}
	return terraform.WorkflowOK(map[string]interface{}{"workspace": in.Workspace, "imported": true}), nil
}

// --- module ----------------------------------------------------------------

func (e *engine) handleModuleRegister(ctx context.Context, req *plugin.WorkflowRequest) (*plugin.WorkflowResponse, error) {
	var in moduleInput
	if err := decodePayload(req, &in); err != nil {
		return terraform.WorkflowError("INVALID_PAYLOAD", err), nil
	}
	module, err := e.modules.Register(in.Name, in.Source, in.Version)
	if err != nil {
		return fail(err), nil
	}
	return terraform.WorkflowOK(map[string]interface{}{
		"name": module.Name, "source": module.Source, "version": module.Version,
	}), nil
}

func (e *engine) handleModuleValidate(ctx context.Context, req *plugin.WorkflowRequest) (*plugin.WorkflowResponse, error) {
	var in moduleInput
	if err := decodePayload(req, &in); err != nil {
		return terraform.WorkflowError("INVALID_PAYLOAD", err), nil
	}
	if err := modules.Validate(in.Name, in.Source, in.Version); err != nil {
		return fail(err), nil
	}
	return terraform.WorkflowOK(map[string]interface{}{"valid": true}), nil
}
