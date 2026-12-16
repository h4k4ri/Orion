package httpadapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	networkkit "github.com/horizon/orion/libs/go/kit/network"
	"github.com/horizon/orion/services/orion-network/internal/application"
	"github.com/horizon/orion/services/orion-network/internal/ports"
)

type testStore struct {
	networks    map[string]networkkit.Network
	subnets     map[string]networkkit.Subnet
	ports       map[string]networkkit.Port
	groups      map[string]networkkit.SecurityGroup
	rules       map[string]networkkit.SecurityGroupRule
	routers     map[string]networkkit.Router
	interfaces  map[string]networkkit.RouterInterface
	floatingIPs map[string]networkkit.FloatingIP
}

func newTestStore() *testStore {
	return &testStore{
		networks:    map[string]networkkit.Network{},
		subnets:     map[string]networkkit.Subnet{},
		ports:       map[string]networkkit.Port{},
		groups:      map[string]networkkit.SecurityGroup{},
		rules:       map[string]networkkit.SecurityGroupRule{},
		routers:     map[string]networkkit.Router{},
		interfaces:  map[string]networkkit.RouterInterface{},
		floatingIPs: map[string]networkkit.FloatingIP{},
	}
}

func (s *testStore) SaveNetwork(_ context.Context, item networkkit.Network) error {
	s.networks[item.ID] = item
	return nil
}

func (s *testStore) GetNetwork(_ context.Context, id string) (networkkit.Network, error) {
	item, ok := s.networks[id]
	if !ok {
		return networkkit.Network{}, ports.ErrNetworkRecordNotFound
	}
	return item, nil
}

func (s *testStore) ListNetworks(context.Context) ([]networkkit.Network, error) {
	items := make([]networkkit.Network, 0, len(s.networks))
	for _, item := range s.networks {
		items = append(items, item)
	}
	return items, nil
}

func (s *testStore) DeleteNetwork(_ context.Context, id string) error {
	delete(s.networks, id)
	return nil
}

func (s *testStore) SaveSubnet(_ context.Context, item networkkit.Subnet) error {
	s.subnets[item.ID] = item
	return nil
}

func (s *testStore) GetSubnet(_ context.Context, id string) (networkkit.Subnet, error) {
	item, ok := s.subnets[id]
	if !ok {
		return networkkit.Subnet{}, ports.ErrSubnetRecordNotFound
	}
	return item, nil
}

func (s *testStore) ListSubnets(context.Context) ([]networkkit.Subnet, error) {
	items := make([]networkkit.Subnet, 0, len(s.subnets))
	for _, item := range s.subnets {
		items = append(items, item)
	}
	return items, nil
}

func (s *testStore) FirstSubnetByNetwork(_ context.Context, networkID string) (networkkit.Subnet, bool) {
	for _, item := range s.subnets {
		if item.NetworkID == networkID {
			return item, true
		}
	}
	return networkkit.Subnet{}, false
}

func (s *testStore) SavePort(_ context.Context, item networkkit.Port) error {
	s.ports[item.ID] = item
	return nil
}

func (s *testStore) GetPort(_ context.Context, id string) (networkkit.Port, error) {
	item, ok := s.ports[id]
	if !ok {
		return networkkit.Port{}, ports.ErrPortRecordNotFound
	}
	return item, nil
}

func (s *testStore) ListPorts(context.Context) ([]networkkit.Port, error) {
	items := make([]networkkit.Port, 0, len(s.ports))
	for _, item := range s.ports {
		items = append(items, item)
	}
	return items, nil
}

func (s *testStore) DeletePort(_ context.Context, id string) error {
	delete(s.ports, id)
	return nil
}

