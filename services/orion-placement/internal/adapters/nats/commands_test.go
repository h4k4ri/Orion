package nats

import (
	"context"
	"errors"
	"testing"

	"github.com/horizon/orion/services/orion-placement/internal/application"
	"github.com/horizon/orion/services/orion-placement/internal/domain"
	"github.com/horizon/orion/services/orion-placement/internal/ports"
)

type checkerFake struct {
	processed bool
	err       error
	lastID    string
}

func (c *checkerFake) CheckAndMark(_ context.Context, messageID, _, handler string) (bool, error) {
	c.lastID = messageID
	if handler != "placement" {
		return false, errors.New("unexpected handler")
	}
	return c.processed, c.err
}

type storeFake struct {
	hosts map[string]domain.Host
}

func newStoreFake() *storeFake { return &storeFake{hosts: map[string]domain.Host{}} }

func (s *storeFake) SaveHost(_ context.Context, h domain.Host) error {
	s.hosts[h.HostID] = h
	return nil
}
func (s *storeFake) GetHost(_ context.Context, id string) (domain.Host, error) {
	h, ok := s.hosts[id]
	if !ok {
		return domain.Host{}, ports.ErrHostRecordNotFound
	}
	return h, nil
}
func (s *storeFake) ListHosts(context.Context) ([]domain.Host, error) {
	items := make([]domain.Host, 0, len(s.hosts))
	for _, h := range s.hosts {
		items = append(items, h)
	}
	return items, nil
}
func (s *storeFake) UpdateAllocation(_ context.Context, req domain.AllocationUpdate) (domain.Host, error) {
	h := s.hosts[req.HostID]
	h.Generation++
	s.hosts[h.HostID] = h
	return h, nil
}
func (s *storeFake) CreateReservation(context.Context, domain.Reservation) error { return nil }
func (s *storeFake) GetReservation(context.Context, string) (domain.Reservation, error) {
	return domain.Reservation{}, nil
}
func (s *storeFake) DeleteReservation(context.Context, string) error { return nil }
func (s *storeFake) DeleteReservationByHostAndProject(context.Context, string, string) error {
	return nil
}
func (s *storeFake) ListReservationsByProject(context.Context, string) ([]domain.Reservation, error) {
	return nil, nil
}
func (s *storeFake) CountProjectInstancesOnHost(context.Context, string, string) (int, error) {
	return 0, nil
}
func (s *storeFake) CleanupExpiredReservations(context.Context) (int64, error) { return 0, nil }

func newHandler(t *testing.T, store *storeFake, checker *checkerFake) *CommandHandler {
	t.Helper()
	handler := NewCommandHandler(application.NewService(store), nil)
	handler.idempotency = checker
	return handler
}

func TestHandlePlacementCommandRegistersHost(t *testing.T) {
	store := newStoreFake()
	checker := &checkerFake{}
	handler := newHandler(t, store, checker)

	payload := []byte(`{"message_id":"msg-1","operation_id":"op-1","action":"register_host","payload":{"host_id":"host-a","cell_id":"cell-a","vcpus":8,"memory_mb":8192,"disk_gb":100}}`)
	if err := handler.HandlePlacementCommand(context.Background(), "subject", payload, nil); err != nil {
		t.Fatalf("HandlePlacementCommand: %v", err)
	}
	if checker.lastID != "msg-1" {
		t.Fatalf("expected message id, got %q", checker.lastID)
	}
	if _, ok := store.hosts["host-a"]; !ok {
		t.Fatal("expected host registered")
	}
}

func TestHandlePlacementCommandUsesHeadersAndDeduplicates(t *testing.T) {
	store := newStoreFake()
	checker := &checkerFake{processed: true}
	handler := newHandler(t, store, checker)

	payload := []byte(`{"message_id":"body","action":"release_host","payload":{"host_id":"host-a"}}`)
	if err := handler.HandlePlacementCommand(context.Background(), "subject", payload, map[string][]string{"Nats-Msg-Id": {"header"}}); err != nil {
		t.Fatalf("HandlePlacementCommand: %v", err)
	}
	if checker.lastID != "header" {
		t.Fatalf("expected header id, got %q", checker.lastID)
	}
}

func TestHandlePlacementCommandValidatesInput(t *testing.T) {
	store := newStoreFake()
	checker := &checkerFake{}
	handler := newHandler(t, store, checker)

	if err := handler.HandlePlacementCommand(context.Background(), "subject", []byte("{"), nil); err == nil {
		t.Fatal("expected unmarshal error")
	}
	if err := handler.HandlePlacementCommand(context.Background(), "subject", []byte(`{"action":"release_host"}`), nil); err == nil {
		t.Fatal("expected missing message id error")
	}
	checker.err = errors.New("db down")
	if err := handler.HandlePlacementCommand(context.Background(), "subject", []byte(`{"message_id":"m","action":"release_host"}`), nil); err == nil {
		t.Fatal("expected idempotency error")
	}
	checker.err = nil
	if err := handler.HandlePlacementCommand(context.Background(), "subject", []byte(`{"message_id":"m","action":"explode"}`), nil); err == nil {
		t.Fatal("expected unknown action error")
	}
}

func TestHandlePlacementCommandPayloadErrors(t *testing.T) {
	checker := &checkerFake{}
	handler := newHandler(t, newStoreFake(), checker)

	for _, action := range []string{"register_host", "select_host", "release_host"} {
		payload := []byte(`{"message_id":"m","action":"` + action + `","payload":"bad"}`)
		if err := handler.HandlePlacementCommand(context.Background(), "subject", payload, nil); err == nil {
			t.Fatalf("%s: expected payload error", action)
		}
	}
}

func TestHandlePlacementCommandSelectAndRelease(t *testing.T) {
	store := newStoreFake()
	store.hosts["host-a"] = domain.Host{
		HostID:             "host-a",
		CellID:             "cell-a",
		Enabled:            true,
		NodeAgentURL:       "http://host-a:8084",
		VolumeHostAgentURL: "grpc://host-a:50055",
		Inventory:          domain.Inventory{VCPUsTotal: 8, MemoryMBTotal: 8192, DiskGBTotal: 100},
		Generation:         1,
	}
	handler := newHandler(t, store, &checkerFake{})

	if err := handler.HandlePlacementCommand(context.Background(), "subject", []byte(`{"message_id":"m1","action":"select_host","payload":{"vcpus":1}}`), nil); err != nil {
		t.Fatalf("select: %v", err)
	}
	if err := handler.HandlePlacementCommand(context.Background(), "subject", []byte(`{"message_id":"m2","action":"select_host","payload":{"vcpus":1000}}`), nil); !errors.Is(err, application.ErrNoValidHost) {
		t.Fatalf("expected no valid host, got %v", err)
	}
	if err := handler.HandlePlacementCommand(context.Background(), "subject", []byte(`{"message_id":"m3","action":"release_host","payload":{"host_id":"host-a","vcpus":1}}`), nil); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := handler.HandlePlacementCommand(context.Background(), "subject", []byte(`{"message_id":"m4","action":"release_host","payload":{"host_id":"missing"}}`), nil); !errors.Is(err, application.ErrHostNotFound) {
		t.Fatalf("expected host not found, got %v", err)
	}
}
