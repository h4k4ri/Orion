package nats

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	networkkit "github.com/horizon/orion/libs/go/kit/network"
	"github.com/horizon/orion/services/orion-network/internal/application"
	"github.com/horizon/orion/services/orion-network/internal/ports"
)

type commandDriver struct{}

func (commandDriver) CreateLogicalSwitch(networkkit.Network) error { return nil }
func (commandDriver) DeleteLogicalSwitch(networkkit.Network) error { return nil }
func (commandDriver) CreateSubnet(networkkit.Network, networkkit.Subnet) (string, error) {
	return "dhcp-1", nil
}
func (commandDriver) CreateLogicalSwitchPort(networkkit.Network, networkkit.Subnet, networkkit.Port) error {
	return nil
}
func (commandDriver) DeleteLogicalSwitchPort(string) error { return nil }
func (commandDriver) GetLogicalSwitchPortUp(string) (bool, error) {
	return true, nil
}

type commandStore struct {
	networks map[string]networkkit.Network
	subnets  map[string]networkkit.Subnet
	ports    map[string]networkkit.Port
}

func newCommandStore() *commandStore {
	return &commandStore{
		networks: map[string]networkkit.Network{},
		subnets:  map[string]networkkit.Subnet{},
		ports:    map[string]networkkit.Port{},
	}
}

func (s *commandStore) SaveNetwork(_ context.Context, item networkkit.Network) error {
	s.networks[item.ID] = item
	return nil
}

func (s *commandStore) GetNetwork(_ context.Context, id string) (networkkit.Network, error) {
	item, ok := s.networks[id]
	if !ok {
		return networkkit.Network{}, ports.ErrNetworkRecordNotFound
	}
	return item, nil
}

func (s *commandStore) ListNetworks(context.Context) ([]networkkit.Network, error) {
	items := make([]networkkit.Network, 0, len(s.networks))
	for _, item := range s.networks {
		items = append(items, item)
	}
	return items, nil
}

func (s *commandStore) DeleteNetwork(_ context.Context, id string) error {
	delete(s.networks, id)
	return nil
}

func (s *commandStore) SaveSubnet(_ context.Context, item networkkit.Subnet) error {
	s.subnets[item.ID] = item
	return nil
}

func (s *commandStore) GetSubnet(_ context.Context, id string) (networkkit.Subnet, error) {
	item, ok := s.subnets[id]
	if !ok {
		return networkkit.Subnet{}, ports.ErrSubnetRecordNotFound
	}
	return item, nil
}

func (s *commandStore) ListSubnets(context.Context) ([]networkkit.Subnet, error) {
	items := make([]networkkit.Subnet, 0, len(s.subnets))
	for _, item := range s.subnets {
		items = append(items, item)
	}
	return items, nil
}

func (s *commandStore) FirstSubnetByNetwork(_ context.Context, networkID string) (networkkit.Subnet, bool) {
	for _, item := range s.subnets {
		if item.NetworkID == networkID {
			return item, true
		}
	}
	return networkkit.Subnet{}, false
}

func (s *commandStore) SavePort(_ context.Context, item networkkit.Port) error {
	s.ports[item.ID] = item
	return nil
}

func (s *commandStore) GetPort(_ context.Context, id string) (networkkit.Port, error) {
	item, ok := s.ports[id]
	if !ok {
		return networkkit.Port{}, ports.ErrPortRecordNotFound
	}
	return item, nil
}

func (s *commandStore) ListPorts(context.Context) ([]networkkit.Port, error) {
	items := make([]networkkit.Port, 0, len(s.ports))
	for _, item := range s.ports {
		items = append(items, item)
	}
	return items, nil
}

func (s *commandStore) DeletePort(_ context.Context, id string) error {
	delete(s.ports, id)
	return nil
}

func (s *commandStore) UsedIPsBySubnet(_ context.Context, subnetID string) (map[string]struct{}, error) {
	used := map[string]struct{}{}
	for _, item := range s.ports {
		for _, fixed := range item.FixedIPs {
			if fixed.SubnetID == subnetID {
				used[fixed.IPAddress] = struct{}{}
			}
		}
	}
	return used, nil
}

type fakeChecker struct {
	seen map[string]bool
	err  error
}

func (c *fakeChecker) CheckAndMark(_ context.Context, messageID, _, _ string) (bool, error) {
	if c.err != nil {
		return false, c.err
	}
	if messageID == "" {
		return false, errors.New("message id is required")
	}
	if c.seen[messageID] {
		return true, nil
	}
	c.seen[messageID] = true
	return false, nil
}

func commandHarness(t *testing.T) (*CommandHandler, *application.Service, *commandStore) {
	t.Helper()
	store := newCommandStore()
	service := application.NewService(store, commandDriver{}, nil)
	handler := NewCommandHandler(service, &fakeChecker{seen: map[string]bool{}})
	return handler, service, store
}

