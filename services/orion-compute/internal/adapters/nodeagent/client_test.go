package nodeagent

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"

	nodev1 "github.com/horizon/orion/gen/go/node/v1"
	"github.com/horizon/orion/libs/go/kit/compute"
	"github.com/horizon/orion/libs/go/kit/httpx"
	"github.com/horizon/orion/libs/go/kit/image"
	networkkit "github.com/horizon/orion/libs/go/kit/network"
	volumekit "github.com/horizon/orion/libs/go/kit/volume"
	"github.com/horizon/orion/services/orion-compute/internal/ports"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/emptypb"
)

const bufSize = 1024 * 1024

var (
	mockServer *mockNodeAgentServer
	lis        *bufconn.Listener
	mu         sync.Mutex
)

type mockNodeAgentServer struct {
	nodev1.UnimplementedNodeAgentServiceServer
	capturedImage *nodev1.ImageSpec

	buildErr       error
	destroySuccess bool
	destroyError   string
	destroyErr     error
	attachSuccess  bool
	attachError    string
	attachErr      error
	detachSuccess  bool
	detachError    string
	detachErr      error
	observeStatus  string
	observeErr     error
}

func (m *mockNodeAgentServer) BuildInstance(ctx context.Context, req *nodev1.BuildInstanceRequest) (*nodev1.BuildInstanceResponse, error) {
	if m.buildErr != nil {
		return nil, m.buildErr
	}
	mu.Lock()
	m.capturedImage = req.Spec.Image
	mu.Unlock()
	return &nodev1.BuildInstanceResponse{
		DomainName: "orion-srv-1",
		Status:     "active",
		DiskPath:   "/var/lib/orion/node-agent/srv-1.qcow2",
	}, nil
}

func (m *mockNodeAgentServer) DestroyInstance(ctx context.Context, req *nodev1.DestroyInstanceRequest) (*nodev1.DestroyInstanceResponse, error) {
	if m.destroyErr != nil {
		return nil, m.destroyErr
	}
	return &nodev1.DestroyInstanceResponse{Success: m.destroySuccess, Error: m.destroyError}, nil
}

func (m *mockNodeAgentServer) AttachVolume(ctx context.Context, req *nodev1.AttachVolumeRequest) (*nodev1.AttachVolumeResponse, error) {
	if m.attachErr != nil {
		return nil, m.attachErr
	}
	return &nodev1.AttachVolumeResponse{Success: m.attachSuccess, Error: m.attachError}, nil
}

func (m *mockNodeAgentServer) DetachVolume(ctx context.Context, req *nodev1.DetachVolumeRequest) (*nodev1.DetachVolumeResponse, error) {
	if m.detachErr != nil {
		return nil, m.detachErr
	}
	return &nodev1.DetachVolumeResponse{Success: m.detachSuccess, Error: m.detachError}, nil
}

func (m *mockNodeAgentServer) ObserveInstance(ctx context.Context, req *nodev1.ObserveInstanceRequest) (*nodev1.ObserveInstanceResponse, error) {
	if m.observeErr != nil {
		return nil, m.observeErr
	}
	return &nodev1.ObserveInstanceResponse{
		Status:        m.observeStatus,
		DomainName:    "orion-srv-1",
		ObservedState: "running",
	}, nil
}

func (m *mockNodeAgentServer) RegisterNode(ctx context.Context, req *nodev1.RegisterNodeRequest) (*nodev1.RegisterNodeResponse, error) {
	return &nodev1.RegisterNodeResponse{Accepted: true}, nil
}

func (m *mockNodeAgentServer) Heartbeat(ctx context.Context, req *nodev1.HeartbeatRequest) (*nodev1.HeartbeatResponse, error) {
	return &nodev1.HeartbeatResponse{Ok: true}, nil
}

func (m *mockNodeAgentServer) GetInventory(ctx context.Context, req *nodev1.GetInventoryRequest) (*nodev1.GetInventoryResponse, error) {
	return &nodev1.GetInventoryResponse{}, nil
}

func (m *mockNodeAgentServer) Health(ctx context.Context, req *emptypb.Empty) (*nodev1.HealthResponse, error) {
	return &nodev1.HealthResponse{Healthy: true}, nil
}

func setupGRPCTestServer(t *testing.T) (*grpc.Server, *bufconn.Listener) {
	server, listener, _ := setupGRPCTestServerWithMock(t)
	return server, listener
}

