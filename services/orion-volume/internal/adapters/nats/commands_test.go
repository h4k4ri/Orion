package nats

import (
	"context"
	"errors"
	"testing"

	volumekit "github.com/horizon/orion/libs/go/kit/volume"
	"github.com/horizon/orion/services/orion-volume/internal/application"
	"github.com/horizon/orion/services/orion-volume/internal/ports"
)

type checkerFake struct {
	processed bool
	err       error
	calls     int
	lastID    string
	lastOp    string
	lastName  string
}

func (c *checkerFake) CheckAndMark(_ context.Context, messageID, operationID, handler string) (bool, error) {
	c.calls++
	c.lastID = messageID
	c.lastOp = operationID
	c.lastName = handler
	return c.processed, c.err
}

type storeFake struct {
	volumes map[string]volumekit.Volume
}

func newStoreFake() *storeFake { return &storeFake{volumes: map[string]volumekit.Volume{}} }

func (s *storeFake) SaveVolume(_ context.Context, v volumekit.Volume) error {
	s.volumes[v.ID] = v
	return nil
}
func (s *storeFake) GetVolume(_ context.Context, id string) (volumekit.Volume, error) {
	v, ok := s.volumes[id]
	if !ok {
		return volumekit.Volume{}, ports.ErrVolumeRecordNotFound
	}
	return v, nil
}
func (s *storeFake) ListVolumes(context.Context) ([]volumekit.Volume, error) { return nil, nil }
func (s *storeFake) DeleteVolume(_ context.Context, id string) error {
	delete(s.volumes, id)
	return nil
}

type agentFake struct{}

func (agentFake) CreateVolume(context.Context, string, ports.CreateVolumeRequest) (ports.CreateVolumeResult, error) {
	return ports.CreateVolumeResult{DevicePath: "/dev/orion/new"}, nil
}
func (agentFake) DeleteVolume(context.Context, string, string) error { return nil }
func (agentFake) ObserveVolume(context.Context, string, string) (ports.VolumeObservation, error) {
	return ports.VolumeObservation{Exists: true}, nil
}
func (agentFake) CreateSnapshot(context.Context, string, string, string) error  { return nil }
func (agentFake) DeleteSnapshot(context.Context, string, string, string) error  { return nil }
func (agentFake) RestoreSnapshot(context.Context, string, string, string) error { return nil }

type hostsFake struct{}

func (hostsFake) GetHost(context.Context, string) (ports.HostRecord, error) {
	return ports.HostRecord{}, nil
}
func (hostsFake) ListHosts(context.Context) ([]ports.HostRecord, error) { return nil, nil }
func (hostsFake) SelectHost(context.Context, ports.SelectHostRequest) (ports.HostSelection, error) {
	return ports.HostSelection{HostID: "host-a"}, nil
}
func (hostsFake) ReleaseHost(context.Context, ports.ReleaseHostRequest) error { return nil }

func newHandler(t *testing.T, checker *checkerFake) (*CommandHandler, *storeFake) {
	t.Helper()
	store := newStoreFake()
	service := application.NewService(store, agentFake{}, hostsFake{}, nil, "cell-a")
	return NewCommandHandler(service, nil), store
}

func TestHandleVolumeCommandDispatchesCreate(t *testing.T) {
	checker := &checkerFake{}
	store := newStoreFake()
	service := application.NewService(store, agentFake{}, hostsFake{}, nil, "cell-a")
	handler := NewCommandHandler(service, nil)
	handler.idempotency = checker

	payload := []byte(`{"message_id":"msg-1","operation_id":"op-1","action":"create_volume","payload":{"project_id":"proj-1","name":"data","size_gb":5}}`)
	if err := handler.HandleVolumeCommand(context.Background(), "orion.command.volume.create", payload, nil); err != nil {
		t.Fatalf("HandleVolumeCommand: %v", err)
	}
	if checker.lastID != "msg-1" || checker.lastOp != "op-1" || checker.lastName != "volume" {
		t.Fatalf("unexpected idempotency call: %#v", checker)
	}
	if len(store.volumes) != 1 {
		t.Fatalf("expected volume created, got %#v", store.volumes)
	}
}

