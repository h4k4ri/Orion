package httpadapter

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/horizon/orion/services/orion-operation/internal/application"
	"github.com/horizon/orion/services/orion-operation/internal/domain"
	"github.com/horizon/orion/services/orion-operation/internal/ports"
)

type storeFake struct {
	ops           map[string]domain.Operation
	events        map[string][]domain.OperationEvent
	createErr     error
	getErr        error
	listErr       error
	eventsErr     error
	transitionErr error
	createResult  bool
}

func newStoreFake() *storeFake {
	return &storeFake{ops: map[string]domain.Operation{}, events: map[string][]domain.OperationEvent{}, createResult: true}
}

func (s *storeFake) CreateOperation(_ context.Context, op domain.Operation) (bool, error) {
	if s.createErr != nil {
		return false, s.createErr
	}
	if s.createResult {
		s.ops[op.ID] = op
	}
	return s.createResult, nil
}

func (s *storeFake) GetOperation(_ context.Context, id string) (domain.Operation, error) {
	if s.getErr != nil {
		return domain.Operation{}, s.getErr
	}
	op, ok := s.ops[id]
	if !ok {
		return domain.Operation{}, ports.ErrOperationNotFound
	}
	return op, nil
}

func (s *storeFake) UpdateOperation(_ context.Context, op domain.Operation) error {
	s.ops[op.ID] = op
	return nil
}

func (s *storeFake) ListOperations(_ context.Context, projectID string) ([]domain.Operation, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	items := make([]domain.Operation, 0)
	for _, op := range s.ops {
		if op.ProjectID == projectID {
			items = append(items, op)
		}
	}
	return items, nil
}

func (s *storeFake) AppendEvent(_ context.Context, ev domain.OperationEvent) error {
	s.events[ev.OperationID] = append(s.events[ev.OperationID], ev)
	return nil
}

func (s *storeFake) GetNextSequence(context.Context, string) (int64, error) { return 1, nil }

func (s *storeFake) GetEvents(_ context.Context, operationID string) ([]domain.OperationEvent, error) {
	if s.eventsErr != nil {
		return nil, s.eventsErr
	}
	return s.events[operationID], nil
}

func (s *storeFake) InsertOutboxEvent(context.Context, ports.OutboxEvent) error { return nil }

func (s *storeFake) TransitionWithOutbox(_ context.Context, op domain.Operation, ev domain.OperationEvent, _ ports.OutboxEvent) error {
	if s.transitionErr != nil {
		return s.transitionErr
	}
	op.Version++
	s.ops[op.ID] = op
	s.events[op.ID] = append(s.events[op.ID], ev)
	return nil
}

func (s *storeFake) ListUnpublishedOutbox(context.Context, int) ([]ports.OutboxEventRecord, error) {
	return nil, nil
}
func (s *storeFake) MarkOutboxPublished(context.Context, string) error { return nil }
func (s *storeFake) MarkOutboxFailed(context.Context, ports.OutboxEventRecord, string) error {
	return nil
}
func (s *storeFake) TryAcquireOutboxLeader(context.Context) (ports.LeaderRelease, bool, error) {
	return func() {}, false, nil
}

func seedOperation(store *storeFake, id string, state domain.OperationState) {
	store.ops[id] = domain.Operation{
		ID:            id,
		ResourceType:  "instance",
		ResourceID:    "srv-1",
		ProjectID:     "proj-1",
		RequestID:     "req-1",
		OperationType: "create",
		State:         state,
		Version:       1,
		CreatedAt:     time.Now().UTC(),
	}
}

func newOperationServer(t *testing.T, store *storeFake) *httptest.Server {
	t.Helper()
	handler := NewHandler(slog.New(slog.NewTextHandler(io.Discard, nil)), application.NewService(store), nil)
	server := httptest.NewServer(handler.Routes())
	t.Cleanup(server.Close)
	return server
}

func callOperation(t *testing.T, client *http.Client, method, url, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, bytes.NewBufferString(body))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(payload)
}

func TestOperationRoutesLifecycle(t *testing.T) {
	store := newStoreFake()
	server := newOperationServer(t, store)
	client := server.Client()

	if code, _ := callOperation(t, client, http.MethodGet, server.URL+"/healthz", ""); code != http.StatusOK {
		t.Fatalf("healthz: %d", code)
	}
	if code, _ := callOperation(t, client, http.MethodGet, server.URL+"/readyz", ""); code != http.StatusServiceUnavailable {
		t.Fatalf("readyz without pool: %d", code)
	}

	if code, payload := callOperation(t, client, http.MethodPost, server.URL+"/operations/", `{"id":"op-1","resource_type":"instance","resource_id":"srv-1","project_id":"proj-1","operation_type":"create"}`); code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, payload)
	}
	if code, _ := callOperation(t, client, http.MethodGet, server.URL+"/operations/op-1", ""); code != http.StatusOK {
		t.Fatalf("get: %d", code)
	}
	if code, _ := callOperation(t, client, http.MethodGet, server.URL+"/operations/?project_id=proj-1", ""); code != http.StatusOK {
		t.Fatalf("list: %d", code)
	}
	if code, _ := callOperation(t, client, http.MethodPost, server.URL+"/operations/op-1/transition", `{"state":"VALIDATING","step":"validate_identity"}`); code != http.StatusNoContent {
		t.Fatalf("transition: %d", code)
	}
	if code, _ := callOperation(t, client, http.MethodPost, server.URL+"/operations/op-1/fail", `{"error_code":"E","error_message":"boom"}`); code != http.StatusNoContent {
		t.Fatalf("fail: %d", code)
	}

	seedOperation(store, "op-2", domain.StateVerifying)
	if code, _ := callOperation(t, client, http.MethodPost, server.URL+"/operations/op-2/succeed", ""); code != http.StatusNoContent {
		t.Fatalf("succeed: %d", code)
	}
}

