package main

import (
	"context"
	"errors"
	"flag"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/horizon/orion/core/node"
	nodev1 "github.com/horizon/orion/gen/go/node/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

type fakeRegistry struct {
	mu           sync.Mutex
	registered   []*node.Node
	heartbeatIDs []string
	heartbeatErr error
}

func (f *fakeRegistry) Register(ctx context.Context, n *node.Node) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.registered = append(f.registered, n)
	return nil
}

func (f *fakeRegistry) Deregister(ctx context.Context, nodeID string) error { return nil }

func (f *fakeRegistry) Get(ctx context.Context, nodeID string) (*node.Node, error) {
	return nil, errors.New("not implemented")
}

func (f *fakeRegistry) List(ctx context.Context) ([]*node.Node, error) { return nil, nil }

func (f *fakeRegistry) ListByCapability(ctx context.Context, capability string) ([]*node.Node, error) {
	return nil, nil
}

func (f *fakeRegistry) UpdateStatus(ctx context.Context, nodeID string, s node.NodeStatus) error {
	return nil
}

func (f *fakeRegistry) UpdatePlugins(ctx context.Context, nodeID string, p []string) error {
	return nil
}

func (f *fakeRegistry) Heartbeat(ctx context.Context, nodeID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.heartbeatIDs = append(f.heartbeatIDs, nodeID)
	return f.heartbeatErr
}

func (f *fakeRegistry) heartbeatCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.heartbeatIDs)
}

func (f *fakeRegistry) lastHeartbeatID() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.heartbeatIDs) == 0 {
		return ""
	}
	return f.heartbeatIDs[len(f.heartbeatIDs)-1]
}

type fakeCore struct {
	nodev1.UnimplementedNodeAgentServiceServer

	mu       sync.Mutex
	requests []*nodev1.RegisterNodeRequest
	err      error
}

func (f *fakeCore) RegisterNode(ctx context.Context, req *nodev1.RegisterNodeRequest) (*nodev1.RegisterNodeResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	if f.err != nil {
		return nil, f.err
	}
	return &nodev1.RegisterNodeResponse{NodeId: req.GetNode().GetId(), Accepted: true}, nil
}

func (f *fakeCore) lastRequest() *nodev1.RegisterNodeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return nil
	}
	return f.requests[len(f.requests)-1]
}

func startCoreServer(t *testing.T, srv nodev1.NodeAgentServiceServer) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	grpcServer := grpc.NewServer()
	nodev1.RegisterNodeAgentServiceServer(grpcServer, srv)
	go func() { _ = grpcServer.Serve(ln) }()
	t.Cleanup(grpcServer.Stop)
	return ln.Addr().String()
}

func closedAddress(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}
	return addr
}

func dialTestServer(t *testing.T, ctx context.Context, addr string) *grpc.ClientConn {
	t.Helper()
	conn, err := grpc.DialContext(ctx, addr, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithBlock())
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func TestConfigFromFlags(t *testing.T) {
	t.Cleanup(func() {
		*nodeID = ""
		*nodeName = ""
		*address = ""
		*coreAddress = "localhost:8080"
		*port = 9090
		*plugins = ""
	})
	for name, value := range map[string]string{
		"node-id":   "node-1",
		"node-name": "node one",
		"address":   "10.0.0.1",
		"core":      "core:8080",
		"port":      "9099",
		"plugins":   "kvm,nfs",
	} {
		if err := flag.Set(name, value); err != nil {
			t.Fatalf("set flag %s: %v", name, err)
		}
	}

	cfg := configFromFlags()
	if cfg.nodeID != "node-1" || cfg.nodeName != "node one" || cfg.address != "10.0.0.1" {
		t.Fatalf("unexpected identity config: %+v", cfg)
	}
	if cfg.coreAddress != "core:8080" || cfg.port != 9099 || cfg.plugins != "kvm,nfs" {
		t.Fatalf("unexpected transport config: %+v", cfg)
	}
}

func TestConfigValidate(t *testing.T) {
	cases := []struct {
		name    string
		cfg     config
		wantErr bool
	}{
		{name: "missing node id", cfg: config{address: "10.0.0.1"}, wantErr: true},
		{name: "missing address", cfg: config{nodeID: "node-1"}, wantErr: true},
		{name: "empty", cfg: config{}, wantErr: true},
		{name: "valid", cfg: config{nodeID: "node-1", address: "10.0.0.1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.validate()
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected validation error")
				}
				if err.Error() != "--node-id and --address are required" {
					t.Fatalf("error = %q", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected validation error: %v", err)
			}
		})
	}
}

func TestParsePlugins(t *testing.T) {
	cases := []struct {
		name  string
		value string
		want  []string
	}{
		{name: "empty"},
		{name: "single", value: "kvm", want: []string{"kvm"}},
		{name: "spaces trimmed", value: " kvm , nfs\t", want: []string{"kvm", "nfs"}},
		{name: "empty entries dropped", value: "kvm,,nfs,", want: []string{"kvm", "nfs"}},
		{name: "only separators", value: ",, ,"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parsePlugins(tc.value)
			if len(got) != len(tc.want) {
				t.Fatalf("parsePlugins(%q) = %#v, want %#v", tc.value, got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("parsePlugins(%q) = %#v, want %#v", tc.value, got, tc.want)
				}
			}
		})
	}
}

