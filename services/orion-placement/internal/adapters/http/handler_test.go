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

	"github.com/horizon/orion/services/orion-placement/internal/application"
	"github.com/horizon/orion/services/orion-placement/internal/domain"
	"github.com/horizon/orion/services/orion-placement/internal/ports"
)

type fakeStore struct {
	hosts        map[string]domain.Host
	providers    map[string]domain.ResourceProvider
	reservations map[string]domain.Reservation
	getErr       error
	listErr      error
	saveErr      error
	updateErr    error
	createResErr error
	deleteResErr error
	listResErr   error
	providerList error
	providerDel  error
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		hosts:        map[string]domain.Host{},
		providers:    map[string]domain.ResourceProvider{},
		reservations: map[string]domain.Reservation{},
	}
}

func (s *fakeStore) SaveHost(_ context.Context, h domain.Host) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	s.hosts[h.HostID] = h
	return nil
}

func (s *fakeStore) GetHost(_ context.Context, hostID string) (domain.Host, error) {
	if s.getErr != nil {
		return domain.Host{}, s.getErr
	}
	h, ok := s.hosts[hostID]
	if !ok {
		return domain.Host{}, ports.ErrHostRecordNotFound
	}
	return h, nil
}

func (s *fakeStore) ListHosts(context.Context) ([]domain.Host, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	items := make([]domain.Host, 0, len(s.hosts))
	for _, h := range s.hosts {
		items = append(items, h)
	}
	return items, nil
}

func (s *fakeStore) UpdateAllocation(_ context.Context, req domain.AllocationUpdate) (domain.Host, error) {
	if s.updateErr != nil {
		return domain.Host{}, s.updateErr
	}
	h, ok := s.hosts[req.HostID]
	if !ok {
		return domain.Host{}, ports.ErrHostRecordNotFound
	}
	h.Generation++
	s.hosts[h.HostID] = h
	return h, nil
}

func (s *fakeStore) CreateReservation(_ context.Context, r domain.Reservation) error {
	if s.createResErr != nil {
		return s.createResErr
	}
	s.reservations[r.ID] = r
	return nil
}

func (s *fakeStore) GetReservation(_ context.Context, id string) (domain.Reservation, error) {
	r, ok := s.reservations[id]
	if !ok {
		return domain.Reservation{}, application.ErrReservationNotFound
	}
	return r, nil
}

func (s *fakeStore) DeleteReservation(_ context.Context, id string) error {
	if s.deleteResErr != nil {
		return s.deleteResErr
	}
	delete(s.reservations, id)
	return nil
}

func (s *fakeStore) DeleteReservationByHostAndProject(context.Context, string, string) error {
	return nil
}

func (s *fakeStore) ListReservationsByProject(_ context.Context, projectID string) ([]domain.Reservation, error) {
	if s.listResErr != nil {
		return nil, s.listResErr
	}
	return nil, nil
}

func (s *fakeStore) CountProjectInstancesOnHost(context.Context, string, string) (int, error) {
	return 0, nil
}

func (s *fakeStore) CleanupExpiredReservations(context.Context) (int64, error) {
	return 0, nil
}

func (s *fakeStore) SaveResourceProvider(_ context.Context, provider domain.ResourceProvider) error {
	s.providers[provider.UUID] = provider
	return nil
}

func (s *fakeStore) GetResourceProvider(_ context.Context, uuid string) (domain.ResourceProvider, error) {
	provider, ok := s.providers[uuid]
	if !ok {
		return domain.ResourceProvider{}, ports.ErrResourceProviderNotFound
	}
	return provider, nil
}

func (s *fakeStore) ListResourceProviders(_ context.Context, root string) ([]domain.ResourceProvider, error) {
	if s.providerList != nil {
		return nil, s.providerList
	}
	items := make([]domain.ResourceProvider, 0)
	for _, provider := range s.providers {
		if root == "" || provider.RootProviderID == root {
			items = append(items, provider)
		}
	}
	return items, nil
}

func (s *fakeStore) DeleteResourceProvider(_ context.Context, uuid string) error {
	if s.providerDel != nil {
		return s.providerDel
	}
	delete(s.providers, uuid)
	return nil
}

