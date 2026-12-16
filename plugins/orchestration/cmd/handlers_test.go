package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/horizon/orion/plugins/orchestration/stack"
	"github.com/horizon/orion/sdk/go/plugin"
)

const terraformCmdStub = `#!/bin/sh
if [ -n "$FAKE_TERRAFORM_LOG" ]; then printf '%s\n' "$*" >> "$FAKE_TERRAFORM_LOG"; fi
case "$1" in
  init) if [ -n "$FAKE_TERRAFORM_INIT_ERROR" ]; then exit 1; fi ;;
  apply) if [ -n "$FAKE_TERRAFORM_APPLY_ERROR" ]; then exit 1; fi ;;
  destroy) if [ -n "$FAKE_TERRAFORM_DESTROY_ERROR" ]; then exit 1; fi ;;
  validate) if [ -n "$FAKE_TERRAFORM_VALIDATE_ERROR" ]; then exit 1; fi ;;
  plan) if [ -n "$FAKE_TERRAFORM_PLAN_ERROR" ]; then exit 1; fi ;;
  output) printf '%s' '{"ip":{"value":"10.0.0.5"}}' ;;
esac
exit 0
`

type fakeDriver struct {
	fail    map[string]error
	outputs map[string]interface{}
	calls   []string
}

func (f *fakeDriver) record(operation string) error {
	f.calls = append(f.calls, operation)
	return f.fail[operation]
}

func (f *fakeDriver) Create(context.Context, *stack.Stack, *stack.Template) error {
	return f.record("create")
}

func (f *fakeDriver) Update(context.Context, *stack.Stack, *stack.Template) error {
	return f.record("update")
}

func (f *fakeDriver) Delete(context.Context, *stack.Stack) error { return f.record("delete") }

func (f *fakeDriver) Suspend(context.Context, *stack.Stack) error { return f.record("suspend") }

func (f *fakeDriver) Resume(context.Context, *stack.Stack) error { return f.record("resume") }

func (f *fakeDriver) Check(context.Context, *stack.Stack) error { return f.record("check") }

func (f *fakeDriver) GetOutputs(context.Context, *stack.Stack) (map[string]interface{}, error) {
	if err := f.record("outputs"); err != nil {
		return nil, err
	}
	return f.outputs, nil
}

func (f *fakeDriver) Close() error { return nil }

func resetPluginState(t *testing.T) {
	t.Helper()
	_stacks.Range(func(key, _ interface{}) bool {
		_stacks.Delete(key)
		return true
	})
	oldBackend, oldStateFile := _defaultBackend, _stateFile
	_defaultBackend = "terraform"
	_stateFile = ""
	t.Cleanup(func() {
		_stacks.Range(func(key, _ interface{}) bool {
			_stacks.Delete(key)
			return true
		})
		_defaultBackend, _stateFile = oldBackend, oldStateFile
	})
}

func useFakeTerraformCommand(t *testing.T) {
	t.Helper()
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "terraform"), []byte(terraformCmdStub), 0o755); err != nil {
		t.Fatalf("write fake terraform: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ORION_ORCHESTRATION_WORKDIR", t.TempDir())
}

func request(payload string) *plugin.ResourceRequest {
	return &plugin.ResourceRequest{Payload: []byte(payload)}
}

func decodeResult(t *testing.T, resp *plugin.ResourceResponse) map[string]interface{} {
	t.Helper()
	var result map[string]interface{}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode response result: %v (%s)", err, resp.Result)
	}
	return result
}