func (s *testStore) UsedIPsBySubnet(_ context.Context, subnetID string) (map[string]struct{}, error) {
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

func (s *testStore) SaveSecurityGroup(_ context.Context, group networkkit.SecurityGroup) error {
	s.groups[group.ID] = group
	return nil
}

func (s *testStore) GetSecurityGroup(_ context.Context, id string) (networkkit.SecurityGroup, error) {
	group, ok := s.groups[id]
	if !ok {
		return networkkit.SecurityGroup{}, ports.ErrSecurityGroupRecordNotFound
	}
	return group, nil
}

func (s *testStore) ListSecurityGroups(_ context.Context, projectID string) ([]networkkit.SecurityGroup, error) {
	items := make([]networkkit.SecurityGroup, 0)
	for _, group := range s.groups {
		if projectID == "" || group.ProjectID == projectID {
			items = append(items, group)
		}
	}
	return items, nil
}

func (s *testStore) DeleteSecurityGroup(_ context.Context, id string) error {
	delete(s.groups, id)
	return nil
}

func (s *testStore) SaveSecurityGroupRule(_ context.Context, rule networkkit.SecurityGroupRule) error {
	s.rules[rule.ID] = rule
	return nil
}

func (s *testStore) GetSecurityGroupRule(_ context.Context, id string) (networkkit.SecurityGroupRule, error) {
	rule, ok := s.rules[id]
	if !ok {
		return networkkit.SecurityGroupRule{}, ports.ErrSecurityGroupRuleRecordNotFound
	}
	return rule, nil
}

func (s *testStore) ListSecurityGroupRules(_ context.Context, groupID string) ([]networkkit.SecurityGroupRule, error) {
	items := make([]networkkit.SecurityGroupRule, 0)
	for _, rule := range s.rules {
		if groupID == "" || rule.SecurityGroupID == groupID {
			items = append(items, rule)
		}
	}
	return items, nil
}

func (s *testStore) DeleteSecurityGroupRule(_ context.Context, id string) error {
	delete(s.rules, id)
	return nil
}

func (s *testStore) SaveRouter(_ context.Context, router networkkit.Router) error {
	s.routers[router.ID] = router
	return nil
}

func (s *testStore) GetRouter(_ context.Context, id string) (networkkit.Router, error) {
	item, ok := s.routers[id]
	if !ok {
		return networkkit.Router{}, ports.ErrRouterRecordNotFound
	}
	return item, nil
}

func (s *testStore) ListRouters(_ context.Context, projectID string) ([]networkkit.Router, error) {
	items := make([]networkkit.Router, 0)
	for _, item := range s.routers {
		if projectID == "" || item.ProjectID == projectID {
			items = append(items, item)
		}
	}
	return items, nil
}

func (s *testStore) DeleteRouter(_ context.Context, id string) error {
	delete(s.routers, id)
	return nil
}

func (s *testStore) SaveRouterInterface(_ context.Context, item networkkit.RouterInterface) error {
	s.interfaces[item.ID] = item
	return nil
}

func (s *testStore) GetRouterInterface(_ context.Context, id string) (networkkit.RouterInterface, error) {
	item, ok := s.interfaces[id]
	if !ok {
		return networkkit.RouterInterface{}, ports.ErrRouterInterfaceRecordNotFound
	}
	return item, nil
}

func (s *testStore) ListRouterInterfaces(_ context.Context, routerID string) ([]networkkit.RouterInterface, error) {
	items := make([]networkkit.RouterInterface, 0)
	for _, item := range s.interfaces {
		if routerID == "" || item.RouterID == routerID {
			items = append(items, item)
		}
	}
	return items, nil
}

func (s *testStore) DeleteRouterInterface(_ context.Context, id string) error {
	delete(s.interfaces, id)
	return nil
}

func (s *testStore) SaveFloatingIP(_ context.Context, item networkkit.FloatingIP) error {
	s.floatingIPs[item.ID] = item
	return nil
}

func (s *testStore) GetFloatingIP(_ context.Context, id string) (networkkit.FloatingIP, error) {
	item, ok := s.floatingIPs[id]
	if !ok {
		return networkkit.FloatingIP{}, ports.ErrFloatingIPRecordNotFound
	}
	return item, nil
}

func (s *testStore) ListFloatingIPs(_ context.Context, projectID string) ([]networkkit.FloatingIP, error) {
	items := make([]networkkit.FloatingIP, 0)
	for _, item := range s.floatingIPs {
		if projectID == "" || item.ProjectID == projectID {
			items = append(items, item)
		}
	}
	return items, nil
}

func (s *testStore) DeleteFloatingIP(_ context.Context, id string) error {
	delete(s.floatingIPs, id)
	return nil
}

type testDriver struct {
	createSwitchErr error
	deleteSwitchErr error
	createPortErr   error
	deletePortErr   error
	portUp          bool
	createRouterErr error
	deleteRouterErr error
	addIfaceErr     error
	removeIfaceErr  error
	createFipErr    error
	deleteFipErr    error
	applyGroupsErr  error
}

func (d *testDriver) CreateLogicalSwitch(networkkit.Network) error { return d.createSwitchErr }
func (d *testDriver) DeleteLogicalSwitch(networkkit.Network) error { return d.deleteSwitchErr }
func (d *testDriver) CreateSubnet(networkkit.Network, networkkit.Subnet) (string, error) {
	return "dhcp-1", nil
}
func (d *testDriver) CreateLogicalSwitchPort(networkkit.Network, networkkit.Subnet, networkkit.Port) error {
	return d.createPortErr
}
func (d *testDriver) DeleteLogicalSwitchPort(string) error { return d.deletePortErr }
func (d *testDriver) GetLogicalSwitchPortUp(string) (bool, error) {
	return d.portUp, nil
}
func (d *testDriver) ApplySecurityGroups(networkkit.Network, networkkit.Port, []networkkit.SecurityGroupRule) error {
	return d.applyGroupsErr
}
func (d *testDriver) DeleteSecurityGroupBindings(string) error { return nil }
func (d *testDriver) CreateRouter(networkkit.Router) error     { return d.createRouterErr }
func (d *testDriver) DeleteRouter(networkkit.Router) error     { return d.deleteRouterErr }
func (d *testDriver) AddRouterInterface(networkkit.Router, networkkit.Subnet, networkkit.Port) error {
	return d.addIfaceErr
}
func (d *testDriver) RemoveRouterInterface(networkkit.Router, networkkit.RouterInterface) error {
	return d.removeIfaceErr
}
func (d *testDriver) CreateFloatingIP(networkkit.Router, networkkit.FloatingIP, networkkit.Port) error {
	return d.createFipErr
}
func (d *testDriver) DeleteFloatingIP(networkkit.Router, networkkit.FloatingIP) error {
	return d.deleteFipErr
}

type failingStore struct {
	*testStore
	err error
}

func (s *failingStore) GetNetwork(context.Context, string) (networkkit.Network, error) {
	return networkkit.Network{}, s.err
}

type quotaStore struct {
	*testStore
	err error
}

func (s *quotaStore) AllocateProjectQuota(context.Context, string, int, int) error {
	return s.err
}

func (s *quotaStore) ReleaseProjectQuota(context.Context, string, int, int) error { return nil }

func newTestServer(t *testing.T, store ports.NetworkStore, driver ports.Driver) *httptest.Server {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	service := application.NewService(store, driver, nil)
	server := httptest.NewServer(NewHandler(logger, service).Routes())
	t.Cleanup(server.Close)
	return server
}

func doRequest(t *testing.T, server *httptest.Server, method, path string, body string) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = bytes.NewReader([]byte(body))
	}
	req, err := http.NewRequest(method, server.URL+path, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatalf("request %s %s: %v", method, path, err)
	}
	payload, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp, payload
}

