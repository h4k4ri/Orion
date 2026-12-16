package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/horizon/orion/core/domain"
	"github.com/horizon/orion/core/node"
	pb "github.com/horizon/orion/services/orion-baremetal/proto/v1"
)

type fakeExecutor struct {
	execute    *domain.Operation
	executeErr error
	attachErr  error
	detachErr  error
	operations []string
	payloads   [][]byte
	attached   []string
	detached   []string
}

func (e *fakeExecutor) Execute(_ context.Context, _ string, op string, payload []byte) (*domain.Operation, error) {
	if e.executeErr != nil {
		return nil, e.executeErr
	}
	e.operations = append(e.operations, op)
	e.payloads = append(e.payloads, append([]byte(nil), payload...))
	if e.execute != nil {
		return e.execute, nil
	}
	return &domain.Operation{OperationID: "op-1", State: domain.OperationStateSucceeded}, nil
}

func (e *fakeExecutor) ExecuteOnNode(context.Context, string, string, string, []byte) (*domain.Operation, error) {
	return &domain.Operation{State: domain.OperationStateSucceeded}, nil
}

func (e *fakeExecutor) AttachToNode(_ context.Context, nodeID, providerID, _ string) error {
	if e.attachErr != nil {
		return e.attachErr
	}
	e.attached = append(e.attached, nodeID+":"+providerID)
	return nil
}

func (e *fakeExecutor) DetachFromNode(_ context.Context, nodeID, providerID string) error {
	if e.detachErr != nil {
		return e.detachErr
	}
	e.detached = append(e.detached, nodeID+":"+providerID)
	return nil
}

func (e *fakeExecutor) GetNodeForProvider(context.Context, string) (*node.Node, error) {
	return &node.Node{ID: "node-1"}, nil
}

type fakeRegistry struct {
	registerErr error
	listErr     error
	nodes       map[string]*node.Node
}

func newFakeRegistry() *fakeRegistry {
	return &fakeRegistry{nodes: map[string]*node.Node{}}
}

func (r *fakeRegistry) Register(_ context.Context, n *node.Node) error {
	if r.registerErr != nil {
		return r.registerErr
	}
	r.nodes[n.ID] = n
	return nil
}

func (r *fakeRegistry) Deregister(_ context.Context, nodeID string) error {
	delete(r.nodes, nodeID)
	return nil
}

func (r *fakeRegistry) Get(_ context.Context, nodeID string) (*node.Node, error) {
	n, ok := r.nodes[nodeID]
	if !ok {
		return nil, errors.New("node not found")
	}
	return n, nil
}

func (r *fakeRegistry) List(context.Context) ([]*node.Node, error) {
	if r.listErr != nil {
		return nil, r.listErr
	}
	items := make([]*node.Node, 0, len(r.nodes))
	for _, n := range r.nodes {
		items = append(items, n)
	}
	return items, nil
}

func (r *fakeRegistry) ListByCapability(context.Context, string) ([]*node.Node, error) {
	return nil, nil
}

func (r *fakeRegistry) UpdateStatus(context.Context, string, node.NodeStatus) error { return nil }

func (r *fakeRegistry) UpdatePlugins(context.Context, string, []string) error { return nil }

func (r *fakeRegistry) Heartbeat(context.Context, string) error { return nil }

func newTestServer(executor *fakeExecutor, registry node.NodeRegistry) *baremetalServer {
	return &baremetalServer{
		executor:     executor,
		nodeRegistry: registry,
		providerReg:  &inMemoryProviderRegistry{providers: map[string]*domain.Provider{}},
	}
}

func TestInMemoryProviderRegistry(t *testing.T) {
	t.Parallel()

	registry := &inMemoryProviderRegistry{providers: map[string]*domain.Provider{}}
	ctx := context.Background()

	if _, err := registry.Get(ctx, "missing"); err == nil || !strings.Contains(err.Error(), "provider not found") {
		t.Fatalf("unexpected error: %v", err)
	}
	providers, err := registry.List(ctx)
	if err != nil || len(providers) != 0 {
		t.Fatalf("unexpected list: %#v %v", providers, err)
	}

	provider := &domain.Provider{ProviderID: "bm-node-1"}
	registry.providers["bm-node-1"] = provider
	got, err := registry.Get(ctx, "bm-node-1")
	if err != nil || got != provider {
		t.Fatalf("unexpected provider: %#v %v", got, err)
	}
	providers, err = registry.List(ctx)
	if err != nil || len(providers) != 1 {
		t.Fatalf("unexpected list: %#v %v", providers, err)
	}
}