func seedStack(id string, swd *stackWithDriver) {
	if swd.st == nil {
		swd.st = &stack.Stack{ID: id, Name: "seed", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	}
	_stacks.Store(id, swd)
}

func TestHandleCreateTerraformSuccess(t *testing.T) {
	resetPluginState(t)
	useFakeTerraformCommand(t)

	payload := `{"name":"demo","tenantId":"tenant-1","projectId":"project-1","templateFormat":"terraform","templateContent":"resource \"null_resource\" \"x\" {}","variables":{"region":"eu"},"backend":"terraform"}`
	resp, err := handleCreate(context.Background(), request(payload))
	if err != nil {
		t.Fatalf("handle create: %v", err)
	}
	if !resp.Success {
		t.Fatalf("create failed: %#v", resp.Error)
	}
	result := decodeResult(t, resp)
	if result["name"] != "demo" || result["tenantId"] != "tenant-1" || result["state"] != string(stack.StackStateCompleted) {
		t.Fatalf("unexpected result: %#v", result)
	}
	id, _ := result["id"].(string)
	if id == "" {
		t.Fatalf("missing stack id: %#v", result)
	}
	value, ok := _stacks.Load(id)
	if !ok {
		t.Fatalf("stack %s not stored", id)
	}
	swd := value.(*stackWithDriver)
	if swd.backend != "terraform" || swd.template == nil || swd.template.Content == "" {
		t.Fatalf("unexpected stack state: %#v", swd)
	}
	if len(swd.events) < 2 || swd.events[0].Status != "RUNNING" || swd.events[len(swd.events)-1].Status != "COMPLETED" {
		t.Fatalf("unexpected events: %#v", swd.events)
	}
	if swd.st.CompletedAt == nil {
		t.Fatal("completedAt must be set")
	}
}

func TestHandleCreateErrors(t *testing.T) {
	t.Run("invalid payload", func(t *testing.T) {
		resetPluginState(t)
		resp, _ := handleCreate(context.Background(), request("{"))
		if resp.Success {
			t.Fatal("expected failure")
		}
	})
	t.Run("missing name", func(t *testing.T) {
		resetPluginState(t)
		resp, _ := handleCreate(context.Background(), request(`{"templateFormat":"terraform"}`))
		if resp.Success || !strings.Contains(resp.Error.Message, "name is required") {
			t.Fatalf("unexpected response: %#v", resp.Error)
		}
	})
	t.Run("invalid declarative template", func(t *testing.T) {
		resetPluginState(t)
		resp, _ := handleCreate(context.Background(), request(`{"name":"demo","templateFormat":"heat","templateContent":"resources:\n  a:\n    type: t\n    depends_on: [missing]\n"}`))
		if resp.Success || !strings.Contains(resp.Error.Message, "unknown resource") {
			t.Fatalf("unexpected response: %#v", resp.Error)
		}
	})
	t.Run("unsupported backend", func(t *testing.T) {
		resetPluginState(t)
		resp, _ := handleCreate(context.Background(), request(`{"name":"demo","backend":"pulumi","templateFormat":"terraform"}`))
		if resp.Success || !strings.Contains(resp.Error.Message, "failed to create driver") {
			t.Fatalf("unexpected response: %#v", resp.Error)
		}
	})
	t.Run("driver failure", func(t *testing.T) {
		resetPluginState(t)
		useFakeTerraformCommand(t)
		t.Setenv("FAKE_TERRAFORM_APPLY_ERROR", "1")
		resp, _ := handleCreate(context.Background(), request(`{"name":"demo","backend":"terraform","templateFormat":"terraform","templateContent":"#","tenantId":"tenant-1"}`))
		if resp.Success || !strings.Contains(resp.Error.Message, "terraform apply failed") {
			t.Fatalf("unexpected response: %#v", resp.Error)
		}
		found := false
		_stacks.Range(func(_, value interface{}) bool {
			swd := value.(*stackWithDriver)
			if swd.st.State == stack.StackStateFailed && swd.st.Error != "" {
				found = true
			}
			return true
		})
		if !found {
			t.Fatal("failed stack must be persisted with its error")
		}
	})
	t.Run("state persist failure", func(t *testing.T) {
		resetPluginState(t)
		useFakeTerraformCommand(t)
		file := filepath.Join(t.TempDir(), "state-file")
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatalf("write file: %v", err)
		}
		_stateFile = filepath.Join(file, "state.json")
		resp, _ := handleCreate(context.Background(), request(`{"name":"demo","backend":"terraform","templateFormat":"terraform","templateContent":"#"}`))
		if resp.Success {
			t.Fatal("expected persist failure")
		}
	})
}