func doJSON(t *testing.T, server *httptest.Server, method, path string, body any) (*http.Response, []byte) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	return doRequest(t, server, method, path, string(raw))
}

func expectStatus(t *testing.T, resp *http.Response, want int) {
	t.Helper()
	if resp.StatusCode != want {
		t.Fatalf("expected status %d, got %d", want, resp.StatusCode)
	}
}

func decodeMap(t *testing.T, payload []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(payload, &out); err != nil {
		t.Fatalf("decode response %q: %v", string(payload), err)
	}
	return out
}

func TestHealthAndReady(t *testing.T) {
	server := newTestServer(t, newTestStore(), &testDriver{})

	resp, payload := doRequest(t, server, http.MethodGet, "/healthz", "")
	expectStatus(t, resp, http.StatusOK)
	if decodeMap(t, payload)["status"] != "ok" {
		t.Fatalf("unexpected health response: %s", payload)
	}

	resp, payload = doRequest(t, server, http.MethodGet, "/readyz", "")
	expectStatus(t, resp, http.StatusOK)
	if decodeMap(t, payload)["status"] != "ready" {
		t.Fatalf("unexpected ready response: %s", payload)
	}
}

func TestNetworkEndpoints(t *testing.T) {
	store := newTestStore()
	server := newTestServer(t, store, &testDriver{})

	resp, payload := doJSON(t, server, http.MethodPost, "/v1/networks/", networkkit.CreateNetworkRequest{ProjectID: "p1", Name: "private"})
	expectStatus(t, resp, http.StatusCreated)
	created := decodeMap(t, payload)["network"].(map[string]any)
	networkID := created["id"].(string)

	resp, payload = doRequest(t, server, http.MethodGet, "/v1/networks/"+networkID, "")
	expectStatus(t, resp, http.StatusOK)
	if decodeMap(t, payload)["network"].(map[string]any)["name"] != "private" {
		t.Fatalf("unexpected network: %s", payload)
	}

	resp, payload = doRequest(t, server, http.MethodGet, "/v1/networks/", "")
	expectStatus(t, resp, http.StatusOK)
	if len(decodeMap(t, payload)["networks"].([]any)) != 1 {
		t.Fatalf("expected one network: %s", payload)
	}

	resp, _ = doRequest(t, server, http.MethodDelete, "/v1/networks/"+networkID, "")
	expectStatus(t, resp, http.StatusNoContent)

	resp, _ = doRequest(t, server, http.MethodGet, "/v1/networks/"+networkID, "")
	expectStatus(t, resp, http.StatusNotFound)

	resp, _ = doRequest(t, server, http.MethodPost, "/v1/networks/", "{not json")
	expectStatus(t, resp, http.StatusBadRequest)
}