func TestCreateNodeValidation(t *testing.T) {
	t.Parallel()

	server := newTestServer(&fakeExecutor{}, newFakeRegistry())
	cases := []*pb.CreateNodeRequest{
		{},
		{Name: "n1"},
		{Name: "n1", Driver: "redfish"},
		{Name: "n1", Driver: "redfish", Endpoint: "missing-port"},
		{Name: "n1", Driver: "redfish", Endpoint: "host:not-a-port"},
	}
	for _, req := range cases {
		if _, err := server.CreateNode(context.Background(), req); err == nil {
			t.Fatalf("expected validation error for %#v", req)
		}
	}
}

func TestCreateNodeSuccess(t *testing.T) {
	t.Parallel()

	executor := &fakeExecutor{}
	registry := newFakeRegistry()
	server := newTestServer(executor, registry)

	response, err := server.CreateNode(context.Background(), &pb.CreateNodeRequest{
		Name:         "host1",
		Driver:       "redfish",
		Endpoint:     "grpc://10.0.0.10:6230",
		BootDevice:   "pxe",
		SecurityMode: "secure",
		Config:       map[string]string{"username": "admin"},
	})
	if err != nil {
		t.Fatalf("CreateNode returned error: %v", err)
	}
	if response.Node.Id != "bm-node-host1" || response.Node.Name != "host1" || response.Node.Driver != "redfish" {
		t.Fatalf("unexpected node: %#v", response.Node)
	}
	if response.Node.BootDevice != "pxe" || response.Node.SecurityMode != "secure" || response.Node.Status != pb.NodeStatus_NODE_STATUS_ACTIVE {
		t.Fatalf("unexpected node: %#v", response.Node)
	}

	registered, ok := registry.nodes["bm-host-host1"]
	if !ok || registered.Address != "10.0.0.10" || registered.Port != 6230 || registered.Status != node.NodeStatusOnline {
		t.Fatalf("unexpected registered node: %#v", registered)
	}
	if _, ok := server.providerReg.providers["bm-node-host1"]; !ok {
		t.Fatal("expected provider to be stored")
	}
	if len(executor.attached) != 1 || executor.attached[0] != "bm-host-host1:bm-node-host1" {
		t.Fatalf("unexpected attach: %#v", executor.attached)
	}
	if len(executor.operations) != 1 || executor.operations[0] != "create" {
		t.Fatalf("unexpected operations: %#v", executor.operations)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(executor.payloads[0], &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if payload["name"] != "bm-node-host1" || payload["protocol"] != "redfish" || payload["username"] != "admin" {
		t.Fatalf("unexpected payload: %#v", payload)
	}
}

func TestCreateNodePreservesProtocolAndExplicitID(t *testing.T) {
	t.Parallel()

	executor := &fakeExecutor{}
	server := newTestServer(executor, newFakeRegistry())

	if _, err := server.CreateNode(context.Background(), &pb.CreateNodeRequest{
		NodeId:   "node-explicit",
		Name:     "host2",
		Driver:   "ipmi",
		Endpoint: "10.0.0.11:623",
		Config:   map[string]string{"protocol": "ipmi"},
	}); err != nil {
		t.Fatalf("CreateNode returned error: %v", err)
	}

	var payload map[string]interface{}
	if err := json.Unmarshal(executor.payloads[0], &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if payload["protocol"] != "ipmi" {
		t.Fatalf("unexpected payload: %#v", payload)
	}
	server.providerReg.mu.RLock()
	provider := server.providerReg.providers["bm-node-host2"]
	server.providerReg.mu.RUnlock()
	if provider == nil || provider.NodeID != "node-explicit" {
		t.Fatalf("unexpected provider: %#v", provider)
	}
}

func TestCreateNodeFailures(t *testing.T) {
	t.Parallel()

	t.Run("register", func(t *testing.T) {
		t.Parallel()
		server := newTestServer(&fakeExecutor{}, &fakeRegistry{registerErr: errors.New("register failed"), nodes: map[string]*node.Node{}})
		_, err := server.CreateNode(context.Background(), &pb.CreateNodeRequest{Name: "n1", Driver: "redfish", Endpoint: "host:1"})
		if err == nil || !strings.Contains(err.Error(), "register node") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("attach", func(t *testing.T) {
		t.Parallel()
		server := newTestServer(&fakeExecutor{attachErr: errors.New("attach failed")}, newFakeRegistry())
		_, err := server.CreateNode(context.Background(), &pb.CreateNodeRequest{Name: "n1", Driver: "redfish", Endpoint: "host:1"})
		if err == nil || !strings.Contains(err.Error(), "attach provider to node") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("execute", func(t *testing.T) {
		t.Parallel()
		server := newTestServer(&fakeExecutor{executeErr: errors.New("execute failed")}, newFakeRegistry())
		_, err := server.CreateNode(context.Background(), &pb.CreateNodeRequest{Name: "n1", Driver: "redfish", Endpoint: "host:1"})
		if err == nil || err.Error() != "execute failed" {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("operation failed", func(t *testing.T) {
		t.Parallel()
		server := newTestServer(&fakeExecutor{execute: &domain.Operation{State: domain.OperationStateFailed, ErrorMessage: "bad credentials"}}, newFakeRegistry())
		_, err := server.CreateNode(context.Background(), &pb.CreateNodeRequest{Name: "n1", Driver: "redfish", Endpoint: "host:1"})
		if err == nil || !strings.Contains(err.Error(), "bad credentials") {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestGetNode(t *testing.T) {
	t.Parallel()

	server := newTestServer(&fakeExecutor{}, newFakeRegistry())
	capabilities, _ := json.Marshal(map[string]string{
		"power_state":   "power_on",
		"boot_device":   "disk",
		"security_mode": "secure",
	})
	server.providerReg.providers["bm-node-1"] = &domain.Provider{
		ProviderID:            "bm-node-1",
		Name:                  "host1",
		PluginID:              "redfish",
		HealthState:           domain.HealthStateHealthy,
		EffectiveCapabilities: capabilities,
	}

	response, err := server.GetNode(context.Background(), &pb.GetNodeRequest{NodeId: "bm-node-1"})
	if err != nil {
		t.Fatalf("GetNode returned error: %v", err)
	}
	if response.Node.PowerState != pb.PowerState_POWER_STATE_ON || response.Node.BootDevice != "disk" || response.Node.Status != pb.NodeStatus_NODE_STATUS_ACTIVE {
		t.Fatalf("unexpected node: %#v", response.Node)
	}

	if _, err := server.GetNode(context.Background(), &pb.GetNodeRequest{NodeId: "missing"}); err == nil {
		t.Fatal("expected not found error")
	}

	server.providerReg.providers["broken"] = &domain.Provider{ProviderID: "broken", EffectiveCapabilities: []byte("{")}
	if _, err := server.GetNode(context.Background(), &pb.GetNodeRequest{NodeId: "broken"}); err == nil || !strings.Contains(err.Error(), "invalid provider capabilities") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestListNodes(t *testing.T) {
	t.Parallel()

	server := newTestServer(&fakeExecutor{}, newFakeRegistry())
	healthy, _ := json.Marshal(map[string]string{"power_state": "power_off", "boot_device": "pxe", "security_mode": "secure"})
	degraded, _ := json.Marshal(map[string]string{"power_state": "reboot"})
	server.providerReg.providers["bm-1"] = &domain.Provider{ProviderID: "bm-1", HealthState: domain.HealthStateHealthy, EffectiveCapabilities: healthy}
	server.providerReg.providers["bm-2"] = &domain.Provider{ProviderID: "bm-2", HealthState: domain.HealthStateDegraded, EffectiveCapabilities: degraded}
	server.providerReg.providers["broken"] = &domain.Provider{ProviderID: "broken", EffectiveCapabilities: []byte("{")}

	response, err := server.ListNodes(context.Background(), &pb.ListNodesRequest{})
	if err != nil {
		t.Fatalf("ListNodes returned error: %v", err)
	}
	if len(response.Nodes) != 2 {
		t.Fatalf("unexpected nodes: %#v", response.Nodes)
	}
	statuses := map[string]pb.NodeStatus{}
	powers := map[string]pb.PowerState{}
	for _, n := range response.Nodes {
		statuses[n.Id] = n.Status
		powers[n.Id] = n.PowerState
	}
	if statuses["bm-1"] != pb.NodeStatus_NODE_STATUS_ACTIVE || statuses["bm-2"] != pb.NodeStatus_NODE_STATUS_DEGRADED {
		t.Fatalf("unexpected statuses: %#v", statuses)
	}
	if powers["bm-1"] != pb.PowerState_POWER_STATE_OFF || powers["bm-2"] != pb.PowerState_POWER_STATE_REBOOT {
		t.Fatalf("unexpected power states: %#v", powers)
	}
}

func TestSetPowerState(t *testing.T) {
	t.Parallel()

	t.Run("unsupported state", func(t *testing.T) {
		t.Parallel()
		server := newTestServer(&fakeExecutor{}, newFakeRegistry())
		response, err := server.SetPowerState(context.Background(), &pb.SetPowerStateRequest{NodeId: "bm-1"})
		if err != nil || response.Success || !strings.Contains(response.Error, "unsupported power state") {
			t.Fatalf("unexpected response: %#v %v", response, err)
		}
	})

	t.Run("execute failure", func(t *testing.T) {
		t.Parallel()
		server := newTestServer(&fakeExecutor{executeErr: errors.New("execute failed")}, newFakeRegistry())
		response, err := server.SetPowerState(context.Background(), &pb.SetPowerStateRequest{NodeId: "bm-1", PowerState: pb.PowerState_POWER_STATE_ON})
		if err != nil || response.Success || response.Error != "execute failed" {
			t.Fatalf("unexpected response: %#v %v", response, err)
		}
	})

	t.Run("success", func(t *testing.T) {
		t.Parallel()
		executor := &fakeExecutor{}
		server := newTestServer(executor, newFakeRegistry())
		response, err := server.SetPowerState(context.Background(), &pb.SetPowerStateRequest{NodeId: "bm-1", PowerState: pb.PowerState_POWER_STATE_ON})
		if err != nil || !response.Success || response.OperationId != "op-1" {
			t.Fatalf("unexpected response: %#v %v", response, err)
		}
		if executor.operations[0] != "power_on" {
			t.Fatalf("unexpected operation: %s", executor.operations[0])
		}
	})

	t.Run("failed operation", func(t *testing.T) {
		t.Parallel()
		server := newTestServer(&fakeExecutor{execute: &domain.Operation{State: domain.OperationStateFailed}}, newFakeRegistry())
		response, err := server.SetPowerState(context.Background(), &pb.SetPowerStateRequest{NodeId: "bm-1", PowerState: pb.PowerState_POWER_STATE_OFF})
		if err != nil || response.Success {
			t.Fatalf("unexpected response: %#v %v", response, err)
		}
	})
}

func TestOperationHandlers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		call func(*baremetalServer) (*pb.OperationResponse, error)
		op   string
	}{
		{
			name: "set boot device",
			call: func(s *baremetalServer) (*pb.OperationResponse, error) {
				return s.SetBootDevice(context.Background(), &pb.SetBootDeviceRequest{NodeId: "bm-1", BootDevice: "pxe"})
			},
			op: "set_boot_device",
		},
		{
			name: "provision",
			call: func(s *baremetalServer) (*pb.OperationResponse, error) {
				return s.ProvisionNode(context.Background(), &pb.ProvisionNodeRequest{NodeId: "bm-1", InstanceInfo: "image=img"})
			},
			op: "provision",
		},
		{
			name: "deprovision",
			call: func(s *baremetalServer) (*pb.OperationResponse, error) {
				return s.DeprovisionNode(context.Background(), &pb.DeprovisionNodeRequest{NodeId: "bm-1"})
			},
			op: "deprovision",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name+" success", func(t *testing.T) {
			t.Parallel()
			executor := &fakeExecutor{}
			server := newTestServer(executor, newFakeRegistry())
			response, err := tt.call(server)
			if err != nil || !response.Success || executor.operations[0] != tt.op {
				t.Fatalf("unexpected response: %#v %v ops=%#v", response, err, executor.operations)
			}
		})

		t.Run(tt.name+" execute failure", func(t *testing.T) {
			t.Parallel()
			server := newTestServer(&fakeExecutor{executeErr: errors.New("execute failed")}, newFakeRegistry())
			response, err := tt.call(server)
			if err != nil || response.Success || response.Error != "execute failed" {
				t.Fatalf("unexpected response: %#v %v", response, err)
			}
		})

		t.Run(tt.name+" failed operation", func(t *testing.T) {
			t.Parallel()
			server := newTestServer(&fakeExecutor{execute: &domain.Operation{State: domain.OperationStateFailed}}, newFakeRegistry())
			response, err := tt.call(server)
			if err != nil || response.Success {
				t.Fatalf("unexpected response: %#v %v", response, err)
			}
		})
	}
}

func TestPowerStateFromString(t *testing.T) {
	t.Parallel()

	cases := map[string]pb.PowerState{
		"power_on":  pb.PowerState_POWER_STATE_ON,
		"power_off": pb.PowerState_POWER_STATE_OFF,
		"reboot":    pb.PowerState_POWER_STATE_REBOOT,
		"unknown":   pb.PowerState_POWER_STATE_UNKNOWN,
		"":          pb.PowerState_POWER_STATE_UNKNOWN,
	}
	for input, want := range cases {
		if got := powerStateFromString(input); got != want {
			t.Fatalf("powerStateFromString(%q) = %v, want %v", input, got, want)
		}
	}
}

func TestNodeStatusFromState(t *testing.T) {
	t.Parallel()

	cases := map[domain.HealthState]pb.NodeStatus{
		domain.HealthStateHealthy:   pb.NodeStatus_NODE_STATUS_ACTIVE,
		domain.HealthStateDegraded:  pb.NodeStatus_NODE_STATUS_DEGRADED,
		domain.HealthStateUnhealthy: pb.NodeStatus_NODE_STATUS_FAILED,
		domain.HealthStateUnknown:   pb.NodeStatus_NODE_STATUS_ENROLLING,
	}
	for input, want := range cases {
		if got := nodeStatusFromState(input); got != want {
			t.Fatalf("nodeStatusFromState(%q) = %v, want %v", input, got, want)
		}
	}
}

func TestGetString(t *testing.T) {
	t.Parallel()

	if got := getString("value"); got != "value" {
		t.Fatalf("unexpected value: %s", got)
	}
	if got := getString(42); got != "" {
		t.Fatalf("unexpected value: %s", got)
	}
}

func TestSplitEndpoint(t *testing.T) {
	t.Parallel()

	tests := []struct {
		endpoint string
		host     string
		port     int
	}{
		{"host:6230", "host", 6230},
		{"grpc://host:6230", "host", 6230},
		{"  grpc://host:6230  ", "host", 6230},
		{"[::1]:6230", "::1", 6230},
		{"host", "", 0},
		{"host:port", "", 0},
		{"", "", 0},
	}
	for _, tt := range tests {
		host, port := splitEndpoint(tt.endpoint)
		if host != tt.host || port != tt.port {
			t.Fatalf("splitEndpoint(%q) = %q, %d; want %q, %d", tt.endpoint, host, port, tt.host, tt.port)
		}
	}
}

func TestPowerOperation(t *testing.T) {
	t.Parallel()

	cases := map[pb.PowerState]string{
		pb.PowerState_POWER_STATE_ON:     "power_on",
		pb.PowerState_POWER_STATE_OFF:    "power_off",
		pb.PowerState_POWER_STATE_REBOOT: "reboot",
	}
	for state, want := range cases {
		got, err := powerOperation(state)
		if err != nil || got != want {
			t.Fatalf("powerOperation(%v) = %q, %v", state, got, err)
		}
	}
	if _, err := powerOperation(pb.PowerState_POWER_STATE_UNKNOWN); err == nil {
		t.Fatal("expected unsupported power state error")
	}
}

func TestMustMarshal(t *testing.T) {
	t.Parallel()

	if data := mustMarshal(map[string]string{"ok": "value"}); string(data) != `{"ok":"value"}` {
		t.Fatalf("unexpected payload: %s", data)
	}
	if data := mustMarshal(make(chan int)); data != nil {
		t.Fatalf("expected nil payload, got %q", data)
	}
}

func TestServeLifecycle(t *testing.T) {
	t.Parallel()

	stop := make(chan os.Signal, 1)
	ready := make(chan struct{})
	done := make(chan error, 1)

	go func() {
		done <- serve(0, stop, ready)
	}()

	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("server did not become ready")
	}

	stop <- syscall.SIGTERM

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop")
	}
}

func TestServeListenFailure(t *testing.T) {
	t.Parallel()

	err := serve(-1, make(chan os.Signal, 1), nil)
	if err == nil || !strings.HasPrefix(err.Error(), "Failed to listen:") {
		t.Fatalf("unexpected error: %v", err)
	}
}