func marshal(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return raw
}

func command(action, messageID, operationID string, payload any) ([]byte, map[string][]string) {
	body, _ := json.Marshal(NetworkCommand{
		MessageID:   messageID,
		OperationID: operationID,
		Action:      action,
		Payload:     payload.(json.RawMessage),
	})
	headers := map[string][]string{}
	if messageID != "" {
		headers["Nats-Msg-Id"] = []string{messageID}
	}
	return body, headers
}

func TestHandleNetworkCommandValidation(t *testing.T) {
	handler, _, _ := commandHarness(t)
	ctx := context.Background()

	if err := handler.HandleNetworkCommand(ctx, "orion.command.network", []byte("{bad"), nil); err == nil || !strings.Contains(err.Error(), "unmarshal command") {
		t.Fatalf("expected unmarshal error, got %v", err)
	}

	body := marshal(t, map[string]any{"action": "create_network", "payload": map[string]any{}})
	if err := handler.HandleNetworkCommand(ctx, "orion.command.network", body, map[string][]string{}); err == nil || !strings.Contains(err.Error(), "idempotency check") {
		t.Fatalf("expected idempotency error for missing message id, got %v", err)
	}

	unknown, headers := command("delete_everything", "msg-"+uniqueSuffix(), "op-"+uniqueSuffix(), marshal(t, map[string]any{}))
	if err := handler.HandleNetworkCommand(ctx, "orion.command.network", unknown, headers); err == nil || !strings.Contains(err.Error(), "unknown action") {
		t.Fatalf("expected unknown action error, got %v", err)
	}

	invalid, headers := command("create_network", "msg-"+uniqueSuffix(), "op-"+uniqueSuffix(), json.RawMessage(`{"project_id":123}`))
	if err := handler.HandleNetworkCommand(ctx, "orion.command.network", invalid, headers); err == nil || !strings.Contains(err.Error(), "unmarshal create network") {
		t.Fatalf("expected create network payload error, got %v", err)
	}

	invalid, headers = command("create_subnet", "msg-"+uniqueSuffix(), "op-"+uniqueSuffix(), json.RawMessage(`[]`))
	if err := handler.HandleNetworkCommand(ctx, "orion.command.network", invalid, headers); err == nil || !strings.Contains(err.Error(), "unmarshal create subnet") {
		t.Fatalf("expected create subnet payload error, got %v", err)
	}

	invalid, headers = command("create_port", "msg-"+uniqueSuffix(), "op-"+uniqueSuffix(), json.RawMessage(`"nope"`))
	if err := handler.HandleNetworkCommand(ctx, "orion.command.network", invalid, headers); err == nil || !strings.Contains(err.Error(), "unmarshal create port") {
		t.Fatalf("expected create port payload error, got %v", err)
	}

	invalid, headers = command("update_port_binding", "msg-"+uniqueSuffix(), "op-"+uniqueSuffix(), json.RawMessage(`[]`))
	if err := handler.HandleNetworkCommand(ctx, "orion.command.network", invalid, headers); err == nil || !strings.Contains(err.Error(), "unmarshal update port binding") {
		t.Fatalf("expected update binding payload error, got %v", err)
	}
}

func TestHandleNetworkCommandIdempotencyFailure(t *testing.T) {
	store := newCommandStore()
	service := application.NewService(store, commandDriver{}, nil)
	checker := &fakeChecker{seen: map[string]bool{}, err: errors.New("store unavailable")}
	handler := NewCommandHandler(service, checker)

	body, headers := command("create_network", "msg-"+uniqueSuffix(), "op-"+uniqueSuffix(), marshal(t, networkkit.CreateNetworkRequest{ProjectID: "p1"}))
	if err := handler.HandleNetworkCommand(context.Background(), "orion.command.network", body, headers); err == nil || !strings.Contains(err.Error(), "idempotency check") {
		t.Fatalf("expected idempotency error, got %v", err)
	}
}