func TestNetworkConflictAndBackendErrors(t *testing.T) {
	store := newTestStore()
	store.networks["net_1"] = networkkit.Network{ID: "net_1", Name: "net"}
	store.subnets["sub_1"] = networkkit.Subnet{ID: "sub_1", NetworkID: "net_1", CIDR: "10.0.0.0/24"}
	server := newTestServer(t, store, &testDriver{})

	resp, _ := doRequest(t, server, http.MethodDelete, "/v1/networks/net_1", "")
	expectStatus(t, resp, http.StatusConflict)

	driver := &testDriver{deleteSwitchErr: ports.ErrBackendUnavailable}
	store2 := newTestStore()
	store2.networks["net_2"] = networkkit.Network{ID: "net_2"}
	server = newTestServer(t, store2, driver)
	resp, _ = doRequest(t, server, http.MethodDelete, "/v1/networks/net_2", "")
	expectStatus(t, resp, http.StatusServiceUnavailable)

	driver.deleteSwitchErr = errors.New("ovsdb failure")
	resp, _ = doRequest(t, server, http.MethodDelete, "/v1/networks/net_2", "")
	expectStatus(t, resp, http.StatusInternalServerError)

	failing := &failingStore{testStore: newTestStore(), err: errors.New("db down")}
	server = newTestServer(t, failing, &testDriver{})
	resp, _ = doRequest(t, server, http.MethodGet, "/v1/networks/any", "")
	expectStatus(t, resp, http.StatusInternalServerError)
}

func TestSubnetEndpoints(t *testing.T) {
	store := newTestStore()
	store.networks["net_1"] = networkkit.Network{ID: "net_1", ProjectID: "p1"}
	server := newTestServer(t, store, &testDriver{})

	resp, payload := doJSON(t, server, http.MethodPost, "/v1/subnets/", networkkit.CreateSubnetRequest{ProjectID: "p1", NetworkID: "net_1", CIDR: "10.0.0.0/24", Name: "sub"})
	expectStatus(t, resp, http.StatusCreated)
	subnetID := decodeMap(t, payload)["subnet"].(map[string]any)["id"].(string)

	resp, payload = doRequest(t, server, http.MethodGet, "/v1/subnets/"+subnetID, "")
	expectStatus(t, resp, http.StatusOK)
	if decodeMap(t, payload)["subnet"].(map[string]any)["gateway_ip"] != "10.0.0.1" {
		t.Fatalf("unexpected subnet: %s", payload)
	}

	resp, payload = doRequest(t, server, http.MethodGet, "/v1/subnets/", "")
	expectStatus(t, resp, http.StatusOK)
	if len(decodeMap(t, payload)["subnets"].([]any)) != 1 {
		t.Fatalf("expected one subnet: %s", payload)
	}

	resp, _ = doRequest(t, server, http.MethodPost, "/v1/subnets/", "{bad")
	expectStatus(t, resp, http.StatusBadRequest)

	resp, _ = doJSON(t, server, http.MethodPost, "/v1/subnets/", networkkit.CreateSubnetRequest{NetworkID: "net_1", CIDR: "bad"})
	expectStatus(t, resp, http.StatusBadRequest)

	resp, _ = doJSON(t, server, http.MethodPost, "/v1/subnets/", networkkit.CreateSubnetRequest{NetworkID: "missing", CIDR: "10.0.0.0/24"})
	expectStatus(t, resp, http.StatusNotFound)

	resp, _ = doRequest(t, server, http.MethodGet, "/v1/subnets/missing", "")
	expectStatus(t, resp, http.StatusNotFound)
}

