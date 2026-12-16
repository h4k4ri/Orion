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

	volumekit "github.com/horizon/orion/libs/go/kit/volume"
	"github.com/horizon/orion/services/orion-volume/internal/application"
	"github.com/horizon/orion/services/orion-volume/internal/ports"
)

type memoryStore struct {
	volumes   map[string]volumekit.Volume
	snapshots map[string]volumekit.VolumeSnapshot
}

func newMemoryStore() *memoryStore {
	return &memoryStore{volumes: map[string]volumekit.Volume{}, snapshots: map[string]volumekit.VolumeSnapshot{}}
}

func (s *memoryStore) SaveVolume(_ context.Context, v volumekit.Volume) error {
	s.volumes[v.ID] = v
	return nil
}
func (s *memoryStore) GetVolume(_ context.Context, id string) (volumekit.Volume, error) {
	v, ok := s.volumes[id]
	if !ok {
		return volumekit.Volume{}, ports.ErrVolumeRecordNotFound
	}
	return v, nil
}
func (s *memoryStore) ListVolumes(context.Context) ([]volumekit.Volume, error) {
	items := make([]volumekit.Volume, 0, len(s.volumes))
	for _, v := range s.volumes {
		items = append(items, v)
	}
	return items, nil
}
func (s *memoryStore) DeleteVolume(_ context.Context, id string) error {
	delete(s.volumes, id)
	return nil
}
func (s *memoryStore) SaveSnapshot(_ context.Context, item volumekit.VolumeSnapshot) error {
	s.snapshots[item.ID] = item
	return nil
}
func (s *memoryStore) GetSnapshot(_ context.Context, id string) (volumekit.VolumeSnapshot, error) {
	item, ok := s.snapshots[id]
	if !ok {
		return volumekit.VolumeSnapshot{}, ports.ErrSnapshotRecordNotFound
	}
	return item, nil
}
func (s *memoryStore) ListSnapshots(_ context.Context, projectID, volumeID string) ([]volumekit.VolumeSnapshot, error) {
	items := make([]volumekit.VolumeSnapshot, 0)
	for _, item := range s.snapshots {
		if (projectID == "" || item.ProjectID == projectID) && (volumeID == "" || item.VolumeID == volumeID) {
			items = append(items, item)
		}
	}
	return items, nil
}
func (s *memoryStore) DeleteSnapshot(_ context.Context, id string) error {
	delete(s.snapshots, id)
	return nil
}

type volumeOnlyStore struct {
	volumes map[string]volumekit.Volume
}

func (s *volumeOnlyStore) SaveVolume(_ context.Context, v volumekit.Volume) error {
	s.volumes[v.ID] = v
	return nil
}
func (s *volumeOnlyStore) GetVolume(_ context.Context, id string) (volumekit.Volume, error) {
	v, ok := s.volumes[id]
	if !ok {
		return volumekit.Volume{}, ports.ErrVolumeRecordNotFound
	}
	return v, nil
}
func (s *volumeOnlyStore) ListVolumes(context.Context) ([]volumekit.Volume, error) {
	return nil, nil
}
func (s *volumeOnlyStore) DeleteVolume(context.Context, string) error { return nil }

type okAgent struct{}

func (okAgent) CreateVolume(context.Context, string, ports.CreateVolumeRequest) (ports.CreateVolumeResult, error) {
	return ports.CreateVolumeResult{DevicePath: "/dev/orion/new"}, nil
}
func (okAgent) DeleteVolume(context.Context, string, string) error { return nil }
func (okAgent) ObserveVolume(context.Context, string, string) (ports.VolumeObservation, error) {
	return ports.VolumeObservation{Exists: true}, nil
}
func (okAgent) CreateSnapshot(context.Context, string, string, string) error  { return nil }
func (okAgent) DeleteSnapshot(context.Context, string, string, string) error  { return nil }
func (okAgent) RestoreSnapshot(context.Context, string, string, string) error { return nil }

type fixedHosts struct {
	selection ports.HostSelection
	err       error
}

func (h fixedHosts) GetHost(context.Context, string) (ports.HostRecord, error) {
	return ports.HostRecord{}, nil
}
func (h fixedHosts) ListHosts(context.Context) ([]ports.HostRecord, error) { return nil, nil }
func (h fixedHosts) SelectHost(context.Context, ports.SelectHostRequest) (ports.HostSelection, error) {
	return h.selection, h.err
}
func (h fixedHosts) ReleaseHost(context.Context, ports.ReleaseHostRequest) error { return nil }

type failingAgent struct{ err error }

func (a failingAgent) CreateVolume(context.Context, string, ports.CreateVolumeRequest) (ports.CreateVolumeResult, error) {
	return ports.CreateVolumeResult{}, a.err
}
func (a failingAgent) DeleteVolume(context.Context, string, string) error { return a.err }
func (a failingAgent) ObserveVolume(context.Context, string, string) (ports.VolumeObservation, error) {
	return ports.VolumeObservation{}, a.err
}
func (a failingAgent) CreateSnapshot(context.Context, string, string, string) error  { return a.err }
func (a failingAgent) DeleteSnapshot(context.Context, string, string, string) error  { return a.err }
func (a failingAgent) RestoreSnapshot(context.Context, string, string, string) error { return a.err }