func TestHandleGet(t *testing.T) {
	resetPluginState(t)
	seedStack("stack-1", &stackWithDriver{st: &stack.Stack{ID: "stack-1", Name: "demo", CreatedAt: time.Now(), UpdatedAt: time.Now()}})

	resp, _ := handleGet(context.Background(), request(`{"id":"stack-1"}`))
	if !resp.Success {
		t.Fatalf("get failed: %#v", resp.Error)
	}
	if decodeResult(t, resp)["name"] != "demo" {
		t.Fatalf("unexpected result: %s", resp.Result)
	}

	cases := []struct{ payload, want string }{
		{"{", "unexpected end"},
		{`{}`, "id is required"},
		{`{"id":"missing"}`, "stack not found"},
	}
	for _, tc := range cases {
		resp, _ := handleGet(context.Background(), request(tc.payload))
		if resp.Success || !strings.Contains(resp.Error.Message, tc.want) {
			t.Fatalf("payload %s: unexpected response %#v", tc.payload, resp.Error)
		}
	}
}

func TestHandleDelete(t *testing.T) {
	resetPluginState(t)
	drv := &fakeDriver{}
	seedStack("stack-1", &stackWithDriver{st: &stack.Stack{ID: "stack-1"}, drv: drv})

	resp, _ := handleDelete(context.Background(), request(`{"id":"stack-1"}`))
	if !resp.Success {
		t.Fatalf("delete failed: %#v", resp.Error)
	}
	if _, ok := _stacks.Load("stack-1"); ok {
		t.Fatal("stack must be removed")
	}
	if len(drv.calls) != 1 || drv.calls[0] != "delete" {
		t.Fatalf("unexpected driver calls: %#v", drv.calls)
	}

	drv = &fakeDriver{fail: map[string]error{"delete": fmt.Errorf("boom")}}
	seedStack("stack-2", &stackWithDriver{st: &stack.Stack{ID: "stack-2"}, drv: drv})
	resp, _ = handleDelete(context.Background(), request(`{"id":"stack-2"}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "boom") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
	value, ok := _stacks.Load("stack-2")
	if !ok || value.(*stackWithDriver).st.State != stack.StackStateFailed {
		t.Fatal("failed delete must keep the stack in failed state")
	}

	for _, tc := range []struct{ payload, want string }{
		{"{", "unexpected"},
		{`{}`, "id is required"},
		{`{"id":"missing"}`, "stack not found"},
	} {
		resp, _ := handleDelete(context.Background(), request(tc.payload))
		if resp.Success || !strings.Contains(resp.Error.Message, tc.want) {
			t.Fatalf("payload %s: unexpected response %#v", tc.payload, resp.Error)
		}
	}
}

func TestHandleUpdate(t *testing.T) {
	resetPluginState(t)
	drv := &fakeDriver{}
	seedStack("stack-1", &stackWithDriver{
		st:       &stack.Stack{ID: "stack-1", Variables: map[string]interface{}{"old": true}},
		drv:      drv,
		template: &stack.Template{Format: "heat", Content: "resources:\n  a:\n    type: t\n"},
	})

	resp, _ := handleUpdate(context.Background(), request(`{"id":"stack-1","templateContent":"resources:\n  b:\n    type: t\n","variables":{"region":"eu"}}`))
	if !resp.Success {
		t.Fatalf("update failed: %#v", resp.Error)
	}
	value, _ := _stacks.Load("stack-1")
	swd := value.(*stackWithDriver)
	if swd.template.Content != "resources:\n  b:\n    type: t\n" || swd.previousTemplate == nil || swd.previousTemplate.Content == "" {
		t.Fatalf("template history not tracked: %#v", swd)
	}
	if swd.st.State != stack.StackStateRunning || swd.st.CompletedAt == nil {
		t.Fatalf("unexpected state: %#v", swd.st)
	}

	resp, _ = handleUpdate(context.Background(), request(`{"id":"stack-1","variables":{"region":"us"}}`))
	if !resp.Success {
		t.Fatalf("update without template failed: %#v", resp.Error)
	}

	drv.fail = map[string]error{"update": fmt.Errorf("boom")}
	resp, _ = handleUpdate(context.Background(), request(`{"id":"stack-1"}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "boom") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
	value, _ = _stacks.Load("stack-1")
	if value.(*stackWithDriver).st.State != stack.StackStateFailed {
		t.Fatal("failed update must mark the stack failed")
	}

	for _, tc := range []struct{ payload, want string }{
		{"{", "unexpected"},
		{`{}`, "id is required"},
		{`{"id":"missing"}`, "stack not found"},
	} {
		resp, _ := handleUpdate(context.Background(), request(tc.payload))
		if resp.Success || !strings.Contains(resp.Error.Message, tc.want) {
			t.Fatalf("payload %s: unexpected response %#v", tc.payload, resp.Error)
		}
	}
}

func TestHandleUpdatePersistFailure(t *testing.T) {
	resetPluginState(t)
	file := filepath.Join(t.TempDir(), "state-file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	_stateFile = filepath.Join(file, "state.json")
	seedStack("stack-1", &stackWithDriver{st: &stack.Stack{ID: "stack-1"}, drv: &fakeDriver{}})
	resp, _ := handleUpdate(context.Background(), request(`{"id":"stack-1"}`))
	if resp.Success {
		t.Fatal("expected persist failure")
	}
}

func TestHandleSuspendResume(t *testing.T) {
	resetPluginState(t)
	seedStack("stack-1", &stackWithDriver{st: &stack.Stack{ID: "stack-1"}, drv: &fakeDriver{}})

	resp, _ := handleSuspend(context.Background(), request(`{"id":"stack-1"}`))
	if !resp.Success {
		t.Fatalf("suspend failed: %#v", resp.Error)
	}
	value, _ := _stacks.Load("stack-1")
	if value.(*stackWithDriver).st.State != stack.StackStateSuspended {
		t.Fatal("suspend must mark the stack suspended")
	}

	resp, _ = handleResume(context.Background(), request(`{"id":"stack-1"}`))
	if !resp.Success {
		t.Fatalf("resume failed: %#v", resp.Error)
	}
	value, _ = _stacks.Load("stack-1")
	if value.(*stackWithDriver).st.State != stack.StackStateCompleted {
		t.Fatal("resume must mark the stack completed")
	}

	for _, handler := range []struct {
		name string
		fn   func(context.Context, *plugin.ResourceRequest) (*plugin.ResourceResponse, error)
		op   string
	}{{"suspend", handleSuspend, "suspend"}, {"resume", handleResume, "resume"}} {
		drv := &fakeDriver{fail: map[string]error{handler.op: fmt.Errorf("boom")}}
		seedStack("stack-fail-"+handler.op, &stackWithDriver{st: &stack.Stack{ID: "stack-fail-" + handler.op}, drv: drv})
		resp, _ := handler.fn(context.Background(), request(`{"id":"stack-fail-`+handler.op+`"}`))
		if resp.Success || !strings.Contains(resp.Error.Message, "boom") {
			t.Fatalf("%s: unexpected response %#v", handler.name, resp.Error)
		}
		value, _ := _stacks.Load("stack-fail-" + handler.op)
		if value.(*stackWithDriver).st.State != stack.StackStateFailed {
			t.Fatalf("%s: state must be failed", handler.name)
		}
		resp, _ = handler.fn(context.Background(), request(`{}`))
		if resp.Success || !strings.Contains(resp.Error.Message, "id is required") {
			t.Fatalf("%s: unexpected response %#v", handler.name, resp.Error)
		}
		resp, _ = handler.fn(context.Background(), request(`{"id":"missing"}`))
		if resp.Success || !strings.Contains(resp.Error.Message, "stack not found") {
			t.Fatalf("%s: unexpected response %#v", handler.name, resp.Error)
		}
	}
}

func TestHandleCheck(t *testing.T) {
	resetPluginState(t)
	seedStack("stack-1", &stackWithDriver{st: &stack.Stack{ID: "stack-1"}, drv: &fakeDriver{}})
	resp, _ := handleCheck(context.Background(), request(`{"id":"stack-1"}`))
	if !resp.Success {
		t.Fatalf("check failed: %#v", resp.Error)
	}
	if decodeResult(t, resp)["status"] != "valid" {
		t.Fatalf("unexpected result: %s", resp.Result)
	}

	seedStack("stack-2", &stackWithDriver{st: &stack.Stack{ID: "stack-2"}, drv: &fakeDriver{fail: map[string]error{"check": fmt.Errorf("boom")}}})
	resp, _ = handleCheck(context.Background(), request(`{"id":"stack-2"}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "boom") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
	resp, _ = handleCheck(context.Background(), request(`{}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "id is required") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
	resp, _ = handleCheck(context.Background(), request(`{"id":"missing"}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "stack not found") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
}

func TestHandleList(t *testing.T) {
	resetPluginState(t)
	now := time.Now()
	seedStack("stack-1", &stackWithDriver{st: &stack.Stack{ID: "stack-1", Name: "one", TenantID: "tenant-a", CreatedAt: now, UpdatedAt: now}})
	seedStack("stack-2", &stackWithDriver{st: &stack.Stack{ID: "stack-2", Name: "two", TenantID: "tenant-b", CreatedAt: now, UpdatedAt: now}})

	resp, _ := handleList(context.Background(), &plugin.ResourceRequest{Payload: nil})
	if !resp.Success {
		t.Fatalf("list failed: %#v", resp.Error)
	}
	result := decodeResult(t, resp)
	if result["total"] != float64(2) {
		t.Fatalf("unexpected total: %#v", result)
	}

	resp, _ = handleList(context.Background(), request(`{"tenantId":"tenant-b"}`))
	result = decodeResult(t, resp)
	items := result["items"].([]interface{})
	if len(items) != 1 || items[0].(map[string]interface{})["name"] != "two" {
		t.Fatalf("tenant filter not applied: %#v", items)
	}
}

func TestHandlePreview(t *testing.T) {
	resetPluginState(t)
	seedStack("stack-1", &stackWithDriver{
		st:       &stack.Stack{ID: "stack-1"},
		drv:      &fakeDriver{},
		template: &stack.Template{Format: "heat", Content: "resources:\n  a:\n    type: t\n"},
		backend:  "terraform",
	})
	resp, _ := handlePreview(context.Background(), request(`{"id":"stack-1"}`))
	if !resp.Success {
		t.Fatalf("preview failed: %#v", resp.Error)
	}
	if decodeResult(t, resp)["status"] != "valid" {
		t.Fatalf("unexpected result: %s", resp.Result)
	}

	seedStack("stack-2", &stackWithDriver{
		st:       &stack.Stack{ID: "stack-2"},
		drv:      &fakeDriver{},
		template: &stack.Template{Content: "outputs: {}"},
		backend:  "orion",
	})
	resp, _ = handlePreview(context.Background(), request(`{"id":"stack-2"}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "resources") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}

	seedStack("stack-3", &stackWithDriver{
		st:       &stack.Stack{ID: "stack-3"},
		drv:      &fakeDriver{fail: map[string]error{"check": fmt.Errorf("boom")}},
		template: &stack.Template{Content: "resources:\n  a:\n    type: t\n"},
		backend:  "orion",
	})
	resp, _ = handlePreview(context.Background(), request(`{"id":"stack-3"}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "boom") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}

	resp, _ = handlePreview(context.Background(), request(`{}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "id is required") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
	resp, _ = handlePreview(context.Background(), request(`{"id":"missing"}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "stack not found") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
}

func TestHandleValidateTemplate(t *testing.T) {
	resp, _ := handleValidateTemplate(context.Background(), request("{"))
	if resp.Success {
		t.Fatal("expected failure for invalid payload")
	}
	resp, _ = handleValidateTemplate(context.Background(), request(`{"format":"heat","content":"resources:\n  net:\n    type: Orion::Network\n"}`))
	if !resp.Success {
		t.Fatalf("valid heat template rejected: %#v", resp.Error)
	}
	resp, _ = handleValidateTemplate(context.Background(), request(`{"format":"yaml","content":"resources:\n  net:\n    type: Orion::Network\n    depends_on: [missing]\n"}`))
	if resp.Success {
		t.Fatal("unknown dependency must be rejected")
	}
	resp, _ = handleValidateTemplate(context.Background(), request(`{"format":"terraform","content":"resource \"x\" \"y\" {}"}`))
	if !resp.Success {
		t.Fatalf("terraform content should pass through: %#v", resp.Error)
	}
}

func TestHandleRollback(t *testing.T) {
	resetPluginState(t)
	drv := &fakeDriver{}
	seedStack("stack-1", &stackWithDriver{
		st:               &stack.Stack{ID: "stack-1"},
		drv:              drv,
		template:         &stack.Template{Content: "resources:\n  b:\n    type: t\n"},
		previousTemplate: &stack.Template{Content: "resources:\n  a:\n    type: t\n"},
	})
	resp, _ := handleRollback(context.Background(), request(`{"id":"stack-1"}`))
	if !resp.Success {
		t.Fatalf("rollback failed: %#v", resp.Error)
	}
	value, _ := _stacks.Load("stack-1")
	swd := value.(*stackWithDriver)
	if swd.template.Content != "resources:\n  a:\n    type: t\n" || swd.previousTemplate.Content != "resources:\n  b:\n    type: t\n" {
		t.Fatalf("rollback must swap templates: %#v", swd)
	}
	if swd.st.State != stack.StackStateCompleted {
		t.Fatalf("unexpected state: %s", swd.st.State)
	}

	seedStack("stack-2", &stackWithDriver{st: &stack.Stack{ID: "stack-2"}, drv: &fakeDriver{}})
	resp, _ = handleRollback(context.Background(), request(`{"id":"stack-2"}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "no previous template") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}

	seedStack("stack-3", &stackWithDriver{
		st:               &stack.Stack{ID: "stack-3"},
		drv:              &fakeDriver{fail: map[string]error{"update": fmt.Errorf("boom")}},
		previousTemplate: &stack.Template{Content: "resources:\n  a:\n    type: t\n"},
	})
	resp, _ = handleRollback(context.Background(), request(`{"id":"stack-3"}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "boom") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
	resp, _ = handleRollback(context.Background(), request(`{}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "id is required") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
	resp, _ = handleRollback(context.Background(), request(`{"id":"missing"}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "stack not found") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
}

func TestHandleEventsAndOutputs(t *testing.T) {
	resetPluginState(t)
	swd := &stackWithDriver{st: &stack.Stack{ID: "stack-1"}, drv: &fakeDriver{outputs: map[string]interface{}{"ip": "10.0.0.7"}}}
	swd.addEvent("create", "COMPLETED", "done")
	seedStack("stack-1", swd)

	resp, _ := handleEvents(context.Background(), request(`{"id":"stack-1"}`))
	if !resp.Success {
		t.Fatalf("events failed: %#v", resp.Error)
	}
	result := decodeResult(t, resp)
	if result["total"] != float64(1) {
		t.Fatalf("unexpected events: %#v", result)
	}

	resp, _ = handleOutputs(context.Background(), request(`{"id":"stack-1"}`))
	if !resp.Success || decodeResult(t, resp)["ip"] != "10.0.0.7" {
		t.Fatalf("unexpected outputs: %#v %s", resp.Error, resp.Result)
	}

	for _, handler := range []struct {
		name string
		fn   func(context.Context, *plugin.ResourceRequest) (*plugin.ResourceResponse, error)
	}{{"events", handleEvents}, {"outputs", handleOutputs}} {
		if resp, _ := handler.fn(context.Background(), request("{")); resp.Success {
			t.Fatalf("%s: expected failure for invalid payload", handler.name)
		}
		if resp, _ := handler.fn(context.Background(), request(`{}`)); resp.Success || !strings.Contains(resp.Error.Message, "id is required") {
			t.Fatalf("%s: unexpected response %#v", handler.name, resp.Error)
		}
		if resp, _ := handler.fn(context.Background(), request(`{"id":"missing"}`)); resp.Success || !strings.Contains(resp.Error.Message, "stack not found") {
			t.Fatalf("%s: unexpected response %#v", handler.name, resp.Error)
		}
	}

	seedStack("stack-2", &stackWithDriver{st: &stack.Stack{ID: "stack-2"}, drv: &fakeDriver{fail: map[string]error{"outputs": fmt.Errorf("boom")}}})
	resp, _ = handleOutputs(context.Background(), request(`{"id":"stack-2"}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "boom") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
}

func TestValidateDeclarativeTemplateVariants(t *testing.T) {
	cases := []struct {
		name    string
		format  string
		content string
		wantErr string
	}{
		{"empty content", "heat", "", ""},
		{"terraform content", "terraform", "invalid: [", ""},
		{"invalid yaml", "yaml", "resources: [", "invalid declarative template"},
		{"resources missing", "heat", "outputs: {}", "template resources must be an object"},
		{"resources not object", "yml", "resources: [a]", "template resources must be an object"},
		{"resource not object", "heat", "resources:\n  a: 1\n", "resource a must be an object"},
		{"resource without type", "heat", "resources:\n  a: {}\n", "resource a has no type"},
		{"invalid dependency", "heat", "resources:\n  a:\n    type: t\n    depends_on: [1]\n", "invalid dependency"},
		{"unknown dependency", "heat", "resources:\n  a:\n    type: t\n    depends_on: [b]\n", "unknown resource b"},
		{"capitalized keys", "heat", "Resources:\n  net:\n    Type: Orion::Network\n  sub:\n    Type: Orion::Subnet\n    DependsOn: net\n", ""},
		{"string dependency", "heat", "resources:\n  net:\n    type: t\n  sub:\n    type: t\n    depends_on: net\n", ""},
		{"cycle", "heat", "resources:\n  a:\n    type: t\n    depends_on: [b]\n  b:\n    type: t\n    depends_on: [a]\n", "cycle"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateDeclarativeTemplate(tc.format, tc.content)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestLoadStacksPaths(t *testing.T) {
	t.Run("no state file configured", func(t *testing.T) {
		resetPluginState(t)
		if err := loadStacks(); err != nil {
			t.Fatalf("load: %v", err)
		}
	})
	t.Run("missing state file", func(t *testing.T) {
		resetPluginState(t)
		_stateFile = filepath.Join(t.TempDir(), "absent.json")
		if err := loadStacks(); err != nil {
			t.Fatalf("load: %v", err)
		}
	})
	t.Run("invalid state", func(t *testing.T) {
		resetPluginState(t)
		_stateFile = filepath.Join(t.TempDir(), "state.json")
		if err := os.WriteFile(_stateFile, []byte("not-json"), 0o600); err != nil {
			t.Fatalf("write state: %v", err)
		}
		if err := loadStacks(); err == nil || !strings.Contains(err.Error(), "decode orchestration state") {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	t.Run("state path is a directory", func(t *testing.T) {
		resetPluginState(t)
		_stateFile = t.TempDir()
		if err := loadStacks(); err == nil {
			t.Fatal("expected read error")
		}
	})
	t.Run("skips entries without stack id", func(t *testing.T) {
		resetPluginState(t)
		_stateFile = filepath.Join(t.TempDir(), "state.json")
		payload := `[{"backend":"terraform"},{"stack":{"id":""}}]`
		if err := os.WriteFile(_stateFile, []byte(payload), 0o600); err != nil {
			t.Fatalf("write state: %v", err)
		}
		if err := loadStacks(); err != nil {
			t.Fatalf("load: %v", err)
		}
		count := 0
		_stacks.Range(func(_, _ interface{}) bool {
			count++
			return true
		})
		if count != 0 {
			t.Fatalf("expected no stacks, got %d", count)
		}
	})
	t.Run("restores stacks", func(t *testing.T) {
		resetPluginState(t)
		useFakeTerraformCommand(t)
		_stateFile = filepath.Join(t.TempDir(), "state.json")
		st := &stack.Stack{ID: "stack-1", Name: "demo", CreatedAt: time.Now(), UpdatedAt: time.Now()}
		item := persistedStack{
			Stack:            st,
			Backend:          "terraform",
			Template:         &stack.Template{Content: "#"},
			PreviousTemplate: &stack.Template{Content: "# old"},
			Events:           []stack.Event{{ID: "event-1", StackID: st.ID, Action: "create", Status: "COMPLETED"}},
		}
		payload, err := json.Marshal([]persistedStack{item})
		if err != nil {
			t.Fatalf("marshal state: %v", err)
		}
		if err := os.WriteFile(_stateFile, payload, 0o600); err != nil {
			t.Fatalf("write state: %v", err)
		}
		if err := loadStacks(); err != nil {
			t.Fatalf("load: %v", err)
		}
		value, ok := _stacks.Load("stack-1")
		if !ok {
			t.Fatal("stack not restored")
		}
		swd := value.(*stackWithDriver)
		if swd.backend != "terraform" || swd.template == nil || swd.previousTemplate == nil || len(swd.events) != 1 {
			t.Fatalf("unexpected restored stack: %#v", swd)
		}
		if swd.drv == nil {
			t.Fatal("driver not restored")
		}
	})
	t.Run("default backend for legacy state", func(t *testing.T) {
		resetPluginState(t)
		useFakeTerraformCommand(t)
		_stateFile = filepath.Join(t.TempDir(), "state.json")
		payload := `[{"stack":{"id":"legacy","name":"legacy"}}]`
		if err := os.WriteFile(_stateFile, []byte(payload), 0o600); err != nil {
			t.Fatalf("write state: %v", err)
		}
		if err := loadStacks(); err != nil {
			t.Fatalf("load: %v", err)
		}
		value, ok := _stacks.Load("legacy")
		if !ok || value.(*stackWithDriver).backend != "terraform" {
			t.Fatalf("default backend not applied: %#v", value)
		}
	})
	t.Run("unsupported backend in state", func(t *testing.T) {
		resetPluginState(t)
		_stateFile = filepath.Join(t.TempDir(), "state.json")
		payload := `[{"backend":"pulumi","stack":{"id":"stack-1"}}]`
		if err := os.WriteFile(_stateFile, []byte(payload), 0o600); err != nil {
			t.Fatalf("write state: %v", err)
		}
		if err := loadStacks(); err == nil || !strings.Contains(err.Error(), "restore stack stack-1") {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestPersistStacksRoundTrip(t *testing.T) {
	resetPluginState(t)
	useFakeTerraformCommand(t)
	_stateFile = filepath.Join(t.TempDir(), "nested", "state.json")

	swd := &stackWithDriver{
		st:               &stack.Stack{ID: "stack-1", Name: "demo", Variables: map[string]interface{}{"region": "eu"}, Outputs: map[string]interface{}{"ip": "10.0.0.1"}, CreatedAt: time.Now(), UpdatedAt: time.Now()},
		drv:              &fakeDriver{},
		template:         &stack.Template{Content: "#"},
		previousTemplate: &stack.Template{Content: "# old"},
		backend:          "terraform",
	}
	swd.addEvent("create", "COMPLETED", "done")
	seedStack("stack-1", swd)

	if err := persistStacks(); err != nil {
		t.Fatalf("persist: %v", err)
	}
	info, err := os.Stat(_stateFile)
	if err != nil {
		t.Fatalf("stat state file: %v", err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("unexpected state file mode: %v", info.Mode().Perm())
	}

	_stacks.Range(func(key, _ interface{}) bool {
		_stacks.Delete(key)
		return true
	})
	if err := loadStacks(); err != nil {
		t.Fatalf("load: %v", err)
	}
	value, ok := _stacks.Load("stack-1")
	if !ok {
		t.Fatal("stack not restored")
	}
	restored := value.(*stackWithDriver).st
	if restored.Variables["region"] != "eu" || restored.Outputs["ip"] != "10.0.0.1" {
		t.Fatalf("unexpected restored stack: %#v", restored)
	}
}

func TestPersistStacksErrors(t *testing.T) {
	resetPluginState(t)
	if err := persistStacks(); err != nil {
		t.Fatalf("persist without state file: %v", err)
	}

	file := filepath.Join(t.TempDir(), "state-file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	_stateFile = filepath.Join(file, "state.json")
	if err := persistStacks(); err == nil {
		t.Fatal("expected persist error")
	}
}

func TestCloneStackAndGetString(t *testing.T) {
	if cloneStack(nil) != nil {
		t.Fatal("clone of nil must be nil")
	}
	original := &stack.Stack{
		ID:        "stack-1",
		Variables: map[string]interface{}{"region": "eu"},
		Outputs:   map[string]interface{}{"ip": "10.0.0.1"},
	}
	cloned := cloneStack(original)
	cloned.Variables["region"] = "us"
	cloned.Outputs["ip"] = "10.0.0.2"
	if original.Variables["region"] != "eu" || original.Outputs["ip"] != "10.0.0.1" {
		t.Fatal("clone must deep-copy maps")
	}
	empty := cloneStack(&stack.Stack{ID: "stack-2"})
	if empty.Variables != nil || empty.Outputs != nil {
		t.Fatalf("unexpected cloned maps: %#v", empty)
	}

	values := map[string]interface{}{"name": "demo", "count": 2}
	if got := getString(values, "name"); got != "demo" {
		t.Fatalf("unexpected getString: %q", got)
	}
	if got := getString(values, "count"); got != "" {
		t.Fatalf("non-string value must be empty: %q", got)
	}
	if got := getString(values, "missing"); got != "" {
		t.Fatalf("missing value must be empty: %q", got)
	}
}
