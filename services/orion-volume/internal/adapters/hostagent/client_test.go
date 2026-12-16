package hostagent

import (
	"context"
	"errors"
	"net"
	"testing"

	volumev1 "github.com/horizon/orion/gen/go/volume/v1"
	"github.com/horizon/orion/libs/go/kit/httpx"
	"github.com/horizon/orion/services/orion-volume/internal/ports"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type hostDirectoryStub struct {
	host ports.HostRecord
	err  error
}

func (h hostDirectoryStub) GetHost(context.Context, string) (ports.HostRecord, error) {
	return h.host, h.err
}
func (h hostDirectoryStub) ListHosts(context.Context) ([]ports.HostRecord, error) { return nil, nil }
func (h hostDirectoryStub) SelectHost(context.Context, ports.SelectHostRequest) (ports.HostSelection, error) {
	return ports.HostSelection{}, nil
}
func (h hostDirectoryStub) ReleaseHost(context.Context, ports.ReleaseHostRequest) error { return nil }

type fakeAgentServer struct {
	volumev1.UnimplementedVolumeHostAgentServer
	createErr  error
	deleteErr  error
	observeErr error
	snapshot   error
	devicePath string
	exists     bool
	requestIDs []string
}

func (s *fakeAgentServer) record(ctx context.Context) {
	if values := metadata.ValueFromIncomingContext(ctx, "x-request-id"); len(values) > 0 {
		s.requestIDs = append(s.requestIDs, values[0])
	}
}

func (s *fakeAgentServer) CreateVolume(ctx context.Context, req *volumev1.CreateVolumeRequest) (*volumev1.VolumeResponse, error) {
	s.record(ctx)
	if s.createErr != nil {
		return nil, s.createErr
	}
	return &volumev1.VolumeResponse{VolumeId: req.GetVolumeId(), DevicePath: s.devicePath}, nil
}

func (s *fakeAgentServer) DeleteVolume(ctx context.Context, req *volumev1.DeleteVolumeRequest) (*volumev1.DeleteVolumeResponse, error) {
	s.record(ctx)
	if s.deleteErr != nil {
		return nil, s.deleteErr
	}
	return &volumev1.DeleteVolumeResponse{}, nil
}

func (s *fakeAgentServer) ObserveVolume(ctx context.Context, req *volumev1.ObserveVolumeRequest) (*volumev1.VolumeResponse, error) {
	s.record(ctx)
	if s.observeErr != nil {
		return nil, s.observeErr
	}
	return &volumev1.VolumeResponse{VolumeId: req.GetVolumeId(), Exists: s.exists, DevicePath: s.devicePath}, nil
}

func (s *fakeAgentServer) CreateSnapshot(ctx context.Context, req *volumev1.CreateSnapshotRequest) (*volumev1.SnapshotResponse, error) {
	s.record(ctx)
	if s.snapshot != nil {
		return nil, s.snapshot
	}
	return &volumev1.SnapshotResponse{VolumeId: req.GetVolumeId(), SnapshotId: req.GetSnapshotId()}, nil
}

func (s *fakeAgentServer) DeleteSnapshot(ctx context.Context, req *volumev1.DeleteSnapshotRequest) (*volumev1.DeleteSnapshotResponse, error) {
	s.record(ctx)
	if s.snapshot != nil {
		return nil, s.snapshot
	}
	return &volumev1.DeleteSnapshotResponse{}, nil
}

func (s *fakeAgentServer) RestoreSnapshot(ctx context.Context, req *volumev1.RestoreSnapshotRequest) (*volumev1.SnapshotResponse, error) {
	s.record(ctx)
	if s.snapshot != nil {
		return nil, s.snapshot
	}
	return &volumev1.SnapshotResponse{VolumeId: req.GetVolumeId(), SnapshotId: req.GetSnapshotId()}, nil
}

func startAgent(t *testing.T, impl volumev1.VolumeHostAgentServer) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := grpc.NewServer()
	volumev1.RegisterVolumeHostAgentServer(server, impl)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	return listener.Addr().String()
}

func TestClientRoutesEveryOperationToResolvedHost(t *testing.T) {
	impl := &fakeAgentServer{devicePath: "/dev/orion/vol-1", exists: true}
	addr := startAgent(t, impl)
	client := New("", hostDirectoryStub{host: ports.HostRecord{HostID: "host-a", VolumeHostAgentURL: "http://" + addr}})

	result, err := client.CreateVolume(context.Background(), "host-a", ports.CreateVolumeRequest{VolumeID: "vol-1", SizeGB: 10})
	if err != nil || result.DevicePath != "/dev/orion/vol-1" {
		t.Fatalf("CreateVolume: %v %#v", err, result)
	}
	if err := client.DeleteVolume(context.Background(), "host-a", "vol-1"); err != nil {
		t.Fatalf("DeleteVolume: %v", err)
	}
	observation, err := client.ObserveVolume(context.Background(), "host-a", "vol-1")
	if err != nil || !observation.Exists || observation.DevicePath != "/dev/orion/vol-1" {
		t.Fatalf("ObserveVolume: %v %#v", err, observation)
	}
	if err := client.CreateSnapshot(context.Background(), "host-a", "vol-1", "snap-1"); err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}
	if err := client.DeleteSnapshot(context.Background(), "host-a", "vol-1", "snap-1"); err != nil {
		t.Fatalf("DeleteSnapshot: %v", err)
	}
	if err := client.RestoreSnapshot(context.Background(), "host-a", "vol-1", "snap-1"); err != nil {
		t.Fatalf("RestoreSnapshot: %v", err)
	}
}