func newTestServer(t *testing.T, store ports.VolumeStore, agent ports.HostAgent, hosts ports.HostDirectory) *httptest.Server {
	t.Helper()
	service := application.NewService(store, agent, hosts, nil, "cell-a")
	handler := NewHandler(slog.New(slog.NewTextHandler(io.Discard, nil)), service)
	server := httptest.NewServer(handler.Routes())
	t.Cleanup(server.Close)
	return server
}

func doJSON(t *testing.T, client *http.Client, method, url, body string) (int, string) {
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

func TestVolumeRoutesLifecycle(t *testing.T) {
	store := newMemoryStore()
	server := newTestServer(t, store, okAgent{}, fixedHosts{selection: ports.HostSelection{HostID: "host-a", CellID: "cell-a"}})
	client := server.Client()

	if code, _ := doJSON(t, client, http.MethodGet, server.URL+"/healthz", ""); code != http.StatusOK {
		t.Fatalf("healthz: %d", code)
	}
	if code, _ := doJSON(t, client, http.MethodGet, server.URL+"/readyz", ""); code != http.StatusOK {
		t.Fatalf("readyz: %d", code)
	}

	code, payload := doJSON(t, client, http.MethodPost, server.URL+"/v1/volumes/", `{"project_id":"proj-1","name":"data","size_gb":10}`)
	if code != http.StatusCreated {
		t.Fatalf("create volume: %d %s", code, payload)
	}
	volumeID := store.listIDs()[0]

	if code, _ := doJSON(t, client, http.MethodGet, server.URL+"/v1/volumes/", ""); code != http.StatusOK {
		t.Fatalf("list volumes: %d", code)
	}
	if code, _ := doJSON(t, client, http.MethodGet, server.URL+"/v1/volumes/"+volumeID, ""); code != http.StatusOK {
		t.Fatalf("get volume: %d", code)
	}
	if code, _ := doJSON(t, client, http.MethodGet, server.URL+"/v1/volumes/missing", ""); code != http.StatusNotFound {
		t.Fatalf("get missing volume: %d", code)
	}

	if code, payload := doJSON(t, client, http.MethodPost, server.URL+"/v1/volumes/"+volumeID+"/attach", `{"server_id":"srv-1"}`); code != http.StatusOK {
		t.Fatalf("attach: %d %s", code, payload)
	}
	if code, payload := doJSON(t, client, http.MethodPost, server.URL+"/v1/volumes/"+volumeID+"/attach", `{"server_id":"srv-2"}`); code != http.StatusConflict {
		t.Fatalf("attach in use: %d %s", code, payload)
	}
	if code, payload := doJSON(t, client, http.MethodPost, server.URL+"/v1/volumes/"+volumeID+"/detach", ""); code != http.StatusOK {
		t.Fatalf("detach: %d %s", code, payload)
	}
	if code, _ := doJSON(t, client, http.MethodPost, server.URL+"/v1/volumes/"+volumeID+"/detach", ""); code != http.StatusConflict {
		t.Fatalf("detach again: %d", code)
	}

	if code, payload := doJSON(t, client, http.MethodPost, server.URL+"/v1/snapshots/", `{"project_id":"proj-1","volume_id":"`+volumeID+`","name":"snap"}`); code != http.StatusCreated {
		t.Fatalf("create snapshot: %d %s", code, payload)
	}
	var snapshotID string
	for id := range store.snapshots {
		snapshotID = id
	}
	if code, _ := doJSON(t, client, http.MethodGet, server.URL+"/v1/snapshots/?project_id=proj-1", ""); code != http.StatusOK {
		t.Fatalf("list snapshots: %d", code)
	}
	if code, _ := doJSON(t, client, http.MethodGet, server.URL+"/v1/snapshots/"+snapshotID, ""); code != http.StatusOK {
		t.Fatalf("get snapshot: %d", code)
	}
	if code, _ := doJSON(t, client, http.MethodPost, server.URL+"/v1/snapshots/"+snapshotID+"/restore", ""); code != http.StatusOK {
		t.Fatalf("restore snapshot: %d", code)
	}
	if code, _ := doJSON(t, client, http.MethodDelete, server.URL+"/v1/snapshots/"+snapshotID, ""); code != http.StatusNoContent {
		t.Fatalf("delete snapshot: %d", code)
	}
	if code, _ := doJSON(t, client, http.MethodGet, server.URL+"/v1/snapshots/"+snapshotID, ""); code != http.StatusNotFound {
		t.Fatalf("get deleted snapshot: %d", code)
	}
	if code, _ := doJSON(t, client, http.MethodDelete, server.URL+"/v1/volumes/"+volumeID, ""); code != http.StatusNoContent {
		t.Fatalf("delete volume: %d", code)
	}
}

func (s *memoryStore) listIDs() []string {
	ids := make([]string, 0, len(s.volumes))
	for id := range s.volumes {
		ids = append(ids, id)
	}
	return ids
}

func TestVolumeRoutesRejectInvalidPayloads(t *testing.T) {
	server := newTestServer(t, newMemoryStore(), okAgent{}, fixedHosts{})
	client := server.Client()

	targets := []struct{ method, path string }{
		{http.MethodPost, "/v1/volumes/"},
		{http.MethodPost, "/v1/volumes/vol-1/attach"},
		{http.MethodPost, "/v1/snapshots/"},
	}
	for _, target := range targets {
		code, _ := doJSON(t, client, target.method, server.URL+target.path, "{")
		if code != http.StatusBadRequest {
			t.Fatalf("%s %s expected 400, got %d", target.method, target.path, code)
		}
	}
}

func TestVolumeRoutesServiceErrors(t *testing.T) {
	store := newMemoryStore()
	store.volumes["vol-1"] = volumekit.Volume{ID: "vol-1", ProjectID: "proj-1", HostID: "host-a", Status: "available", SizeGB: 5, CreatedAt: time.Now().UTC()}
	server := newTestServer(t, store, failingAgent{err: ports.ErrBackendUnavailable}, fixedHosts{})
	client := server.Client()

	code, _ := doJSON(t, client, http.MethodPost, server.URL+"/v1/volumes/", `{"project_id":"proj-1","name":"data","size_gb":10}`)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("expected backend unavailable, got %d", code)
	}

	store.snapshots["snap-1"] = volumekit.VolumeSnapshot{ID: "snap-1", VolumeID: "vol-1", ProjectID: "proj-1"}
	code, _ = doJSON(t, client, http.MethodPost, server.URL+"/v1/snapshots/snap-1/restore", "")
	if code != http.StatusServiceUnavailable {
		t.Fatalf("expected restore backend unavailable, got %d", code)
	}
	code, _ = doJSON(t, client, http.MethodDelete, server.URL+"/v1/snapshots/snap-1", "")
	if code != http.StatusServiceUnavailable {
		t.Fatalf("expected delete snapshot backend unavailable, got %d", code)
	}
	code, _ = doJSON(t, client, http.MethodPost, server.URL+"/v1/snapshots/", `{"project_id":"proj-1","volume_id":"vol-1","name":"snap"}`)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("expected create snapshot backend unavailable, got %d", code)
	}
	code, _ = doJSON(t, client, http.MethodDelete, server.URL+"/v1/volumes/vol-1", "")
	if code != http.StatusServiceUnavailable {
		t.Fatalf("expected delete volume backend unavailable, got %d", code)
	}
}

