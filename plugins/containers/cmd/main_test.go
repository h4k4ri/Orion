package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/horizon/orion/plugins/containers/container"
	"github.com/horizon/orion/plugins/containers/driver"
	"github.com/horizon/orion/sdk/go/plugin"
)

type fakeDriver struct {
	containers []container.Container
	container  *container.Container
	images     []container.Image
	logs       string
	output     string
	err        error

	createCalls int
	getCalls    int
	calls       []string
	lastCreate  *container.CreateContainerInput
	lastStop    int
	lastLogs    driver.LogsOptions
	lastList    driver.ListOptions
}

var _ driver.Driver = (*fakeDriver)(nil)

func (f *fakeDriver) ListContainers(_ context.Context, opts driver.ListOptions) ([]container.Container, error) {
	f.calls = append(f.calls, "list")
	f.lastList = opts
	return f.containers, f.err
}

func (f *fakeDriver) GetContainer(_ context.Context, id string) (*container.Container, error) {
	f.calls = append(f.calls, "get:"+id)
	f.getCalls++
	return f.container, f.err
}

func (f *fakeDriver) CreateContainer(_ context.Context, input *container.CreateContainerInput) (*container.Container, error) {
	f.calls = append(f.calls, "create")
	f.createCalls++
	f.lastCreate = input
	return f.container, f.err
}

func (f *fakeDriver) StartContainer(_ context.Context, id string) error {
	f.calls = append(f.calls, "start:"+id)
	return f.err
}

func (f *fakeDriver) StopContainer(_ context.Context, id string, timeout int) error {
	f.calls = append(f.calls, "stop:"+id)
	f.lastStop = timeout
	return f.err
}

func (f *fakeDriver) DeleteContainer(_ context.Context, id string) error {
	f.calls = append(f.calls, "delete:"+id)
	return f.err
}

func (f *fakeDriver) LogsContainer(_ context.Context, id string, opts driver.LogsOptions) (string, error) {
	f.calls = append(f.calls, "logs:"+id)
	f.lastLogs = opts
	return f.logs, f.err
}

func (f *fakeDriver) ExecContainer(_ context.Context, id string, cmd []string) (string, error) {
	f.calls = append(f.calls, "exec:"+id+" "+strings.Join(cmd, " "))
	return f.output, f.err
}

func (f *fakeDriver) ListImages(_ context.Context, opts driver.ListOptions) ([]container.Image, error) {
	f.calls = append(f.calls, "images")
	f.lastList = opts
	return f.images, f.err
}

func (f *fakeDriver) PullImage(_ context.Context, ref string) error {
	f.calls = append(f.calls, "pull:"+ref)
	return f.err
}

func (f *fakeDriver) DeleteImage(_ context.Context, ref string) error {
	f.calls = append(f.calls, "delete-image:"+ref)
	return f.err
}

func (f *fakeDriver) Close() error { return nil }

func installFakeDriver(t *testing.T, fake *fakeDriver) {
	t.Helper()
	previous := _driver
	_driver = fake
	_containers = sync.Map{}
	_images = sync.Map{}
	t.Cleanup(func() {
		_driver = previous
		_containers = sync.Map{}
		_images = sync.Map{}
	})
}

func resourceRequest(payload string) *plugin.ResourceRequest {
	return &plugin.ResourceRequest{Payload: []byte(payload)}
}

func requireSuccess(t *testing.T, resp *plugin.ResourceResponse) map[string]interface{} {
	t.Helper()
	if !resp.Success || resp.Error != nil {
		t.Fatalf("expected success, got error %+v", resp.Error)
	}
	var result map[string]interface{}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode result %q: %v", string(resp.Result), err)
	}
	return result
}

func requireFailure(t *testing.T, resp *plugin.ResourceResponse, message string) {
	t.Helper()
	if resp.Success || resp.Error == nil {
		t.Fatalf("expected failure, got success=%v", resp.Success)
	}
	if resp.Error.Code != "OPERATION_FAILED" {
		t.Fatalf("error code = %q, want OPERATION_FAILED", resp.Error.Code)
	}
	if !strings.Contains(resp.Error.Message, message) {
		t.Fatalf("error message = %q, want it to contain %q", resp.Error.Message, message)
	}
}

