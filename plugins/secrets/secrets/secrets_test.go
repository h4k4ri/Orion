package secrets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/horizon/orion/plugins/secrets/events"
	"github.com/horizon/orion/plugins/secrets/store"
	"github.com/horizon/orion/sdk/go/plugin"
)

// secretIDPattern matches the generated identifier: secret-<8hex>.
var secretIDPattern = regexp.MustCompile(`^secret-[0-9a-f]{8}$`)

// newTestManager returns a manager over a memory store plus the buffer that
// collects every log line of the handlers.
func newTestManager() (*Manager, *store.Memory, *bytes.Buffer) {
	memory := store.NewMemory()
	var buffer bytes.Buffer
	at := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	manager := New(memory, func() time.Time { return at }, log.New(&buffer, "", 0))
	return manager, memory, &buffer
}

func resourceRequest(t *testing.T, payload string) *plugin.ResourceRequest {
	t.Helper()
	return &plugin.ResourceRequest{RequestID: "req-1", Operation: "create", Payload: []byte(payload)}
}

func serviceRequest(t *testing.T, payload string) *plugin.ServiceRequest {
	t.Helper()
	return &plugin.ServiceRequest{RequestID: "req-2", Method: "accessSecret", Payload: []byte(payload)}
}

// assertFields asserts that the handler result is a JSON object whose keys
// are exactly the wanted contract fields.
func assertFields(t *testing.T, raw []byte, wanted ...string) map[string]interface{} {
	t.Helper()
	var decoded map[string]interface{}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("result %q is not a JSON object: %v", raw, err)
	}
	allowed := map[string]bool{"name": true, "projectId": true, "value": true, "version": true}
	for key := range decoded {
		if !allowed[key] {
			t.Fatalf("result exposes non-contract field %q: %s", key, raw)
		}
	}
	if len(decoded) != len(wanted) {
		t.Fatalf("result fields = %v, want exactly %v", keysOf(decoded), wanted)
	}
	for _, key := range wanted {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("result is missing field %q: %s", key, raw)
		}
	}
	return decoded
}

func keysOf(decoded map[string]interface{}) []string {
	keys := make([]string, 0, len(decoded))
	for key := range decoded {
		keys = append(keys, key)
	}
	return keys
}

func TestCreateGeneratesIDAndVersion(t *testing.T) {
	ctx := context.Background()
	manager, memory, _ := newTestManager()

	resp, err := manager.HandleCreate(ctx, resourceRequest(t,
		`{"name":"db-password","projectId":"proj-1","value":"first-value","type":"password"}`))
	if err != nil || !resp.Success {
		t.Fatalf("HandleCreate = %+v, %v", resp, err)
	}
	result := assertFields(t, resp.Result, "name", "projectId", "version")
	if result["name"] != "db-password" || result["projectId"] != "proj-1" || result["version"] != "v1" {
		t.Fatalf("result = %v, want db-password/proj-1/v1", result)
	}
	if strings.Contains(string(resp.Result), "first-value") {
		t.Fatalf("create response must not echo the value: %s", resp.Result)
	}

	listed, err := memory.List(ctx, "proj-1")
	if err != nil || len(listed) != 1 {
		t.Fatalf("List = %+v, %v", listed, err)
	}
	stored := listed[0]
	if !secretIDPattern.MatchString(stored.ID) {
		t.Fatalf("generated id = %q, want secret-<8hex>", stored.ID)
	}
	if stored.Value != "first-value" || stored.Version != "v1" || stored.Type != "password" {
		t.Fatalf("stored = %+v", stored)
	}
}