func TestVolumeRoutesSnapshotUnsupported(t *testing.T) {
	store := &volumeOnlyStore{volumes: map[string]volumekit.Volume{}}
	server := newTestServer(t, store, okAgent{}, fixedHosts{})
	client := server.Client()

	code, _ := doJSON(t, client, http.MethodGet, server.URL+"/v1/snapshots/", "")
	if code != http.StatusNotImplemented {
		t.Fatalf("expected 501, got %d", code)
	}
}

func TestWriteServiceErrorMappings(t *testing.T) {
	cases := []struct {
		err  error
		code int
	}{
		{application.ErrBackendUnavailable, http.StatusServiceUnavailable},
		{application.ErrVolumeNotFound, http.StatusNotFound},
		{application.ErrInvalidSize, http.StatusBadRequest},
		{application.ErrVolumeInUse, http.StatusConflict},
		{application.ErrVolumeNotAttached, http.StatusConflict},
		{application.ErrNoEligibleHost, http.StatusConflict},
		{application.ErrHostMismatch, http.StatusConflict},
		{application.ErrQuotaExceeded, http.StatusTooManyRequests},
		{application.ErrSnapshotNotFound, http.StatusNotFound},
		{application.ErrSnapshotUnsupported, http.StatusNotImplemented},
		{application.ErrSnapshotInUse, http.StatusConflict},
		{errors.New("boom"), http.StatusInternalServerError},
	}
	handler := NewHandler(slog.New(slog.NewTextHandler(io.Discard, nil)), application.NewService(newMemoryStore(), okAgent{}, fixedHosts{}, nil, "cell-a"))
	for _, tc := range cases {
		recorder := httptest.NewRecorder()
		handler.writeServiceError(recorder, tc.err)
		if recorder.Code != tc.code {
			t.Fatalf("error %v expected %d, got %d", tc.err, tc.code, recorder.Code)
		}
	}
}

func TestCreateVolumeRejectsInvalidSize(t *testing.T) {
	server := newTestServer(t, newMemoryStore(), okAgent{}, fixedHosts{})
	code, _ := doJSON(t, server.Client(), http.MethodPost, server.URL+"/v1/volumes/", `{"project_id":"proj-1","size_gb":0}`)
	if code != http.StatusBadRequest {
		t.Fatalf("expected invalid size, got %d", code)
	}
}