func setupGRPCTestServerWithMock(t *testing.T) (*grpc.Server, *bufconn.Listener, *mockNodeAgentServer) {
	mock := &mockNodeAgentServer{
		destroySuccess: true,
		attachSuccess:  true,
		detachSuccess:  true,
		observeStatus:  "running",
	}
	mockServer = mock
	listener := bufconn.Listen(bufSize)
	lis = listener
	server := grpc.NewServer()
	nodev1.RegisterNodeAgentServiceServer(server, mock)
	go func() {
		if err := server.Serve(listener); err != nil {
			t.Logf("Server exited with error: %v", err)
		}
	}()
	return server, listener, mock
}

type hostDirectoryStub struct {
	record ports.HostRecord
	err    error
}

func (s hostDirectoryStub) GetHost(context.Context, string) (ports.HostRecord, error) {
	return s.record, s.err
}

func TestBuildServerSendsImageDescriptor(t *testing.T) {
	t.Parallel()

	s, lis := setupGRPCTestServer(t)
	defer s.Stop()

	client := New("", "http://127.0.0.1:8085", hostDirectoryStub{
		record: ports.HostRecord{
			HostID:           "host-1",
			NodeAgentGRPCURL: "bufnet",
		},
	})

	conn, err := grpc.DialContext(context.Background(), "bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return lis.Dial()
		}),
		grpc.WithInsecure(),
	)
	if err != nil {
		t.Fatalf("Failed to dial bufnet: %v", err)
	}
	defer conn.Close()

	client.conns["bufnet"] = conn

	_, err = client.BuildServer(
		context.Background(),
		compute.Server{ID: "srv-1", HostID: "host-1", Name: "srv-a"},
		image.Image{
			ID:             "img-1",
			Path:           "/srv/orion/shared/image/cirros.qcow2",
			ChecksumSHA256: "abc123",
			SizeBytes:      4096,
		},
		[]networkkit.Port{{ID: "port-1", MACAddress: "fa:16:3e:00:00:01"}},
		1,
		512,
		10,
	)
	if err != nil {
		t.Fatalf("BuildServer returned error: %v", err)
	}

	mu.Lock()
	capturedImage := mockServer.capturedImage
	mu.Unlock()

	if capturedImage == nil {
		t.Fatal("image was not captured by mock server")
	}
	if capturedImage.Id.Value != "img-1" {
		t.Fatalf("unexpected image id: %s", capturedImage.Id.Value)
	}
	if capturedImage.SourcePath != "/srv/orion/shared/image/cirros.qcow2" {
		t.Fatalf("unexpected source path: %s", capturedImage.SourcePath)
	}
	if capturedImage.ChecksumSha256 != "abc123" {
		t.Fatalf("unexpected checksum: %s", capturedImage.ChecksumSha256)
	}
	if capturedImage.SourceUrl != "http://127.0.0.1:8085/v1/images/img-1/file" {
		t.Fatalf("unexpected source url: %s", capturedImage.SourceUrl)
	}
}

func newBufClient(t *testing.T, hosts ports.HostDirectory) (*Client, *mockNodeAgentServer) {
	t.Helper()

	server, listener, mock := setupGRPCTestServerWithMock(t)
	t.Cleanup(server.Stop)

	conn, err := grpc.DialContext(context.Background(), "bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listener.Dial()
		}),
		grpc.WithInsecure(),
	)
	if err != nil {
		t.Fatalf("dial bufnet: %v", err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
	})

	client := New("", "http://127.0.0.1:8085", hosts)
	client.conns["bufnet"] = conn
	return client, mock
}

func TestResolveAddr(t *testing.T) {
	t.Parallel()

	hostErr := errors.New("host lookup failed")

	tests := []struct {
		name     string
		client   *Client
		hostID   string
		wantAddr string
		wantErr  string
	}{
		{
			name:     "fallback only",
			client:   New("fallback:50051", "", nil),
			hostID:   "",
			wantAddr: "fallback:50051",
		},
		{
			name:    "missing host id without fallback",
			client:  New("", "", nil),
			wantErr: "node agent host is required",
		},
		{
			name:     "host without directory uses fallback",
			client:   New("fallback:50051", "", nil),
			hostID:   "host-1",
			wantAddr: "fallback:50051",
		},
		{
			name:    "host without directory and fallback",
			client:  New("", "", nil),
			hostID:  "host-1",
			wantErr: "node agent endpoint not found for host host-1",
		},
		{
			name:     "directory address",
			client:   New("", "", hostDirectoryStub{record: ports.HostRecord{NodeAgentGRPCURL: "agent:50051:"}}),
			hostID:   "host-1",
			wantAddr: "agent:50051",
		},
		{
			name:     "empty directory address uses fallback",
			client:   New("fallback:50051", "", hostDirectoryStub{record: ports.HostRecord{NodeAgentGRPCURL: " "}}),
			hostID:   "host-1",
			wantAddr: "fallback:50051",
		},
		{
			name:    "empty directory address without fallback",
			client:  New("", "", hostDirectoryStub{record: ports.HostRecord{}}),
			hostID:  "host-1",
			wantErr: "node agent endpoint not found for host host-1",
		},
		{
			name:     "directory failure uses fallback",
			client:   New("fallback:50051", "", hostDirectoryStub{err: hostErr}),
			hostID:   "host-1",
			wantAddr: "fallback:50051",
		},
		{
			name:    "directory failure without fallback",
			client:  New("", "", hostDirectoryStub{err: hostErr}),
			hostID:  "host-1",
			wantErr: "host lookup failed",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			addr, err := tt.client.resolveAddr(context.Background(), tt.hostID)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("expected %q, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveAddr returned error: %v", err)
			}
			if addr != tt.wantAddr {
				t.Fatalf("expected %q, got %q", tt.wantAddr, addr)
			}
		})
	}
}