func TestCreateRotatesAndRecordsIntent(t *testing.T) {
	ctx := context.Background()
	manager, memory, _ := newTestManager()

	payload := `{"name":"db-password","projectId":"proj-1","value":"first-value"}`
	if resp, err := manager.HandleCreate(ctx, resourceRequest(t, payload)); err != nil || !resp.Success {
		t.Fatalf("first HandleCreate = %+v, %v", resp, err)
	}
	resp, err := manager.HandleCreate(ctx, resourceRequest(t,
		`{"name":"db-password","projectId":"proj-1","value":"rotated-value"}`))
	if err != nil || !resp.Success {
		t.Fatalf("second HandleCreate = %+v, %v", resp, err)
	}
	if got := assertFields(t, resp.Result, "name", "projectId", "version")["version"]; got != "v2" {
		t.Fatalf("rotated version = %v, want v2", got)
	}

	rotations := memory.Rotations()
	if len(rotations) != 1 {
		t.Fatalf("recorded rotations = %d, want 1", len(rotations))
	}
	rotation := rotations[0]
	if rotation.Name != "db-password" || rotation.ProjectID != "proj-1" ||
		rotation.Version != "v2" || rotation.PreviousVersion != "v1" {
		t.Fatalf("rotation = %+v, want v1 -> v2 for db-password", rotation)
	}

	pending := manager.PendingRotations()
	if len(pending) != 1 {
		t.Fatalf("pending rotations = %d, want 1", len(pending))
	}
	envelope := pending[0]
	if envelope.Type != events.TypeRotated || envelope.Version != events.Version {
		t.Fatalf("envelope = %+v, want %s@%s", envelope, events.TypeRotated, events.Version)
	}
	var data events.Rotated
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		t.Fatalf("decode data: %v", err)
	}
	if data.Name != "db-password" || data.Version != "v2" || data.PreviousVersion != "v1" {
		t.Fatalf("data = %+v", data)
	}

	if resp, err := manager.HandleCreate(ctx, resourceRequest(t,
		`{"name":"db-password","projectId":"proj-1","value":"third-value"}`)); err != nil || !resp.Success {
		t.Fatalf("third HandleCreate = %+v, %v", resp, err)
	} else if got := assertFields(t, resp.Result, "name", "projectId", "version")["version"]; got != "v3" {
		t.Fatalf("third version = %v, want v3", got)
	}
}

func TestDeleteIsIdempotent(t *testing.T) {
	ctx := context.Background()
	manager, memory, _ := newTestManager()

	if resp, err := manager.HandleCreate(ctx, resourceRequest(t,
		`{"name":"api-key","projectId":"proj-1","value":"v1-value"}`)); err != nil || !resp.Success {
		t.Fatalf("HandleCreate = %+v, %v", resp, err)
	}
	resp, err := manager.HandleDelete(ctx, resourceRequest(t,
		`{"name":"api-key","projectId":"proj-1"}`))
	if err != nil || !resp.Success {
		t.Fatalf("HandleDelete = %+v, %v", resp, err)
	}
	assertFields(t, resp.Result, "name", "projectId")

	if _, err := memory.Get(ctx, "proj-1", "api-key"); err != store.ErrNotFound {
		t.Fatalf("Get after delete = %v, want ErrNotFound", err)
	}
	if resp, err := manager.HandleDelete(ctx, resourceRequest(t,
		`{"name":"api-key","projectId":"proj-1"}`)); err != nil || !resp.Success {
		t.Fatalf("second HandleDelete = %+v, %v", resp, err)
	}
}