func TestPortEndpoints(t *testing.T) {
	store := newTestStore()
	store.networks["net_1"] = networkkit.Network{ID: "net_1", ProjectID: "p1"}
	store.subnets["sub_1"] = networkkit.Subnet{ID: "sub_1", NetworkID: "net_1", CIDR: "10.0.0.0/24", GatewayIP: "10.0.0.1"}
	server := newTestServer(t, store, &testDriver{})

	resp, payload := doJSON(t, server, http.MethodPost, "/v1/ports/", networkkit.CreatePortRequest{ProjectID: "p1", NetworkID: "net_1", BindingHostID: "host-a"})
	expectStatus(t, resp, http.StatusCreated)
	portID := decodeMap(t, payload)["port"].(map[string]any)["id"].(string)

	resp, payload = doRequest(t, server, http.MethodGet, "/v1/ports/?binding_host_id=host-a", "")
	expectStatus(t, resp, http.StatusOK)
	if len(decodeMap(t, payload)["ports"].([]any)) != 1 {
		t.Fatalf("expected one port: %s", payload)
	}
	resp, payload = doRequest(t, server, http.MethodGet, "/v1/ports/?binding_host_id=host-b", "")
	expectStatus(t, resp, http.StatusOK)
	if len(decodeMap(t, payload)["ports"].([]any)) != 0 {
		t.Fatalf("expected no ports: %s", payload)
	}

	resp, _ = doJSON(t, server, http.MethodPost, "/v1/ports/"+portID+"/binding", networkkit.UpdatePortBindingRequest{BindingHostID: "host-a", BindingStatus: "ready"})
	expectStatus(t, resp, http.StatusOK)

	resp, _ = doJSON(t, server, http.MethodPost, "/v1/ports/"+portID+"/binding", networkkit.UpdatePortBindingRequest{BindingHostID: "host-b"})
	expectStatus(t, resp, http.StatusConflict)

	resp, _ = doRequest(t, server, http.MethodPost, "/v1/ports/"+portID+"/binding", "{bad")
	expectStatus(t, resp, http.StatusBadRequest)

	resp, _ = doRequest(t, server, http.MethodGet, "/v1/ports/"+portID, "")
	expectStatus(t, resp, http.StatusOK)

	resp, _ = doRequest(t, server, http.MethodDelete, "/v1/ports/"+portID, "")
	expectStatus(t, resp, http.StatusNoContent)

	resp, _ = doRequest(t, server, http.MethodDelete, "/v1/ports/"+portID, "")
	expectStatus(t, resp, http.StatusNotFound)

	resp, _ = doRequest(t, server, http.MethodGet, "/v1/ports/missing", "")
	expectStatus(t, resp, http.StatusNotFound)

	resp, _ = doRequest(t, server, http.MethodPost, "/v1/ports/", "{bad")
	expectStatus(t, resp, http.StatusBadRequest)
}

