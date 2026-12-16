package grpcadapter

import (
	"context"
	"errors"
	"testing"

	placementv1 "github.com/horizon/orion/gen/go/placement/v1"
	"github.com/horizon/orion/services/orion-placement/internal/application"
	"github.com/horizon/orion/services/orion-placement/internal/domain"
	"github.com/horizon/orion/services/orion-placement/internal/ports"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type storeFake struct {
	hosts  map[string]domain.Host
	getErr error
}

func (s *storeFake) SaveHost(_ context.Context, h domain.Host) error {
	s.hosts[h.HostID] = h
	return nil
}
func (s *storeFake) GetHost(_ context.Context, id string) (domain.Host, error) {
	if s.getErr != nil {
		return domain.Host{}, s.getErr
	}
	h, ok := s.hosts[id]
	if !ok {
		return domain.Host{}, ports.ErrHostRecordNotFound
	}
	return h, nil
}
func (s *storeFake) ListHosts(context.Context) ([]domain.Host, error) { return nil, nil }
func (s *storeFake) UpdateAllocation(context.Context, domain.AllocationUpdate) (domain.Host, error) {
	return domain.Host{}, nil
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

func TestRegisterHost(t *testing.T) {
	store := &storeFake{hosts: map[string]domain.Host{}}
	server := NewServer(application.NewService(store))

	if _, err := server.RegisterHost(context.Background(), &placementv1.RegisterHostRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected invalid argument, got %v", err)
	}

	response, err := server.RegisterHost(context.Background(), &placementv1.RegisterHostRequest{
		HostId:             "host-a",
		CellId:             "cell-a",
		NodeAgentUrl:       "http://host-a:8084",
		VolumeHostAgentUrl: "grpc://host-a:50055",
		VcpusTotal:         8,
		MemoryMbTotal:      8192,
		DiskGbTotal:        100,
		Traits:             []string{"general"},
		AvailabilityZone:   "az-1",
	})
	if err != nil {
		t.Fatalf("RegisterHost: %v", err)
	}
	if !response.GetAccepted() || response.GetHostId() != "host-a" || response.GetGeneration() != 1 {
		t.Fatalf("unexpected response: %#v", response)
	}
	host := store.hosts["host-a"]
	if host.CellID != "cell-a" || !host.Enabled || host.AvailabilityZone != "az-1" || host.Inventory.VCPUsTotal != 8 {
		t.Fatalf("unexpected host mapping: %#v", host)
	}
}

func TestHeartbeat(t *testing.T) {
	store := &storeFake{hosts: map[string]domain.Host{}}
	server := NewServer(application.NewService(store))

	if _, err := server.Heartbeat(context.Background(), &placementv1.HeartbeatRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected invalid argument, got %v", err)
	}

	response, err := server.Heartbeat(context.Background(), &placementv1.HeartbeatRequest{
		Host: &placementv1.RegisterHostRequest{HostId: "host-a", CellId: "cell-a", VcpusTotal: 4},
	})
	if err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	if !response.GetAccepted() || response.GetHostId() != "host-a" {
		t.Fatalf("unexpected response: %#v", response)
	}
}

func TestHeartbeatStoreFailure(t *testing.T) {
	store := &storeFake{hosts: map[string]domain.Host{}, getErr: errors.New("db down")}
	server := NewServer(application.NewService(store))

	if _, err := server.Heartbeat(context.Background(), &placementv1.HeartbeatRequest{
		Host: &placementv1.RegisterHostRequest{HostId: "host-a"},
	}); status.Code(err) != codes.Internal {
		t.Fatalf("expected internal error, got %v", err)
	}
}