func TestHandleVolumeCommandUsesTransportMessageID(t *testing.T) {
	checker := &checkerFake{processed: true}
	handler, _ := newHandler(t, checker)
	handler.idempotency = checker

	payload := []byte(`{"message_id":"msg-body","action":"delete_volume","payload":{"volume_id":"vol-1"}}`)
	if err := handler.HandleVolumeCommand(context.Background(), "subject", payload, map[string][]string{"Nats-Msg-Id": {"msg-header"}}); err != nil {
		t.Fatalf("HandleVolumeCommand: %v", err)
	}
	if checker.lastID != "msg-header" {
		t.Fatalf("expected header message id, got %q", checker.lastID)
	}
}

func TestHandleVolumeCommandValidatesInput(t *testing.T) {
	checker := &checkerFake{}
	handler, _ := newHandler(t, checker)
	handler.idempotency = checker

	if err := handler.HandleVolumeCommand(context.Background(), "subject", []byte("{"), nil); err == nil {
		t.Fatal("expected unmarshal error")
	}

	if err := handler.HandleVolumeCommand(context.Background(), "subject", []byte(`{"action":"delete_volume"}`), nil); err == nil {
		t.Fatal("expected missing message id error")
	}

	checker.err = errors.New("db down")
	if err := handler.HandleVolumeCommand(context.Background(), "subject", []byte(`{"message_id":"m","action":"delete_volume"}`), nil); err == nil {
		t.Fatal("expected idempotency error")
	}
}

func TestHandleVolumeCommandUnknownAction(t *testing.T) {
	checker := &checkerFake{}
	handler, _ := newHandler(t, checker)
	handler.idempotency = checker

	if err := handler.HandleVolumeCommand(context.Background(), "subject", []byte(`{"message_id":"m","action":"explode"}`), nil); err == nil {
		t.Fatal("expected unknown action error")
	}
}

func TestHandleVolumeCommandPayloadErrors(t *testing.T) {
	checker := &checkerFake{}
	handler, _ := newHandler(t, checker)
	handler.idempotency = checker

	for _, action := range []string{"create_volume", "delete_volume", "attach_volume", "detach_volume"} {
		payload := []byte(`{"message_id":"m","action":"` + action + `","payload":"not-an-object"}`)
		if err := handler.HandleVolumeCommand(context.Background(), "subject", payload, nil); err == nil {
			t.Fatalf("%s: expected payload error", action)
		}
	}
}

func TestHandleVolumeCommandAttachAndDetach(t *testing.T) {
	checker := &checkerFake{}
	handler, store := newHandler(t, checker)
	handler.idempotency = checker

	store.volumes["vol-1"] = volumekit.Volume{ID: "vol-1", HostID: "host-a", Status: "available"}
	if err := handler.HandleVolumeCommand(context.Background(), "subject", []byte(`{"message_id":"m1","action":"attach_volume","payload":{"server_id":"srv-1"}}`), nil); !errors.Is(err, application.ErrVolumeNotFound) {
		t.Fatalf("expected attach on empty volume id to fail, got %v", err)
	}
	if err := handler.HandleVolumeCommand(context.Background(), "subject", []byte(`{"message_id":"m2","action":"detach_volume","payload":{"volume_id":"vol-1"}}`), nil); !errors.Is(err, application.ErrVolumeNotAttached) {
		t.Fatalf("expected not attached, got %v", err)
	}
}

func TestHandleVolumeCommandDelete(t *testing.T) {
	checker := &checkerFake{}
	handler, store := newHandler(t, checker)
	handler.idempotency = checker

	store.volumes["vol-1"] = volumekit.Volume{ID: "vol-1", HostID: "host-a", Status: "available"}
	if err := handler.HandleVolumeCommand(context.Background(), "subject", []byte(`{"message_id":"m","action":"delete_volume","payload":{"volume_id":"vol-1"}}`), nil); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if len(store.volumes) != 0 {
		t.Fatalf("expected volume deleted, got %#v", store.volumes)
	}
}