func TestAccessSecretFoundAndNotFound(t *testing.T) {
	ctx := context.Background()
	manager, _, _ := newTestManager()

	if resp, err := manager.HandleCreate(ctx, resourceRequest(t,
		`{"name":"api-key","projectId":"proj-1","value":"v1-value"}`)); err != nil || !resp.Success {
		t.Fatalf("HandleCreate = %+v, %v", resp, err)
	}

	resp, err := manager.HandleAccessSecret(ctx, serviceRequest(t,
		`{"name":"api-key","projectId":"proj-1"}`))
	if err != nil || !resp.Success {
		t.Fatalf("HandleAccessSecret = %+v, %v", resp, err)
	}
	result := assertFields(t, resp.Result, "name", "projectId", "value", "version")
	if result["value"] != "v1-value" || result["version"] != "v1" {
		t.Fatalf("result = %v, want value v1-value version v1", result)
	}

	missing, err := manager.HandleAccessSecret(ctx, serviceRequest(t,
		`{"name":"missing","projectId":"proj-1"}`))
	if err != nil {
		t.Fatalf("HandleAccessSecret(missing): %v", err)
	}
	if missing.Success || missing.Error == nil || missing.Error.Code != "NOT_FOUND" {
		t.Fatalf("HandleAccessSecret(missing) = %+v, want NOT_FOUND", missing)
	}
	if missing.Error.Message == "" || strings.Contains(missing.Error.Message, "v1-value") {
		t.Fatalf("NOT_FOUND message = %q, must not leak a value", missing.Error.Message)
	}
}

// TestHandlersNeverLogOrValueEcho drives every handler with one secret value
// and asserts the value never reaches a log line or an error message, and
// that responses carry only contract fields.
func TestHandlersNeverLogOrValueEcho(t *testing.T) {
	ctx := context.Background()
	const value = "s3cr3t-value-never-log-me"
	manager, _, buffer := newTestManager()

	created, err := manager.HandleCreate(ctx, resourceRequest(t,
		`{"name":"db-password","projectId":"proj-1","value":"`+value+`"}`))
	if err != nil || !created.Success {
		t.Fatalf("HandleCreate = %+v, %v", created, err)
	}
	assertFields(t, created.Result, "name", "projectId", "version")

	rotated, err := manager.HandleCreate(ctx, resourceRequest(t,
		`{"name":"db-password","projectId":"proj-1","value":"`+value+`-rotated"}`))
	if err != nil || !rotated.Success {
		t.Fatalf("HandleCreate(rotation) = %+v, %v", rotated, err)
	}
	assertFields(t, rotated.Result, "name", "projectId", "version")

	accessed, err := manager.HandleAccessSecret(ctx, serviceRequest(t,
		`{"name":"db-password","projectId":"proj-1"}`))
	if err != nil || !accessed.Success {
		t.Fatalf("HandleAccessSecret = %+v, %v", accessed, err)
	}
	assertFields(t, accessed.Result, "name", "projectId", "value", "version")

	deleted, err := manager.HandleDelete(ctx, resourceRequest(t,
		`{"name":"db-password","projectId":"proj-1"}`))
	if err != nil || !deleted.Success {
		t.Fatalf("HandleDelete = %+v, %v", deleted, err)
	}
	assertFields(t, deleted.Result, "name", "projectId")

	invalid, err := manager.HandleCreate(ctx, resourceRequest(t,
		`{"name":"db-password","projectId":"proj-1"}`))
	if err != nil || invalid.Success || invalid.Error == nil || invalid.Error.Code != "INVALID_ARGUMENT" {
		t.Fatalf("HandleCreate without value = %+v, %v", invalid, err)
	}
	if strings.Contains(invalid.Error.Message, value) {
		t.Fatalf("error message %q leaks the value", invalid.Error.Message)
	}

	if strings.Contains(buffer.String(), value) {
		t.Fatalf("log output leaks the secret value: %s", buffer.String())
	}
	for _, line := range []string{"created secret db-password", "rotated secret db-password",
		"accessed secret db-password", "deleted secret db-password"} {
		if !strings.Contains(buffer.String(), line) {
			t.Fatalf("log output missing %q: %s", line, buffer.String())
		}
	}
}