func TestBuildServerReportsLookupFailure(t *testing.T) {
	t.Parallel()

	client := New("", "", hostDirectoryStub{err: errors.New("lookup failed")})
	_, err := client.BuildServer(context.Background(), compute.Server{ID: "srv-1", HostID: "host-1"}, image.Image{}, nil, 1, 512, 10)
	if err == nil || err.Error() != "lookup failed" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestBuildServerReportsRPGFailure(t *testing.T) {

	client, server := newBufClient(t, hostDirectoryStub{record: ports.HostRecord{NodeAgentGRPCURL: "bufnet"}})
	server.buildErr = status.Error(codes.Internal, "build failed")

	_, err := client.BuildServer(context.Background(), compute.Server{ID: "srv-1", HostID: "host-1"}, image.Image{}, nil, 1, 512, 10)
	if err == nil || !strings.Contains(err.Error(), "node agent build failed") || !strings.Contains(err.Error(), "build failed") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDeleteServer(t *testing.T) {

	client, _ := newBufClient(t, hostDirectoryStub{record: ports.HostRecord{NodeAgentGRPCURL: "bufnet"}})
	server := compute.Server{ID: "srv-1", HostID: "host-1"}

	if err := client.DeleteServer(context.Background(), server); err != nil {
		t.Fatalf("DeleteServer returned error: %v", err)
	}
	if err := client.DeleteServer(context.Background(), server); err != nil {
		t.Fatalf("second DeleteServer returned error: %v", err)
	}
	if len(client.conns) != 1 {
		t.Fatalf("expected cached connection, got %d", len(client.conns))
	}
}

func TestDeleteServerReportsFailure(t *testing.T) {

	client, mock := newBufClient(t, hostDirectoryStub{record: ports.HostRecord{NodeAgentGRPCURL: "bufnet"}})
	mock.destroySuccess = false
	mock.destroyError = "disk locked"

	err := client.DeleteServer(context.Background(), compute.Server{ID: "srv-1", HostID: "host-1"})
	if err == nil || err.Error() != "node agent delete failed: disk locked" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDeleteServerReportsRPCFailure(t *testing.T) {

	client, mock := newBufClient(t, hostDirectoryStub{record: ports.HostRecord{NodeAgentGRPCURL: "bufnet"}})
	mock.destroyErr = status.Error(codes.Internal, "boom")

	err := client.DeleteServer(context.Background(), compute.Server{ID: "srv-1", HostID: "host-1"})
	if err == nil || !strings.Contains(err.Error(), "node agent delete failed") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestAttachVolume(t *testing.T) {

	client, mock := newBufClient(t, hostDirectoryStub{record: ports.HostRecord{NodeAgentGRPCURL: "bufnet"}})
	server := compute.Server{ID: "srv-1", HostID: "host-1"}

	if err := client.AttachVolume(context.Background(), server, volumekit.Volume{ID: "vol-1", DevicePath: "/dev/vdb"}); err != nil {
		t.Fatalf("AttachVolume returned error: %v", err)
	}

	mock.attachSuccess = false
	mock.attachError = "no device"
	if err := client.AttachVolume(context.Background(), server, volumekit.Volume{ID: "vol-1"}); err == nil || err.Error() != "node agent attach volume failed: no device" {
		t.Fatalf("unexpected error: %v", err)
	}

	mock.attachErr = status.Error(codes.Internal, "boom")
	if err := client.AttachVolume(context.Background(), server, volumekit.Volume{ID: "vol-1"}); err == nil || !strings.Contains(err.Error(), "node agent attach volume failed") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDetachVolume(t *testing.T) {

	client, mock := newBufClient(t, hostDirectoryStub{record: ports.HostRecord{NodeAgentGRPCURL: "bufnet"}})
	server := compute.Server{ID: "srv-1", HostID: "host-1"}

	if err := client.DetachVolume(context.Background(), server, volumekit.Volume{ID: "vol-1"}); err != nil {
		t.Fatalf("DetachVolume returned error: %v", err)
	}

	mock.detachSuccess = false
	mock.detachError = "busy"
	if err := client.DetachVolume(context.Background(), server, volumekit.Volume{ID: "vol-1"}); err == nil || err.Error() != "node agent detach volume failed: busy" {
		t.Fatalf("unexpected error: %v", err)
	}

	mock.detachErr = status.Error(codes.Internal, "boom")
	if err := client.DetachVolume(context.Background(), server, volumekit.Volume{ID: "vol-1"}); err == nil || !strings.Contains(err.Error(), "node agent detach volume failed") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestObserveServer(t *testing.T) {

	client, mock := newBufClient(t, hostDirectoryStub{record: ports.HostRecord{NodeAgentGRPCURL: "bufnet"}})
	server := compute.Server{ID: "srv-1", HostID: "host-1"}

	observation, err := client.ObserveServer(context.Background(), server)
	if err != nil {
		t.Fatalf("ObserveServer returned error: %v", err)
	}
	if observation.Status != "running" {
		t.Fatalf("unexpected observation: %#v", observation)
	}

	mock.observeStatus = ""
	observation, err = client.ObserveServer(context.Background(), server)
	if err != nil {
		t.Fatalf("ObserveServer returned error: %v", err)
	}
	if observation.Status != "" {
		t.Fatalf("unexpected observation: %#v", observation)
	}
}

func TestObserveServerMapsNotFound(t *testing.T) {

	client, mock := newBufClient(t, hostDirectoryStub{record: ports.HostRecord{NodeAgentGRPCURL: "bufnet"}})
	mock.observeErr = status.Error(codes.NotFound, "instance not found")

	_, err := client.ObserveServer(context.Background(), compute.Server{ID: "srv-1", HostID: "host-1"})
	if !errors.Is(err, ports.ErrServerInstanceNotFound) {
		t.Fatalf("expected ErrServerInstanceNotFound, got %v", err)
	}
}

func TestObserveServerReportsOtherFailure(t *testing.T) {

	client, mock := newBufClient(t, hostDirectoryStub{record: ports.HostRecord{NodeAgentGRPCURL: "bufnet"}})
	mock.observeErr = status.Error(codes.Internal, "boom")

	_, err := client.ObserveServer(context.Background(), compute.Server{ID: "srv-1", HostID: "host-1"})
	if err == nil || !strings.Contains(err.Error(), "node agent observe failed") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestGetClientReportsTLSConfigurationFailure(t *testing.T) {
	t.Setenv("ORION_TLS_CERT_FILE", "/nonexistent/cert.pem")
	t.Setenv("ORION_TLS_KEY_FILE", "")

	client := New("", "", hostDirectoryStub{record: ports.HostRecord{NodeAgentGRPCURL: "agent:50051"}})
	_, err := client.getClient(context.Background(), "host-1")
	if err == nil {
		t.Fatal("expected TLS configuration error")
	}
}

func TestOutgoingContextCarriesRequestID(t *testing.T) {
	t.Parallel()

	ctx := outgoingContext(httpx.WithRequestID(context.Background(), "req-42"))
	md, ok := metadata.FromOutgoingContext(ctx)
	if !ok {
		t.Fatal("missing outgoing metadata")
	}
	if got := md.Get("x-request-id"); len(got) != 1 || got[0] != "req-42" {
		t.Fatalf("unexpected request id metadata: %#v", got)
	}
}

func TestRetryRPCPolicy(t *testing.T) {
	t.Parallel()

	attempts := 0
	err := retryRPC(context.Background(), func(context.Context) error {
		attempts++
		if attempts < 2 {
			return status.Error(codes.Unavailable, "try again")
		}
		return nil
	})
	if err != nil || attempts != 2 {
		t.Fatalf("retry failed: attempts=%d err=%v", attempts, err)
	}

	attempts = 0
	err = retryRPC(context.Background(), func(context.Context) error {
		attempts++
		return status.Error(codes.InvalidArgument, "bad")
	})
	if status.Code(err) != codes.InvalidArgument || attempts != 1 {
		t.Fatalf("expected no retry: attempts=%d err=%v", attempts, err)
	}

	attempts = 0
	err = retryRPC(context.Background(), func(context.Context) error {
		attempts++
		return status.Error(codes.Unavailable, "down")
	})
	if status.Code(err) != codes.Unavailable || attempts != 3 {
		t.Fatalf("expected exhausted retries: attempts=%d err=%v", attempts, err)
	}
}