func TestPortConflictAndQuotaErrors(t *testing.T) {
	store := newTestStore()
	store.networks["net_1"] = networkkit.Network{ID: "net_1"}
	store.ports["port_1"] = networkkit.Port{ID: "port_1", NetworkID: "net_1"}
	server := newTestServer(t, store, &testDriver{})

	resp, _ := doJSON(t, server, http.MethodPost, "/v1/ports/", networkkit.CreatePortRequest{NetworkID: "net_1"})
	expectStatus(t, resp, http.StatusConflict)

	quota := &quotaStore{testStore: store, err: ports.ErrQuotaExceeded}
	server = newTestServer(t, quota, &testDriver{})
	resp, _ = doJSON(t, server, http.MethodPost, "/v1/ports/", networkkit.CreatePortRequest{NetworkID: "net_missing"})
	expectStatus(t, resp, http.StatusNotFound)

	store.subnets["sub_1"] = networkkit.Subnet{ID: "sub_1", NetworkID: "net_1", CIDR: "10.0.0.0/24", GatewayIP: "10.0.0.1"}
	resp, _ = doJSON(t, server, http.MethodPost, "/v1/ports/", networkkit.CreatePortRequest{NetworkID: "net_1"})
	expectStatus(t, resp, http.StatusTooManyRequests)

	driver := &testDriver{createPortErr: ports.ErrBackendUnavailable}
	server = newTestServer(t, store, driver)
	resp, _ = doJSON(t, server, http.MethodPost, "/v1/ports/", networkkit.CreatePortRequest{NetworkID: "net_1"})
	expectStatus(t, resp, http.StatusServiceUnavailable)
}

func TestSecurityGroupEndpoints(t *testing.T) {
	store := newTestStore()
	server := newTestServer(t, store, &testDriver{})

	resp, payload := doJSON(t, server, http.MethodPost, "/v1/security-groups/", networkkit.CreateSecurityGroupRequest{ProjectID: "p1", Name: "default"})
	expectStatus(t, resp, http.StatusCreated)
	groupID := decodeMap(t, payload)["security_group"].(map[string]any)["id"].(string)

	resp, payload = doRequest(t, server, http.MethodGet, "/v1/security-groups/"+groupID, "")
	expectStatus(t, resp, http.StatusOK)
	if decodeMap(t, payload)["security_group"].(map[string]any)["name"] != "default" {
		t.Fatalf("unexpected group: %s", payload)
	}

	resp, payload = doRequest(t, server, http.MethodGet, "/v1/security-groups/", "")
	expectStatus(t, resp, http.StatusOK)
	if len(decodeMap(t, payload)["security_groups"].([]any)) != 1 {
		t.Fatalf("expected one group: %s", payload)
	}

	resp, payload = doJSON(t, server, http.MethodPost, "/v1/security-groups/"+groupID+"/rules", networkkit.CreateSecurityGroupRuleRequest{Direction: "ingress", Protocol: "tcp", PortMin: 22, PortMax: 22})
	expectStatus(t, resp, http.StatusCreated)
	ruleID := decodeMap(t, payload)["security_group_rule"].(map[string]any)["id"].(string)

	resp, payload = doRequest(t, server, http.MethodGet, "/v1/security-groups/"+groupID+"/rules", "")
	expectStatus(t, resp, http.StatusOK)
	if len(decodeMap(t, payload)["security_group_rules"].([]any)) != 1 {
		t.Fatalf("expected one rule: %s", payload)
	}

	resp, _ = doRequest(t, server, http.MethodPost, "/v1/security-groups/"+groupID+"/rules", "{bad")
	expectStatus(t, resp, http.StatusBadRequest)

	resp, _ = doJSON(t, server, http.MethodPost, "/v1/security-groups/"+groupID+"/rules", networkkit.CreateSecurityGroupRuleRequest{Direction: "sideways"})
	expectStatus(t, resp, http.StatusBadRequest)

	resp, _ = doRequest(t, server, http.MethodDelete, "/v1/security-group-rules/"+ruleID, "")
	expectStatus(t, resp, http.StatusNoContent)

	resp, _ = doRequest(t, server, http.MethodDelete, "/v1/security-group-rules/"+ruleID, "")
	expectStatus(t, resp, http.StatusNotFound)

	resp, _ = doRequest(t, server, http.MethodDelete, "/v1/security-groups/"+groupID, "")
	expectStatus(t, resp, http.StatusNoContent)

	resp, _ = doRequest(t, server, http.MethodGet, "/v1/security-groups/missing", "")
	expectStatus(t, resp, http.StatusNotFound)

	resp, _ = doRequest(t, server, http.MethodPost, "/v1/security-groups/", "{bad")
	expectStatus(t, resp, http.StatusBadRequest)

	store.groups["sg_1"] = networkkit.SecurityGroup{ID: "sg_1", ProjectID: "p1"}
	store.rules["sgr_1"] = networkkit.SecurityGroupRule{ID: "sgr_1", SecurityGroupID: "sg_1"}
	resp, _ = doRequest(t, server, http.MethodDelete, "/v1/security-groups/sg_1", "")
	expectStatus(t, resp, http.StatusInternalServerError)
}