func TestInvalidInputIsRejected(t *testing.T) {
	ctx := context.Background()
	manager, _, _ := newTestManager()

	cases := []struct {
		name    string
		payload string
		code    string
	}{
		{"malformed json", `{"name":`, "INVALID_PAYLOAD"},
		{"missing name", `{"projectId":"proj-1","value":"v"}`, "INVALID_ARGUMENT"},
		{"missing project", `{"name":"n","value":"v"}`, "INVALID_ARGUMENT"},
		{"missing value", `{"name":"n","projectId":"proj-1"}`, "INVALID_ARGUMENT"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			resp, err := manager.HandleCreate(ctx, resourceRequest(t, testCase.payload))
			if err != nil {
				t.Fatalf("HandleCreate: %v", err)
			}
			if resp.Success || resp.Error == nil || resp.Error.Code != testCase.code {
				t.Fatalf("HandleCreate(%s) = %+v, want %s", testCase.payload, resp, testCase.code)
			}
		})
	}

	accessCases := []struct {
		name    string
		payload string
		code    string
	}{
		{"malformed json", `{`, "INVALID_PAYLOAD"},
		{"missing name", `{"projectId":"proj-1"}`, "INVALID_ARGUMENT"},
	}
	for _, testCase := range accessCases {
		t.Run(testCase.name, func(t *testing.T) {
			resp, err := manager.HandleAccessSecret(ctx, serviceRequest(t, testCase.payload))
			if err != nil {
				t.Fatalf("HandleAccessSecret: %v", err)
			}
			if resp.Success || resp.Error == nil || resp.Error.Code != testCase.code {
				t.Fatalf("HandleAccessSecret(%s) = %+v, want %s", testCase.payload, resp, testCase.code)
			}
		})
	}
}

var errStore = errors.New("store unavailable")

type createErrorStore struct{ store.Store }

func (createErrorStore) Create(context.Context, store.CreateSecret) (store.CreateResult, error) {
	return store.CreateResult{}, errStore
}

type rotationErrorStore struct{ store.Store }

func (rotationErrorStore) RecordRotation(context.Context, store.Rotation) error { return errStore }

type deleteErrorStore struct{ store.Store }

func (deleteErrorStore) Delete(context.Context, string, string) error { return errStore }

type getErrorStore struct{ store.Store }

func (getErrorStore) Get(context.Context, string, string) (store.Secret, error) {
	return store.Secret{}, errStore
}

func TestJSONFallsBackToEmptyObject(t *testing.T) {
	if got := string(JSON(map[string]string{"name": "db-password"})); got != `{"name":"db-password"}` {
		t.Fatalf("JSON = %s", got)
	}
	if got := string(JSON(math.NaN())); got != "{}" {
		t.Fatalf("JSON(NaN) = %q, want {}", got)
	}
}

func TestNewFallsBackToDefaultClockAndLogger(t *testing.T) {
	manager := New(store.NewMemory(), nil, nil)
	resp, err := manager.HandleCreate(context.Background(), resourceRequest(t,
		`{"name":"db-password","projectId":"proj-1","value":"value"}`))
	if err != nil || !resp.Success {
		t.Fatalf("HandleCreate = %+v, %v", resp, err)
	}
	if got := assertFields(t, resp.Result, "name", "projectId", "version")["version"]; got != "v1" {
		t.Fatalf("version = %v, want v1", got)
	}
}