func TestOperationRouteValidation(t *testing.T) {
	store := newStoreFake()
	server := newOperationServer(t, store)
	client := server.Client()

	targets := []struct{ method, path string }{
		{http.MethodPost, "/operations/"},
		{http.MethodPost, "/operations/op-1/transition"},
		{http.MethodPost, "/operations/op-1/fail"},
	}
	for _, target := range targets {
		if code, _ := callOperation(t, client, target.method, server.URL+target.path, "{"); code != http.StatusBadRequest {
			t.Fatalf("%s %s: expected 400, got %d", target.method, target.path, code)
		}
	}

	if code, _ := callOperation(t, client, http.MethodPost, server.URL+"/operations/", `{"id":"op-1"}`); code != http.StatusBadRequest {
		t.Fatalf("expected missing fields, got %d", code)
	}
	if code, _ := callOperation(t, client, http.MethodGet, server.URL+"/operations/", ""); code != http.StatusBadRequest {
		t.Fatalf("expected missing project, got %d", code)
	}
}

func TestOperationRouteNotFound(t *testing.T) {
	store := newStoreFake()
	server := newOperationServer(t, store)
	client := server.Client()

	if code, _ := callOperation(t, client, http.MethodGet, server.URL+"/operations/missing", ""); code != http.StatusNotFound {
		t.Fatalf("get missing: %d", code)
	}
	if code, _ := callOperation(t, client, http.MethodPost, server.URL+"/operations/missing/transition", `{"state":"VALIDATING"}`); code != http.StatusNotFound {
		t.Fatalf("transition missing: %d", code)
	}
	if code, _ := callOperation(t, client, http.MethodPost, server.URL+"/operations/missing/fail", `{}`); code != http.StatusNotFound {
		t.Fatalf("fail missing: %d", code)
	}
	if code, _ := callOperation(t, client, http.MethodPost, server.URL+"/operations/missing/succeed", ""); code != http.StatusNotFound {
		t.Fatalf("succeed missing: %d", code)
	}
}

func TestOperationRouteConflicts(t *testing.T) {
	store := newStoreFake()
	seedOperation(store, "op-1", domain.StateSucceeded)
	seedOperation(store, "op-2", domain.StateSucceeded)
	seedOperation(store, "op-3", domain.StateSucceeded)
	server := newOperationServer(t, store)
	client := server.Client()

	if code, _ := callOperation(t, client, http.MethodPost, server.URL+"/operations/op-1/transition", `{"state":"VALIDATING"}`); code != http.StatusConflict {
		t.Fatalf("terminal transition: %d", code)
	}
	if code, _ := callOperation(t, client, http.MethodPost, server.URL+"/operations/op-2/fail", `{}`); code != http.StatusConflict {
		t.Fatalf("terminal fail: %d", code)
	}
	if code, _ := callOperation(t, client, http.MethodPost, server.URL+"/operations/op-3/succeed", ""); code != http.StatusConflict {
		t.Fatalf("terminal succeed: %d", code)
	}

	seedOperation(store, "op-4", domain.StatePending)
	if code, _ := callOperation(t, client, http.MethodPost, server.URL+"/operations/op-4/transition", `{"state":"SUCCEEDED"}`); code != http.StatusBadRequest {
		t.Fatalf("invalid transition: %d", code)
	}
}

func TestOperationRouteInternalErrors(t *testing.T) {
	store := newStoreFake()
	server := newOperationServer(t, store)
	client := server.Client()

	store.createErr = errors.New("db down")
	if code, _ := callOperation(t, client, http.MethodPost, server.URL+"/operations/", `{"id":"op-1","resource_type":"instance","resource_id":"srv-1","project_id":"proj-1","operation_type":"create"}`); code != http.StatusInternalServerError {
		t.Fatalf("create error: %d", code)
	}
	store.createErr = nil

	store.listErr = errors.New("db down")
	if code, _ := callOperation(t, client, http.MethodGet, server.URL+"/operations/?project_id=proj-1", ""); code != http.StatusInternalServerError {
		t.Fatalf("list error: %d", code)
	}
	store.listErr = nil

	store.getErr = errors.New("db down")
	if code, _ := callOperation(t, client, http.MethodGet, server.URL+"/operations/op-1", ""); code != http.StatusInternalServerError {
		t.Fatalf("get error: %d", code)
	}
	store.getErr = nil

	seedOperation(store, "op-1", domain.StatePending)
	store.transitionErr = errors.New("db down")
	if code, _ := callOperation(t, client, http.MethodPost, server.URL+"/operations/op-1/transition", `{"state":"VALIDATING"}`); code != http.StatusInternalServerError {
		t.Fatalf("transition error: %d", code)
	}
	if code, _ := callOperation(t, client, http.MethodPost, server.URL+"/operations/op-1/fail", `{}`); code != http.StatusInternalServerError {
		t.Fatalf("fail error: %d", code)
	}
	if code, _ := callOperation(t, client, http.MethodPost, server.URL+"/operations/op-1/succeed", ""); code != http.StatusInternalServerError {
		t.Fatalf("succeed error: %d", code)
	}

	store.eventsErr = errors.New("db down")
	store.getErr = nil
	if code, _ := callOperation(t, client, http.MethodGet, server.URL+"/operations/op-1", ""); code != http.StatusInternalServerError {
		t.Fatalf("events error: %d", code)
	}
}