func TestHandleCreate(t *testing.T) {
	fake := &fakeDriver{container: &container.Container{ID: "c-1", Name: "web", Image: "nginx:1", State: container.ContainerStateCreated}}
	installFakeDriver(t, fake)

	resp, err := handleCreate(context.Background(), resourceRequest(`{"name":"web","image":"nginx:1"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	result := requireSuccess(t, resp)
	if result["id"] != "c-1" || result["name"] != "web" {
		t.Fatalf("unexpected result: %v", result)
	}
	if fake.lastCreate == nil || fake.lastCreate.Name != "web" || fake.lastCreate.Image != "nginx:1" {
		t.Fatalf("driver input = %+v, want payload", fake.lastCreate)
	}
	stored, ok := _containers.Load("c-1")
	if !ok {
		t.Fatal("created container not cached")
	}
	if stored.(*container.Container).Image != "nginx:1" {
		t.Fatalf("cached container = %+v", stored)
	}
}

func TestHandleCreateGeneratesName(t *testing.T) {
	fake := &fakeDriver{container: &container.Container{ID: "c-1"}}
	installFakeDriver(t, fake)

	resp, _ := handleCreate(context.Background(), resourceRequest(`{"image":"busybox:1"}`))
	requireSuccess(t, resp)
	if fake.lastCreate.Name == "" || !strings.HasPrefix(fake.lastCreate.Name, "container-") {
		t.Fatalf("generated name = %q, want container- prefix", fake.lastCreate.Name)
	}
	if len(fake.lastCreate.Name) != len("container-")+8 {
		t.Fatalf("generated name = %q, want 8 character suffix", fake.lastCreate.Name)
	}
}

func TestHandleCreateErrors(t *testing.T) {
	fake := &fakeDriver{err: errors.New("runtime unavailable")}
	installFakeDriver(t, fake)

	resp, _ := handleCreate(context.Background(), resourceRequest(`{"name":"web","image":"nginx"}`))
	requireFailure(t, resp, "runtime unavailable")

	resp, _ = handleCreate(context.Background(), resourceRequest(`{`))
	requireFailure(t, resp, "unexpected end of JSON input")
}

func TestHandleGetCachedContainer(t *testing.T) {
	fake := &fakeDriver{container: &container.Container{ID: "c-1", Name: "web"}}
	installFakeDriver(t, fake)

	if resp, _ := handleCreate(context.Background(), resourceRequest(`{"name":"web","image":"nginx"}`)); !resp.Success {
		t.Fatalf("create failed: %+v", resp.Error)
	}
	fake.err = errors.New("driver must not be called for cached containers")

	resp, _ := handleGet(context.Background(), resourceRequest(`{"id":"c-1"}`))
	result := requireSuccess(t, resp)
	if result["id"] != "c-1" {
		t.Fatalf("unexpected result: %v", result)
	}
	if fake.getCalls != 0 {
		t.Fatalf("driver GetContainer calls = %d, want 0", fake.getCalls)
	}
}

func TestHandleGetFromDriver(t *testing.T) {
	fake := &fakeDriver{container: &container.Container{ID: "c-2", Name: "db"}}
	installFakeDriver(t, fake)

	resp, _ := handleGet(context.Background(), resourceRequest(`{"id":"c-2"}`))
	result := requireSuccess(t, resp)
	if result["id"] != "c-2" || result["name"] != "db" {
		t.Fatalf("unexpected result: %v", result)
	}
	if len(fake.calls) != 1 || fake.calls[0] != "get:c-2" {
		t.Fatalf("calls = %v, want driver lookup", fake.calls)
	}
}

func TestHandleGetErrors(t *testing.T) {
	fake := &fakeDriver{err: errors.New("not found")}
	installFakeDriver(t, fake)

	resp, _ := handleGet(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "id is required")

	resp, _ = handleGet(context.Background(), resourceRequest(`{"id":"missing"}`))
	requireFailure(t, resp, "not found")
}

func TestHandleDelete(t *testing.T) {
	fake := &fakeDriver{container: &container.Container{ID: "c-1"}}
	installFakeDriver(t, fake)
	_containers.Store("c-1", &container.Container{ID: "c-1"})

	resp, _ := handleDelete(context.Background(), resourceRequest(`{"id":"c-1"}`))
	result := requireSuccess(t, resp)
	if result["status"] != "deleted" || result["id"] != "c-1" {
		t.Fatalf("unexpected result: %v", result)
	}
	if _, ok := _containers.Load("c-1"); ok {
		t.Fatal("deleted container still cached")
	}
	if len(fake.calls) != 1 || fake.calls[0] != "delete:c-1" {
		t.Fatalf("calls = %v, want driver delete", fake.calls)
	}
}

func TestHandleDeleteErrors(t *testing.T) {
	fake := &fakeDriver{err: errors.New("busy")}
	installFakeDriver(t, fake)

	resp, _ := handleDelete(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "id is required")

	resp, _ = handleDelete(context.Background(), resourceRequest(`{"id":"c-1"}`))
	requireFailure(t, resp, "busy")
}

func TestHandleStart(t *testing.T) {
	fake := &fakeDriver{}
	installFakeDriver(t, fake)

	resp, _ := handleStart(context.Background(), resourceRequest(`{"id":"c-1"}`))
	result := requireSuccess(t, resp)
	if result["status"] != "started" {
		t.Fatalf("unexpected result: %v", result)
	}
	if len(fake.calls) != 1 || fake.calls[0] != "start:c-1" {
		t.Fatalf("calls = %v, want driver start", fake.calls)
	}
}

func TestHandleStartErrors(t *testing.T) {
	fake := &fakeDriver{err: errors.New("already running")}
	installFakeDriver(t, fake)

	resp, _ := handleStart(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "id is required")

	resp, _ = handleStart(context.Background(), resourceRequest(`{"id":"c-1"}`))
	requireFailure(t, resp, "already running")
}

func TestHandleStop(t *testing.T) {
	fake := &fakeDriver{}
	installFakeDriver(t, fake)

	resp, _ := handleStop(context.Background(), resourceRequest(`{"id":"c-1","timeout":10}`))
	result := requireSuccess(t, resp)
	if result["status"] != "stopped" {
		t.Fatalf("unexpected result: %v", result)
	}
	if fake.lastStop != 10 {
		t.Fatalf("timeout = %d, want 10", fake.lastStop)
	}
}

func TestHandleStopErrors(t *testing.T) {
	fake := &fakeDriver{err: errors.New("no such process")}
	installFakeDriver(t, fake)

	resp, _ := handleStop(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "id is required")

	resp, _ = handleStop(context.Background(), resourceRequest(`{"id":"c-1"}`))
	requireFailure(t, resp, "no such process")
}

func TestHandleLogs(t *testing.T) {
	fake := &fakeDriver{logs: "line one\nline two"}
	installFakeDriver(t, fake)

	resp, _ := handleLogs(context.Background(), resourceRequest(`{"id":"c-1"}`))
	result := requireSuccess(t, resp)
	if result["logs"] != "line one\nline two" {
		t.Fatalf("unexpected result: %v", result)
	}
	if fake.lastLogs.Tail != 100 || !fake.lastLogs.Stdout || !fake.lastLogs.Stderr {
		t.Fatalf("log options = %+v, want default tail 100 with both streams", fake.lastLogs)
	}

	if _, _ = handleLogs(context.Background(), resourceRequest(`{"id":"c-1","tail":10}`)); fake.lastLogs.Tail != 10 {
		t.Fatalf("tail = %d, want 10", fake.lastLogs.Tail)
	}
}

func TestHandleLogsErrors(t *testing.T) {
	fake := &fakeDriver{err: errors.New("log stream closed")}
	installFakeDriver(t, fake)

	resp, _ := handleLogs(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "id is required")

	resp, _ = handleLogs(context.Background(), resourceRequest(`{"id":"c-1"}`))
	requireFailure(t, resp, "log stream closed")
}

func TestHandleList(t *testing.T) {
	fake := &fakeDriver{containers: []container.Container{{ID: "c-1"}, {ID: "c-2"}}}
	installFakeDriver(t, fake)

	resp, _ := handleList(context.Background(), &plugin.ResourceRequest{})
	result := requireSuccess(t, resp)
	if result["total"] != float64(2) {
		t.Fatalf("unexpected result: %v", result)
	}
	if fake.lastList.All || fake.lastList.Namespace != "" {
		t.Fatalf("list options = %+v, want zero value for nil payload", fake.lastList)
	}

	resp, _ = handleList(context.Background(), resourceRequest(`{"all":true,"namespace":"prod"}`))
	requireSuccess(t, resp)
	if !fake.lastList.All || fake.lastList.Namespace != "prod" {
		t.Fatalf("list options = %+v, want all/prod", fake.lastList)
	}
}

func TestHandleListError(t *testing.T) {
	installFakeDriver(t, &fakeDriver{err: errors.New("backend down")})

	resp, _ := handleList(context.Background(), &plugin.ResourceRequest{})
	requireFailure(t, resp, "backend down")
}

func TestHandleExec(t *testing.T) {
	fake := &fakeDriver{output: "hello"}
	installFakeDriver(t, fake)

	resp, _ := handleExec(context.Background(), resourceRequest(`{"id":"c-1","cmd":["echo","hi"]}`))
	result := requireSuccess(t, resp)
	if result["output"] != "hello" {
		t.Fatalf("unexpected result: %v", result)
	}
	if len(fake.calls) != 1 || fake.calls[0] != "exec:c-1 echo hi" {
		t.Fatalf("calls = %v, want exec", fake.calls)
	}
}

func TestHandleExecErrors(t *testing.T) {
	fake := &fakeDriver{err: errors.New("exec denied")}
	installFakeDriver(t, fake)

	resp, _ := handleExec(context.Background(), resourceRequest(`{"id":"c-1"}`))
	requireFailure(t, resp, "id and cmd are required")

	resp, _ = handleExec(context.Background(), resourceRequest(`{"cmd":["sh"]}`))
	requireFailure(t, resp, "id and cmd are required")

	resp, _ = handleExec(context.Background(), resourceRequest(`{"id":"c-1","cmd":["sh"]}`))
	requireFailure(t, resp, "exec denied")
}

func TestHandleListImages(t *testing.T) {
	fake := &fakeDriver{images: []container.Image{{ID: "img-1"}, {ID: "img-2"}}}
	installFakeDriver(t, fake)

	resp, _ := handleListImages(context.Background(), &plugin.ResourceRequest{})
	result := requireSuccess(t, resp)
	if result["total"] != float64(2) {
		t.Fatalf("unexpected result: %v", result)
	}
}

func TestHandleListImagesError(t *testing.T) {
	installFakeDriver(t, &fakeDriver{err: errors.New("registry down")})

	resp, _ := handleListImages(context.Background(), &plugin.ResourceRequest{})
	requireFailure(t, resp, "registry down")
}

func TestHandlePullImage(t *testing.T) {
	fake := &fakeDriver{}
	installFakeDriver(t, fake)

	resp, _ := handlePullImage(context.Background(), resourceRequest(`{"ref":"nginx:1"}`))
	result := requireSuccess(t, resp)
	if result["status"] != "pulled" || result["ref"] != "nginx:1" {
		t.Fatalf("unexpected result: %v", result)
	}
	if len(fake.calls) != 1 || fake.calls[0] != "pull:nginx:1" {
		t.Fatalf("calls = %v, want pull", fake.calls)
	}
}

func TestHandlePullImageErrors(t *testing.T) {
	fake := &fakeDriver{err: errors.New("unauthorized")}
	installFakeDriver(t, fake)

	resp, _ := handlePullImage(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "ref is required")

	resp, _ = handlePullImage(context.Background(), resourceRequest(`{"ref":"private:1"}`))
	requireFailure(t, resp, "unauthorized")
}

func TestHandleDeleteImage(t *testing.T) {
	fake := &fakeDriver{}
	installFakeDriver(t, fake)
	_images.Store("nginx:1", &container.Image{ID: "nginx:1"})

	resp, _ := handleDeleteImage(context.Background(), resourceRequest(`{"ref":"nginx:1"}`))
	result := requireSuccess(t, resp)
	if result["status"] != "deleted" || result["ref"] != "nginx:1" {
		t.Fatalf("unexpected result: %v", result)
	}
	if _, ok := _images.Load("nginx:1"); ok {
		t.Fatal("deleted image still cached")
	}
}

func TestHandleDeleteImageErrors(t *testing.T) {
	installFakeDriver(t, &fakeDriver{err: errors.New("image in use")})

	resp, _ := handleDeleteImage(context.Background(), resourceRequest(`{}`))
	requireFailure(t, resp, "ref is required")

	resp, _ = handleDeleteImage(context.Background(), resourceRequest(`{"ref":"nginx:1"}`))
	requireFailure(t, resp, "image in use")
}

func TestGetHelpers(t *testing.T) {
	values := map[string]interface{}{"text": "value", "flag": true, "count": float64(7), "other": 1}
	if got := getString(values, "text"); got != "value" {
		t.Fatalf("getString = %q, want value", got)
	}
	if got := getString(values, "other"); got != "" {
		t.Fatalf("getString on non-string = %q, want empty", got)
	}
	if !getBool(values, "flag") {
		t.Fatal("getBool = false, want true")
	}
	if getBool(values, "text") {
		t.Fatal("getBool on non-bool = true, want false")
	}
	if got := getInt(values, "count"); got != 7 {
		t.Fatalf("getInt = %d, want 7", got)
	}
	if got := getInt(values, "text"); got != 0 {
		t.Fatalf("getInt on non-number = %d, want 0", got)
	}
	if got := getString(nil, "text"); got != "" {
		t.Fatalf("getString on nil map = %q, want empty", got)
	}
}

func TestErrorResponseAndMustMarshal(t *testing.T) {
	resp := errorResponse(fmt.Errorf("boom"))
	if resp.Success || resp.Error == nil || resp.Error.Code != "OPERATION_FAILED" || resp.Error.Message != "boom" {
		t.Fatalf("errorResponse = %+v", resp)
	}

	if got := string(mustMarshal(map[string]string{"a": "b"})); got != `{"a":"b"}` {
		t.Fatalf("mustMarshal = %s", got)
	}
}