func TestRouterEndpoints(t *testing.T) {
	store := newTestStore()
	store.networks["net_1"] = networkkit.Network{ID: "net_1", ProjectID: "p1"}
	store.subnets["sub_1"] = networkkit.Subnet{ID: "sub_1", ProjectID: "p1", NetworkID: "net_1", CIDR: "10.0.0.0/24", GatewayIP: "10.0.0.1"}
	server := newTestServer(t, store, &testDriver{})

	resp, payload := doJSON(t, server, http.MethodPost, "/v1/routers/", networkkit.CreateRouterRequest{ProjectID: "p1", Name: "edge"})
	expectStatus(t, resp, http.StatusCreated)
	routerID := decodeMap(t, payload)["router"].(map[string]any)["id"].(string)

	resp, payload = doRequest(t, server, http.MethodGet, "/v1/routers/"+routerID, "")
	expectStatus(t, resp, http.StatusOK)
	if decodeMap(t, payload)["router"].(map[string]any)["name"] != "edge" {
		t.Fatalf("unexpected router: %s", payload)
	}

	resp, payload = doRequest(t, server, http.MethodGet, "/v1/routers/", "")
	expectStatus(t, resp, http.StatusOK)
	if len(decodeMap(t, payload)["routers"].([]any)) != 1 {
		t.Fatalf("expected one router: %s", payload)
	}

	resp, payload = doRequest(t, server, http.MethodPost, "/v1/routers/"+routerID+"/interfaces", `{"subnet_id":"sub_1"}`)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create interface: status %d body %s", resp.StatusCode, payload)
	}
	ifaceID := decodeMap(t, payload)["interface"].(map[string]any)["id"].(string)

	resp, payload = doRequest(t, server, http.MethodGet, "/v1/routers/"+routerID+"/interfaces", "")
	expectStatus(t, resp, http.StatusOK)
	if len(decodeMap(t, payload)["interfaces"].([]any)) != 1 {
		t.Fatalf("expected one interface: %s", payload)
	}

	resp, _ = doRequest(t, server, http.MethodDelete, "/v1/routers/"+routerID, "")
	expectStatus(t, resp, http.StatusConflict)

	resp, _ = doRequest(t, server, http.MethodDelete, "/v1/router-interfaces/"+ifaceID, "")
	expectStatus(t, resp, http.StatusNoContent)

	resp, _ = doRequest(t, server, http.MethodDelete, "/v1/router-interfaces/"+ifaceID, "")
	expectStatus(t, resp, http.StatusNotFound)

	resp, _ = doRequest(t, server, http.MethodDelete, "/v1/routers/"+routerID, "")
	expectStatus(t, resp, http.StatusNoContent)

	resp, _ = doRequest(t, server, http.MethodGet, "/v1/routers/missing", "")
	expectStatus(t, resp, http.StatusNotFound)

	resp, _ = doRequest(t, server, http.MethodPost, "/v1/routers/", "{bad")
	expectStatus(t, resp, http.StatusBadRequest)

	resp, _ = doJSON(t, server, http.MethodPost, "/v1/routers/", networkkit.CreateRouterRequest{Name: "missing-project"})
	expectStatus(t, resp, http.StatusBadRequest)

	resp, _ = doRequest(t, server, http.MethodPost, "/v1/routers/"+routerID+"/interfaces", "{bad")
	expectStatus(t, resp, http.StatusBadRequest)
}

func TestRouterUnsupportedEndpoints(t *testing.T) {
	store := newTestStore()
	server := newTestServer(t, struct{ ports.NetworkStore }{store}, &testDriver{})

	requests := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/v1/routers/", ""},
		{http.MethodPost, "/v1/routers/", `{"project_id":"p1","name":"r"}`},
		{http.MethodGet, "/v1/routers/r1", ""},
		{http.MethodDelete, "/v1/routers/r1", ""},
		{http.MethodGet, "/v1/routers/r1/interfaces", ""},
		{http.MethodPost, "/v1/routers/r1/interfaces", `{"subnet_id":"s1"}`},
		{http.MethodDelete, "/v1/router-interfaces/i1", ""},
		{http.MethodGet, "/v1/floating-ips/", ""},
		{http.MethodPost, "/v1/floating-ips/", `{"project_id":"p1","floating_network_id":"ext"}`},
		{http.MethodGet, "/v1/floating-ips/f1", ""},
		{http.MethodDelete, "/v1/floating-ips/f1", ""},
	}
	for _, item := range requests {
		resp, _ := doRequest(t, server, item.method, item.path, item.body)
		if resp.StatusCode != http.StatusNotImplemented {
			t.Fatalf("%s %s: expected 501, got %d", item.method, item.path, resp.StatusCode)
		}
	}
}