func TestClientMapsNotFoundToEmptyObservations(t *testing.T) {
	impl := &fakeAgentServer{
		deleteErr:  status.Error(codes.NotFound, "gone"),
		observeErr: status.Error(codes.NotFound, "gone"),
		snapshot:   status.Error(codes.NotFound, "gone"),
	}
	addr := startAgent(t, impl)
	client := New("grpc://"+addr, nil)

	if err := client.DeleteVolume(context.Background(), "", "vol-1"); err != nil {
		t.Fatalf("DeleteVolume should tolerate not found: %v", err)
	}
	observation, err := client.ObserveVolume(context.Background(), "", "vol-1")
	if err != nil || observation.Exists {
		t.Fatalf("ObserveVolume should report missing: %v %#v", err, observation)
	}
	if err := client.DeleteSnapshot(context.Background(), "", "vol-1", "snap-1"); err != nil {
		t.Fatalf("DeleteSnapshot should tolerate not found: %v", err)
	}
}

func TestClientMapsUnavailableToBackendUnavailable(t *testing.T) {
	impl := &fakeAgentServer{
		createErr:  status.Error(codes.Unavailable, "down"),
		deleteErr:  status.Error(codes.Unavailable, "down"),
		observeErr: status.Error(codes.Unavailable, "down"),
		snapshot:   status.Error(codes.Unavailable, "down"),
	}
	addr := startAgent(t, impl)
	client := New(addr, nil)
	ctx := context.Background()

	if _, err := client.CreateVolume(ctx, "", ports.CreateVolumeRequest{VolumeID: "vol-1", SizeGB: 1}); !errors.Is(err, ports.ErrBackendUnavailable) {
		t.Fatalf("expected backend unavailable, got %v", err)
	}
	if err := client.DeleteVolume(ctx, "", "vol-1"); !errors.Is(err, ports.ErrBackendUnavailable) {
		t.Fatalf("expected backend unavailable, got %v", err)
	}
	if _, err := client.ObserveVolume(ctx, "", "vol-1"); !errors.Is(err, ports.ErrBackendUnavailable) {
		t.Fatalf("expected backend unavailable, got %v", err)
	}
	if err := client.CreateSnapshot(ctx, "", "vol-1", "snap-1"); !errors.Is(err, ports.ErrBackendUnavailable) {
		t.Fatalf("expected backend unavailable, got %v", err)
	}
	if err := client.DeleteSnapshot(ctx, "", "vol-1", "snap-1"); !errors.Is(err, ports.ErrBackendUnavailable) {
		t.Fatalf("expected backend unavailable, got %v", err)
	}
	if err := client.RestoreSnapshot(ctx, "", "vol-1", "snap-1"); !errors.Is(err, ports.ErrBackendUnavailable) {
		t.Fatalf("expected backend unavailable, got %v", err)
	}
}

func TestClientPreservesUnexpectedErrors(t *testing.T) {
	impl := &fakeAgentServer{
		createErr: status.Error(codes.Internal, "boom"),
		snapshot:  status.Error(codes.Internal, "boom"),
	}
	addr := startAgent(t, impl)
	client := New(addr, nil)

	if _, err := client.CreateVolume(context.Background(), "", ports.CreateVolumeRequest{}); status.Code(err) != codes.Internal {
		t.Fatalf("expected internal error, got %v", err)
	}
	if err := client.RestoreSnapshot(context.Background(), "", "vol-1", "snap-1"); status.Code(err) != codes.Internal {
		t.Fatalf("expected internal error, got %v", err)
	}
}

func TestClientEndpointResolution(t *testing.T) {
	addr := startAgent(t, &fakeAgentServer{})
	client := New(addr, hostDirectoryStub{err: errors.New("lookup failed")})
	if err := client.DeleteVolume(context.Background(), "host-a", "vol-1"); err != nil {
		t.Fatalf("expected fallback to resolve, got %v", err)
	}

	missing := New("", hostDirectoryStub{err: errors.New("lookup failed")})
	if err := missing.DeleteVolume(context.Background(), "host-a", "vol-1"); err == nil {
		t.Fatal("expected lookup error")
	}

	noEndpoint := New("", nil)
	if err := noEndpoint.DeleteVolume(context.Background(), "", "vol-1"); err == nil {
		t.Fatal("expected endpoint error")
	}
}

func TestNormalizeAddr(t *testing.T) {
	cases := map[string]string{
		"":                              "",
		"grpc://host-a:50055":           "host-a:50055",
		"http://host-a:8088":            "host-a:50055",
		"https://host-a:8088/":          "host-a:50055",
		"http://host-a:8080/agent":      "host-a:8080",
		"  host-a:50055  ":              "host-a:50055",
		"http://host-a:50055/trailing/": "host-a:50055",
	}
	for input, want := range cases {
		if got := normalizeAddr(input); got != want {
			t.Fatalf("normalizeAddr(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestWithRequestIDPropagatesHeader(t *testing.T) {
	ctx := httpx.WithRequestID(context.Background(), "req-123")
	metadataValues := metadataFromContext(withRequestID(ctx))
	if len(metadataValues) != 1 || metadataValues[0] != "req-123" {
		t.Fatalf("unexpected metadata: %#v", metadataValues)
	}
	if withRequestID(context.Background()) == nil {
		t.Fatal("expected context without request id to pass through")
	}
}

func metadataFromContext(ctx context.Context) []string {
	md, ok := metadata.FromOutgoingContext(ctx)
	if !ok {
		return nil
	}
	return md.Get("x-request-id")
}