func TestHandleNetworkCommandFlows(t *testing.T) {
	handler, service, store := commandHarness(t)
	ctx := context.Background()
	suffix := uniqueSuffix()
	projectID := "p-" + suffix

	createNetwork, headers := command("create_network", "msg-net-"+suffix, "op-"+suffix, marshal(t, networkkit.CreateNetworkRequest{ProjectID: projectID, Name: "private"}))
	if err := handler.HandleNetworkCommand(ctx, "orion.command.network", createNetwork, headers); err != nil {
		t.Fatalf("create network command: %v", err)
	}
	networks, err := store.ListNetworks(ctx)
	if err != nil {
		t.Fatalf("list networks: %v", err)
	}
	var networkID string
	for _, item := range networks {
		if item.ProjectID == projectID {
			networkID = item.ID
		}
	}
	if networkID == "" {
		t.Fatalf("expected network for project %s", projectID)
	}

	if err := handler.HandleNetworkCommand(ctx, "orion.command.network", createNetwork, headers); err != nil {
		t.Fatalf("duplicate command must be ignored: %v", err)
	}
	networks, err = store.ListNetworks(ctx)
	if err != nil {
		t.Fatalf("list networks: %v", err)
	}
	count := 0
	for _, item := range networks {
		if item.ProjectID == projectID {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected idempotent processing, got %d networks", count)
	}

	createSubnet, subnetHeaders := command("create_subnet", "msg-sub-"+suffix, "op-sub-"+suffix, marshal(t, networkkit.CreateSubnetRequest{
		ProjectID: projectID, NetworkID: networkID, Name: "sub", CIDR: "10.0.0.0/24", EnableDHCP: true,
	}))
	if err := handler.HandleNetworkCommand(ctx, "orion.command.network", createSubnet, subnetHeaders); err != nil {
		t.Fatalf("create subnet command: %v", err)
	}

	subnets := service.ListSubnets(ctx)
	var subnetID string
	for _, item := range subnets {
		if item.NetworkID == networkID {
			subnetID = item.ID
		}
	}
	if subnetID == "" {
		t.Fatalf("expected subnet for network %s", networkID)
	}

	createPort, portHeaders := command("create_port", "msg-port-"+suffix, "op-port-"+suffix, marshal(t, networkkit.CreatePortRequest{
		ProjectID: projectID, NetworkID: networkID, BindingHostID: "host-a",
	}))
	if err := handler.HandleNetworkCommand(ctx, "orion.command.network", createPort, portHeaders); err != nil {
		t.Fatalf("create port command: %v", err)
	}

	ports, err := store.ListPorts(ctx)
	if err != nil {
		t.Fatalf("list ports: %v", err)
	}
	var portID string
	for _, item := range ports {
		if item.NetworkID == networkID {
			portID = item.ID
		}
	}
	if portID == "" {
		t.Fatalf("expected port for network %s", networkID)
	}

	updateBinding, bindingHeaders := command("update_port_binding", "msg-bind-"+suffix, "op-bind-"+suffix, marshal(t, map[string]string{
		"port_id": portID, "binding_host_id": "host-a", "binding_status": "ready", "binding_detail": "realized",
	}))
	if err := handler.HandleNetworkCommand(ctx, "orion.command.network", updateBinding, bindingHeaders); err != nil {
		t.Fatalf("update binding command: %v", err)
	}
	port, err := store.GetPort(ctx, portID)
	if err != nil {
		t.Fatalf("get port: %v", err)
	}
	if port.BindingStatus != "ready" || port.BindingDetail != "realized" || port.Status != "active" {
		t.Fatalf("unexpected port after binding: %+v", port)
	}

	if err := handler.HandleNetworkCommand(ctx, "orion.command.network", updateBinding, bindingHeaders); err != nil {
		t.Fatalf("duplicate binding command must be ignored: %v", err)
	}

	missingBinding, missingHeaders := command("update_port_binding", "msg-missing-"+suffix, "op-missing-"+suffix, marshal(t, map[string]string{
		"port_id": "missing", "binding_status": "ready",
	}))
	if err := handler.HandleNetworkCommand(ctx, "orion.command.network", missingBinding, missingHeaders); err == nil {
		t.Fatalf("expected missing port error")
	}
}

func TestHandleNetworkCommandUsesPayloadMessageID(t *testing.T) {
	handler, _, store := commandHarness(t)
	ctx := context.Background()
	suffix := uniqueSuffix()
	projectID := "p-" + suffix

	body, _ := json.Marshal(NetworkCommand{
		MessageID:   "payload-msg-" + suffix,
		OperationID: "op-" + suffix,
		Action:      "create_network",
		Payload:     marshal(t, networkkit.CreateNetworkRequest{ProjectID: projectID, Name: "private"}),
	})
	if err := handler.HandleNetworkCommand(ctx, "orion.command.network", body, map[string][]string{"Nats-Msg-Id": {}}); err != nil {
		t.Fatalf("create network command: %v", err)
	}

	networks, err := store.ListNetworks(ctx)
	if err != nil {
		t.Fatalf("list networks: %v", err)
	}
	count := 0
	for _, item := range networks {
		if item.ProjectID == projectID {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected one network, got %d", count)
	}

	if err := handler.HandleNetworkCommand(ctx, "orion.command.network", body, map[string][]string{}); err != nil {
		t.Fatalf("duplicate command must be ignored: %v", err)
	}
}

var commandSequence atomic.Int64

func uniqueSuffix() string {
	return strconv.FormatInt(commandSequence.Add(1), 36)
}