func TestHandlerStoreFailuresAreReportedAsInternal(t *testing.T) {
	ctx := context.Background()
	memory := store.NewMemory()

	createFailure := New(createErrorStore{Store: memory}, time.Now, testLogger())
	resp, err := createFailure.HandleCreate(ctx, resourceRequest(t,
		`{"name":"db-password","projectId":"proj-1","value":"value"}`))
	if err != nil {
		t.Fatalf("HandleCreate: %v", err)
	}
	if resp.Success || resp.Error == nil || resp.Error.Code != "INTERNAL" {
		t.Fatalf("create failure = %+v, want INTERNAL", resp)
	}

	rotationFailure := New(rotationErrorStore{Store: memory}, time.Now, testLogger())
	payload := `{"name":"db-password","projectId":"proj-1","value":"value"}`
	if resp, err := rotationFailure.HandleCreate(ctx, resourceRequest(t, payload)); err != nil || !resp.Success {
		t.Fatalf("first HandleCreate = %+v, %v", resp, err)
	}
	resp, err = rotationFailure.HandleCreate(ctx, resourceRequest(t, payload))
	if err != nil {
		t.Fatalf("HandleCreate: %v", err)
	}
	if resp.Success || resp.Error == nil || resp.Error.Code != "INTERNAL" {
		t.Fatalf("rotation failure = %+v, want INTERNAL", resp)
	}

	deleteFailure := New(deleteErrorStore{Store: memory}, time.Now, testLogger())
	resp, err = deleteFailure.HandleDelete(ctx, resourceRequest(t, `{"name":"db-password","projectId":"proj-1"}`))
	if err != nil {
		t.Fatalf("HandleDelete: %v", err)
	}
	if resp.Success || resp.Error == nil || resp.Error.Code != "INTERNAL" {
		t.Fatalf("delete failure = %+v, want INTERNAL", resp)
	}

	accessFailure := New(getErrorStore{Store: memory}, time.Now, testLogger())
	accessResp, err := accessFailure.HandleAccessSecret(ctx, serviceRequest(t, `{"name":"db-password","projectId":"proj-1"}`))
	if err != nil {
		t.Fatalf("HandleAccessSecret: %v", err)
	}
	if accessResp.Success || accessResp.Error == nil || accessResp.Error.Code != "INTERNAL" {
		t.Fatalf("access failure = %+v, want INTERNAL", accessResp)
	}
}

func TestDeleteRejectsInvalidKeys(t *testing.T) {
	ctx := context.Background()
	manager, _, _ := newTestManager()

	cases := []struct {
		payload string
		code    string
	}{
		{`{"name":`, "INVALID_PAYLOAD"},
		{`{"projectId":"proj-1"}`, "INVALID_ARGUMENT"},
		{`{"name":"db-password"}`, "INVALID_ARGUMENT"},
	}
	for _, testCase := range cases {
		resp, err := manager.HandleDelete(ctx, resourceRequest(t, testCase.payload))
		if err != nil {
			t.Fatalf("HandleDelete(%s): %v", testCase.payload, err)
		}
		if resp.Success || resp.Error == nil || resp.Error.Code != testCase.code {
			t.Fatalf("HandleDelete(%s) = %+v, want %s", testCase.payload, resp, testCase.code)
		}
	}
}

func TestAccessSecretRejectsMissingProject(t *testing.T) {
	ctx := context.Background()
	manager, _, _ := newTestManager()

	resp, err := manager.HandleAccessSecret(ctx, serviceRequest(t, `{"name":"db-password"}`))
	if err != nil {
		t.Fatalf("HandleAccessSecret: %v", err)
	}
	if resp.Success || resp.Error == nil || resp.Error.Code != "INVALID_ARGUMENT" {
		t.Fatalf("HandleAccessSecret = %+v, want INVALID_ARGUMENT", resp)
	}
}

func TestPendingRotationsAreCapped(t *testing.T) {
	manager := New(store.NewMemory(), time.Now, testLogger())
	rotation := store.Rotation{
		ProjectID: "proj-1", Name: "db-password", Version: "v2", PreviousVersion: "v1", At: time.Now(),
	}

	for i := 0; i < maxPending+1; i++ {
		manager.recordRotation(rotation, "secret-00000001")
	}

	pending := manager.PendingRotations()
	if len(pending) != maxPending {
		t.Fatalf("pending = %d, want the cap of %d", len(pending), maxPending)
	}
	var data events.Rotated
	if err := json.Unmarshal(pending[len(pending)-1].Data, &data); err != nil {
		t.Fatalf("decode data: %v", err)
	}
	if data.Name != "db-password" || data.Version != "v2" {
		t.Fatalf("last pending envelope = %+v", data)
	}
}

func testLogger() *log.Logger { return log.New(io.Discard, "", 0) }