func newServer(t *testing.T, store *fakeStore) *httptest.Server {
	t.Helper()
	service := application.NewService(store)
	handler := NewHandler(slog.New(slog.NewTextHandler(io.Discard, nil)), service)
	server := httptest.NewServer(handler.Routes())
	t.Cleanup(server.Close)
	return server
}

func call(t *testing.T, client *http.Client, method, url, body string) (int, string) {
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

func seedHost(store *fakeStore, id string) {
	store.hosts[id] = domain.Host{
		HostID:             id,
		CellID:             "cell-a",
		Enabled:            true,
		NodeAgentURL:       "http://" + id + ":8084",
		VolumeHostAgentURL: "grpc://" + id + ":50055",
		Traits:             []string{"general"},
		Inventory:          domain.Inventory{VCPUsTotal: 8, MemoryMBTotal: 8192, DiskGBTotal: 100},
		Generation:         1,
	}
}

func TestHostRoutes(t *testing.T) {
	store := newFakeStore()
	seedHost(store, "host-a")
	server := newServer(t, store)
	client := server.Client()

	if code, _ := call(t, client, http.MethodGet, server.URL+"/healthz", ""); code != http.StatusOK {
		t.Fatalf("healthz: %d", code)
	}
	if code, _ := call(t, client, http.MethodGet, server.URL+"/readyz", ""); code != http.StatusOK {
		t.Fatalf("readyz: %d", code)
	}

	if code, payload := call(t, client, http.MethodPost, server.URL+"/v1/hosts/", `{"host_id":"host-new","cell_id":"cell-a","enabled":true,"vcpus_total":4,"memory_mb_total":4096,"disk_gb_total":50}`); code != http.StatusCreated {
		t.Fatalf("register: %d %s", code, payload)
	}
	if code, _ := call(t, client, http.MethodGet, server.URL+"/v1/hosts/", ""); code != http.StatusOK {
		t.Fatalf("list: %d", code)
	}
	if code, _ := call(t, client, http.MethodGet, server.URL+"/v1/hosts/host-a", ""); code != http.StatusOK {
		t.Fatalf("get: %d", code)
	}
	if code, _ := call(t, client, http.MethodGet, server.URL+"/v1/hosts/missing", ""); code != http.StatusNotFound {
		t.Fatalf("get missing: %d", code)
	}

	for _, action := range []string{"enable", "disable", "drain", "undrain"} {
		if code, payload := call(t, client, http.MethodPost, server.URL+"/v1/hosts/host-a/"+action, ""); code != http.StatusOK {
			t.Fatalf("%s: %d %s", action, code, payload)
		}
	}
	if code, _ := call(t, client, http.MethodPost, server.URL+"/v1/hosts/missing/enable", ""); code != http.StatusNotFound {
		t.Fatalf("enable missing: %d", code)
	}

	if code, payload := call(t, client, http.MethodPost, server.URL+"/v1/selections/hosts", `{"vcpus":1}`); code != http.StatusOK {
		t.Fatalf("select: %d %s", code, payload)
	}
	if code, _ := call(t, client, http.MethodPost, server.URL+"/v1/selections/hosts", `{"vcpus":1000}`); code != http.StatusConflict {
		t.Fatalf("select insufficient: %d", code)
	}
	if code, _ := call(t, client, http.MethodPost, server.URL+"/v1/allocations/release", `{"host_id":"host-a","vcpus":1}`); code != http.StatusOK {
		t.Fatalf("release: %d", code)
	}
	if code, _ := call(t, client, http.MethodPost, server.URL+"/v1/allocations/release", `{"host_id":"missing"}`); code != http.StatusNotFound {
		t.Fatalf("release missing: %d", code)
	}
}

func TestHostRouteErrors(t *testing.T) {
	store := newFakeStore()
	server := newServer(t, store)
	client := server.Client()

	for _, target := range []struct{ method, path string }{
		{http.MethodPost, "/v1/hosts/"},
		{http.MethodPost, "/v1/selections/hosts"},
		{http.MethodPost, "/v1/allocations/release"},
		{http.MethodPost, "/v1/reservations/"},
		{http.MethodPost, "/v1/resource-providers/"},
	} {
		if code, _ := call(t, client, target.method, server.URL+target.path, "{"); code != http.StatusBadRequest {
			t.Fatalf("%s %s: expected 400, got %d", target.method, target.path, code)
		}
	}

	store.getErr = errors.New("db down")
	if code, _ := call(t, client, http.MethodGet, server.URL+"/v1/hosts/host-a", ""); code != http.StatusInternalServerError {
		t.Fatalf("expected internal error, got %d", code)
	}
	if code, _ := call(t, client, http.MethodPost, server.URL+"/v1/hosts/host-a/enable", ""); code != http.StatusInternalServerError {
		t.Fatalf("expected internal error, got %d", code)
	}
	if code, _ := call(t, client, http.MethodPost, server.URL+"/v1/allocations/release", `{"host_id":"host-a"}`); code != http.StatusInternalServerError {
		t.Fatalf("expected internal error, got %d", code)
	}
	store.getErr = nil

	store.listErr = errors.New("db down")
	if code, _ := call(t, client, http.MethodPost, server.URL+"/v1/selections/hosts", `{}`); code != http.StatusInternalServerError {
		t.Fatalf("expected internal error, got %d", code)
	}
	store.listErr = nil

	store.saveErr = errors.New("db down")
	seedHost(store, "host-a")
	if code, _ := call(t, client, http.MethodPost, server.URL+"/v1/hosts/host-a/enable", ""); code != http.StatusInternalServerError {
		t.Fatalf("expected internal error, got %d", code)
	}
	store.saveErr = nil
}

func TestReservationRoutes(t *testing.T) {
	store := newFakeStore()
	server := newServer(t, store)
	client := server.Client()

	if code, _ := call(t, client, http.MethodGet, server.URL+"/v1/reservations/", ""); code != http.StatusBadRequest {
		t.Fatalf("expected missing project id, got %d", code)
	}
	if code, payload := call(t, client, http.MethodPost, server.URL+"/v1/reservations/", `{"host_id":"host-a","project_id":"proj-1"}`); code != http.StatusCreated {
		t.Fatalf("create reservation: %d %s", code, payload)
	}

	var reservationID string
	for id := range store.reservations {
		reservationID = id
	}
	if code, _ := call(t, client, http.MethodGet, server.URL+"/v1/reservations/"+reservationID, ""); code != http.StatusOK {
		t.Fatalf("get reservation: %d", code)
	}
	if code, _ := call(t, client, http.MethodGet, server.URL+"/v1/reservations/missing", ""); code != http.StatusNotFound {
		t.Fatalf("get missing reservation: %d", code)
	}
	if code, _ := call(t, client, http.MethodGet, server.URL+"/v1/reservations/?project_id=proj-1", ""); code != http.StatusOK {
		t.Fatalf("list reservations: %d", code)
	}
	if code, _ := call(t, client, http.MethodDelete, server.URL+"/v1/reservations/"+reservationID, ""); code != http.StatusOK {
		t.Fatalf("delete reservation: %d", code)
	}
}

func TestReservationRouteErrors(t *testing.T) {
	store := newFakeStore()
	server := newServer(t, store)
	client := server.Client()

	store.createResErr = ports.ErrHostRecordNotFound
	if code, _ := call(t, client, http.MethodPost, server.URL+"/v1/reservations/", `{}`); code != http.StatusNotFound {
		t.Fatalf("expected host not found, got %d", code)
	}
	store.createResErr = ports.ErrInsufficientCapacity
	if code, _ := call(t, client, http.MethodPost, server.URL+"/v1/reservations/", `{}`); code != http.StatusConflict {
		t.Fatalf("expected insufficient capacity, got %d", code)
	}
	store.createResErr = errors.New("db down")
	if code, _ := call(t, client, http.MethodPost, server.URL+"/v1/reservations/", `{}`); code != http.StatusInternalServerError {
		t.Fatalf("expected internal error, got %d", code)
	}
	store.createResErr = nil

	store.listResErr = errors.New("db down")
	if code, _ := call(t, client, http.MethodGet, server.URL+"/v1/reservations/?project_id=proj-1", ""); code != http.StatusInternalServerError {
		t.Fatalf("expected internal error, got %d", code)
	}
	store.listResErr = nil

	store.deleteResErr = errors.New("db down")
	if code, _ := call(t, client, http.MethodDelete, server.URL+"/v1/reservations/r", ""); code != http.StatusInternalServerError {
		t.Fatalf("expected internal error, got %d", code)
	}
}

func TestResourceProviderRoutes(t *testing.T) {
	store := newFakeStore()
	server := newServer(t, store)
	client := server.Client()

	if code, payload := call(t, client, http.MethodPost, server.URL+"/v1/resource-providers/", `{"name":"root","traits":["ssd"],"inventories":{"disk":{"total":10}}}`); code != http.StatusCreated {
		t.Fatalf("create provider: %d %s", code, payload)
	}
	rootID := ""
	for id, provider := range store.providers {
		if provider.ParentProviderID == "" {
			rootID = id
		}
	}
	if rootID == "" {
		t.Fatal("expected root provider")
	}
	if code, payload := call(t, client, http.MethodPost, server.URL+"/v1/resource-providers/", `{"uuid":"child","name":"child","parent_provider_id":"`+rootID+`"}`); code != http.StatusCreated {
		t.Fatalf("create child: %d %s", code, payload)
	}
	if code, _ := call(t, client, http.MethodGet, server.URL+"/v1/resource-providers/", ""); code != http.StatusOK {
		t.Fatalf("list providers: %d", code)
	}
	if code, _ := call(t, client, http.MethodGet, server.URL+"/v1/resource-providers/"+rootID, ""); code != http.StatusOK {
		t.Fatalf("get provider: %d", code)
	}
	if code, _ := call(t, client, http.MethodGet, server.URL+"/v1/resource-providers/missing", ""); code != http.StatusNotFound {
		t.Fatalf("get missing provider: %d", code)
	}
	if code, payload := call(t, client, http.MethodPatch, server.URL+"/v1/resource-providers/child", `{"name":"renamed","traits":["gpu"]}`); code != http.StatusOK {
		t.Fatalf("update provider: %d %s", code, payload)
	}
	if code, _ := call(t, client, http.MethodDelete, server.URL+"/v1/resource-providers/"+rootID, ""); code != http.StatusConflict {
		t.Fatalf("delete parent with child: %d", code)
	}
	if code, _ := call(t, client, http.MethodDelete, server.URL+"/v1/resource-providers/child", ""); code != http.StatusNoContent {
		t.Fatalf("delete child: %d", code)
	}
	if code, _ := call(t, client, http.MethodDelete, server.URL+"/v1/resource-providers/"+rootID, ""); code != http.StatusNoContent {
		t.Fatalf("delete root: %d", code)
	}
}

func TestResourceProviderRouteErrors(t *testing.T) {
	store := newFakeStore()
	store.providers["root"] = domain.ResourceProvider{UUID: "root", Name: "root", RootProviderID: "root"}
	server := newServer(t, store)
	client := server.Client()

	if code, _ := call(t, client, http.MethodPatch, server.URL+"/v1/resource-providers/root", "{"); code != http.StatusBadRequest {
		t.Fatalf("expected invalid json, got %d", code)
	}
	if code, _ := call(t, client, http.MethodPost, server.URL+"/v1/resource-providers/", `{"name":" "}`); code != http.StatusConflict {
		t.Fatalf("expected conflict, got %d", code)
	}
	store.providerDel = errors.New("db down")
	if code, _ := call(t, client, http.MethodDelete, server.URL+"/v1/resource-providers/root", ""); code != http.StatusInternalServerError {
		t.Fatalf("expected internal error, got %d", code)
	}
	store.providerDel = nil
	store.providerList = errors.New("db down")
	if code, _ := call(t, client, http.MethodGet, server.URL+"/v1/resource-providers/", ""); code != http.StatusInternalServerError {
		t.Fatalf("expected internal error, got %d", code)
	}
}