func TestFloatingIPEndpoints(t *testing.T) {
	store := newTestStore()
	store.networks["ext_net"] = networkkit.Network{ID: "ext_net", ProjectID: "p1"}
	store.subnets["ext_sub"] = networkkit.Subnet{ID: "ext_sub", NetworkID: "ext_net", CIDR: "203.0.113.0/24", GatewayIP: "203.0.113.1"}
	store.routers["r1"] = networkkit.Router{ID: "r1", ProjectID: "p1", ExternalNetworkID: "ext_net"}
	server := newTestServer(t, store, &testDriver{})

	resp, payload := doJSON(t, server, http.MethodPost, "/v1/floating-ips/", networkkit.CreateFloatingIPRequest{ProjectID: "p1", FloatingNetworkID: "ext_net", RouterID: "r1"})
	expectStatus(t, resp, http.StatusCreated)
	fipID := decodeMap(t, payload)["floating_ip"].(map[string]any)["id"].(string)

	resp, payload = doRequest(t, server, http.MethodGet, "/v1/floating-ips/"+fipID, "")
	expectStatus(t, resp, http.StatusOK)
	if decodeMap(t, payload)["floating_ip"].(map[string]any)["floating_ip"] != "203.0.113.2" {
		t.Fatalf("unexpected floating ip: %s", payload)
	}

	resp, payload = doRequest(t, server, http.MethodGet, "/v1/floating-ips/?project_id=p1", "")
	expectStatus(t, resp, http.StatusOK)
	if len(decodeMap(t, payload)["floating_ips"].([]any)) != 1 {
		t.Fatalf("expected one floating ip: %s", payload)
	}

	resp, _ = doRequest(t, server, http.MethodDelete, "/v1/floating-ips/"+fipID, "")
	expectStatus(t, resp, http.StatusNoContent)

	resp, _ = doRequest(t, server, http.MethodGet, "/v1/floating-ips/"+fipID, "")
	expectStatus(t, resp, http.StatusNotFound)

	resp, _ = doRequest(t, server, http.MethodPost, "/v1/floating-ips/", "{bad")
	expectStatus(t, resp, http.StatusBadRequest)

	resp, _ = doJSON(t, server, http.MethodPost, "/v1/floating-ips/", networkkit.CreateFloatingIPRequest{ProjectID: "p1"})
	expectStatus(t, resp, http.StatusBadRequest)

	resp, _ = doJSON(t, server, http.MethodPost, "/v1/floating-ips/", networkkit.CreateFloatingIPRequest{ProjectID: "p1", FloatingNetworkID: "ext_net", RouterID: "missing"})
	expectStatus(t, resp, http.StatusNotFound)

	resp, _ = doRequest(t, server, http.MethodDelete, "/v1/floating-ips/missing", "")
	expectStatus(t, resp, http.StatusNotFound)
}

func TestInvalidJSONBodies(t *testing.T) {
	server := newTestServer(t, newTestStore(), &testDriver{})
	paths := []string{"/v1/networks/", "/v1/subnets/", "/v1/ports/", "/v1/security-groups/"}
	for _, path := range paths {
		resp, _ := doRequest(t, server, http.MethodPost, path, "[]")
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("POST %s: expected 400, got %d", path, resp.StatusCode)
		}
	}
}

func TestRouterInterfaceNotFoundMapping(t *testing.T) {
	store := newTestStore()
	server := newTestServer(t, store, &testDriver{})
	resp, _ := doRequest(t, server, http.MethodDelete, "/v1/router-interfaces/missing", "")
	expectStatus(t, resp, http.StatusNotFound)
	if !strings.Contains(strings.ToLower(resp.Status), "not found") {
		t.Fatalf("unexpected status: %s", resp.Status)
	}
}