func TestSplitString(t *testing.T) {
	cases := []struct {
		name      string
		value     string
		separator string
		want      []string
	}{
		{name: "empty value", value: "", separator: ","},
		{name: "no separator", value: "abc", separator: ",", want: []string{"abc"}},
		{name: "leading separator", value: ",abc", separator: ",", want: []string{"", "abc"}},
		{name: "trailing separator", value: "abc,", separator: ",", want: []string{"abc", ""}},
		{name: "multi character separator", value: "a::b::c", separator: "::", want: []string{"a", "b", "c"}},
		{name: "separator longer than value", value: "ab", separator: ",,", want: []string{"ab"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := splitString(tc.value, tc.separator)
			if len(got) != len(tc.want) {
				t.Fatalf("splitString(%q, %q) = %#v, want %#v", tc.value, tc.separator, got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("splitString(%q, %q) = %#v, want %#v", tc.value, tc.separator, got, tc.want)
				}
			}
		})
	}
}

func TestTrimSpace(t *testing.T) {
	cases := map[string]string{
		"":         "",
		"plain":    "plain",
		"  x  ":    "x",
		"\t x \t":  "x",
		"   ":      "",
		"\t\t":     "",
		" x y ":    "x y",
		"internal": "internal",
	}
	for input, want := range cases {
		if got := trimSpace(input); got != want {
			t.Fatalf("trimSpace(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestAgentServerRegisterNode(t *testing.T) {
	srv := &agentServer{nodeID: "node-1", registry: &fakeRegistry{}}
	resp, err := srv.RegisterNode(context.Background(), &nodev1.RegisterNodeRequest{})
	if err != nil {
		t.Fatalf("RegisterNode: %v", err)
	}
	if !resp.GetAccepted() || resp.GetNodeId().GetValue() != "node-1" || resp.GetMessage() != "node agent ready" {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestAgentServerHeartbeat(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		registry := &fakeRegistry{}
		srv := &agentServer{nodeID: "node-1", registry: registry}
		resp, err := srv.Heartbeat(context.Background(), &nodev1.HeartbeatRequest{})
		if err != nil {
			t.Fatalf("Heartbeat: %v", err)
		}
		if !resp.GetOk() {
			t.Fatalf("unexpected response: %+v", resp)
		}
		if registry.lastHeartbeatID() != "node-1" {
			t.Fatalf("heartbeat for %q", registry.lastHeartbeatID())
		}
	})

	t.Run("registry error", func(t *testing.T) {
		sentinel := errors.New("registry unavailable")
		srv := &agentServer{nodeID: "node-1", registry: &fakeRegistry{heartbeatErr: sentinel}}
		resp, err := srv.Heartbeat(context.Background(), &nodev1.HeartbeatRequest{})
		if resp != nil {
			t.Fatalf("expected nil response, got %+v", resp)
		}
		if !errors.Is(err, sentinel) {
			t.Fatalf("error = %v, want %v", err, sentinel)
		}
	})
}

func TestAgentServerGetInventory(t *testing.T) {
	srv := &agentServer{nodeID: "node-1", registry: &fakeRegistry{}}
	resp, err := srv.GetInventory(context.Background(), &nodev1.GetInventoryRequest{})
	if err != nil {
		t.Fatalf("GetInventory: %v", err)
	}
	if resp.GetResources() == nil || resp.GetTraits() == nil {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestAgentServerHealth(t *testing.T) {
	srv := &agentServer{nodeID: "node-1", registry: &fakeRegistry{}}
	resp, err := srv.Health(context.Background(), &emptypb.Empty{})
	if err != nil {
		t.Fatalf("Health: %v", err)
	}
	if !resp.GetHealthy() || resp.GetVersion() != "1.0.0" || resp.GetLibvirtStatus() != "unknown" {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestRegisterWithCore(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		core := &fakeCore{}
		addr := startCoreServer(t, core)
		if err := registerWithCore(context.Background(), "node-1", addr); err != nil {
			t.Fatalf("registerWithCore: %v", err)
		}
		req := core.lastRequest()
		if req == nil {
			t.Fatal("core received no request")
		}
		if req.GetNode().GetId().GetValue() != "node-1" {
			t.Fatalf("node id = %q", req.GetNode().GetId().GetValue())
		}
		if req.GetNode().GetStatus() != nodev1.NodeStatus_NODE_STATUS_ONLINE {
			t.Fatalf("status = %v", req.GetNode().GetStatus())
		}
		if req.GetNode().GetRegisteredAt() == nil {
			t.Fatal("registered_at not set")
		}
	})

	t.Run("core rejects registration", func(t *testing.T) {
		core := &fakeCore{err: status.Error(codes.PermissionDenied, "denied")}
		addr := startCoreServer(t, core)
		err := registerWithCore(context.Background(), "node-1", addr)
		if status.Code(err) != codes.PermissionDenied {
			t.Fatalf("error = %v, want PermissionDenied", err)
		}
	})

	t.Run("dial failure", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		err := registerWithCore(ctx, "node-1", closedAddress(t))
		if err == nil {
			t.Fatal("expected dial error")
		}
	})

	t.Run("cancelled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := registerWithCore(ctx, "node-1", closedAddress(t)); err == nil {
			t.Fatal("expected error for cancelled context")
		}
	})
}

func TestServeHandlersOverGRPC(t *testing.T) {
	registry := node.NewInMemoryRegistry()
	if err := registry.Register(context.Background(), &node.Node{ID: "node-1"}); err != nil {
		t.Fatalf("register node: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		errCh <- serve(ctx, ln, config{nodeID: "node-1", nodeName: "node one", address: "127.0.0.1", port: 9090}, registry)
	}()

	conn := dialTestServer(t, ctx, ln.Addr().String())
	client := nodev1.NewNodeAgentServiceClient(conn)

	health, err := client.Health(ctx, &emptypb.Empty{})
	if err != nil {
		t.Fatalf("Health: %v", err)
	}
	if !health.GetHealthy() {
		t.Fatalf("unhealthy: %+v", health)
	}

	inventory, err := client.GetInventory(ctx, &nodev1.GetInventoryRequest{})
	if err != nil {
		t.Fatalf("GetInventory: %v", err)
	}
	if inventory.GetResources() == nil || inventory.GetTraits() == nil {
		t.Fatalf("unexpected inventory: %+v", inventory)
	}

	heartbeat, err := client.Heartbeat(ctx, &nodev1.HeartbeatRequest{})
	if err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	if !heartbeat.GetOk() {
		t.Fatalf("heartbeat not ok: %+v", heartbeat)
	}

	registered, err := client.RegisterNode(ctx, &nodev1.RegisterNodeRequest{Node: &nodev1.Node{}})
	if err != nil {
		t.Fatalf("RegisterNode: %v", err)
	}
	if registered.GetNodeId().GetValue() != "node-1" || !registered.GetAccepted() {
		t.Fatalf("unexpected register response: %+v", registered)
	}

	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("serve returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not stop after context cancellation")
	}
}

func TestServeListenFailure(t *testing.T) {
	cfg := config{nodeID: "node-1", address: "127.0.0.1", port: -1}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := run(ctx, cfg)
	if err == nil {
		t.Fatal("expected listen error")
	}
	if want := "failed to listen"; !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %q, want it to contain %q", err, want)
	}
}

func TestRunValidation(t *testing.T) {
	cases := []config{
		{},
		{nodeID: "node-1"},
		{address: "127.0.0.1"},
	}
	for _, cfg := range cases {
		if err := run(context.Background(), cfg); err == nil {
			t.Fatalf("expected validation error for %+v", cfg)
		}
	}
}

func TestRunStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cfg := config{nodeID: "node-1", address: "127.0.0.1", coreAddress: closedAddress(t), port: 0}
	if err := run(ctx, cfg); err != nil {
		t.Fatalf("run: %v", err)
	}
}

func TestRunHeartbeat(t *testing.T) {
	t.Run("stops when context is cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		registry := &fakeRegistry{}
		runHeartbeat(ctx, registry, "node-1", time.Hour)
		if registry.heartbeatCount() != 0 {
			t.Fatalf("heartbeat called %d times", registry.heartbeatCount())
		}
	})

	t.Run("reports heartbeats and survives errors", func(t *testing.T) {
		registry := &fakeRegistry{heartbeatErr: errors.New("registry down")}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			runHeartbeat(ctx, registry, "node-1", time.Millisecond)
			close(done)
		}()

		deadline := time.After(2 * time.Second)
		for registry.heartbeatCount() < 2 {
			select {
			case <-deadline:
				cancel()
				t.Fatalf("heartbeat count = %d", registry.heartbeatCount())
			case <-time.After(time.Millisecond):
			}
		}
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("heartbeat loop did not stop")
		}
		if registry.lastHeartbeatID() != "node-1" {
			t.Fatalf("heartbeat for %q", registry.lastHeartbeatID())
		}
	})
}
