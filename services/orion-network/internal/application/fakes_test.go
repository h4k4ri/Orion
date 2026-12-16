package application

import (
	"context"
	"errors"

	"github.com/horizon/orion/libs/go/kit/events"
	networkkit "github.com/horizon/orion/libs/go/kit/network"
	"github.com/horizon/orion/services/orion-network/internal/ports"
)

type memStore struct {
	networks    map[string]networkkit.Network
	subnets     map[string]networkkit.Subnet
	ports       map[string]networkkit.Port
	groups      map[string]networkkit.SecurityGroup
	rules       map[string]networkkit.SecurityGroupRule
	routers     map[string]networkkit.Router
	interfaces  map[string]networkkit.RouterInterface
	floatingIPs map[string]networkkit.FloatingIP
	finalizers  map[string]map[string]struct{}

	allocations   [][3]any
	releases      [][3]any
	releasedPorts int

	getNetworkErr  error
	saveNetworkErr error
	deleteNetwork  error
	listNetworks   error

	getSubnetErr  error
	saveSubnetErr error
	listSubnets   error

	getPortErr  error
	savePortErr error
	deletePort  error
	listPorts   error
	usedIPsErr  error

	getGroupErr  error
	saveGroupErr error
	deleteGroup  error
	listGroups   error
	getRuleErr   error
	saveRuleErr  error
	deleteRule   error
	listRules    error

	getRouterErr  error
	saveRouterErr error
	deleteRouter  error
	listRouters   error
	getIfaceErr   error
	saveIfaceErr  error
	deleteIface   error
	listIfaces    error
	getFipErr     error
	saveFipErr    error
	deleteFip     error
	listFips      error

	quotaAllocErr   error
	quotaReleaseErr error

	ensureFinalizersErr error
	removeFinalizerErr  error
	listFinalizersErr   error
}

func newMemStore() *memStore {
	return &memStore{
		networks:    map[string]networkkit.Network{},
		subnets:     map[string]networkkit.Subnet{},
		ports:       map[string]networkkit.Port{},
		groups:      map[string]networkkit.SecurityGroup{},
		rules:       map[string]networkkit.SecurityGroupRule{},
		routers:     map[string]networkkit.Router{},
		interfaces:  map[string]networkkit.RouterInterface{},
		floatingIPs: map[string]networkkit.FloatingIP{},
		finalizers:  map[string]map[string]struct{}{},
	}
}

func finalizerKey(resourceType, resourceID string) string {
	return resourceType + "/" + resourceID
}

func (s *memStore) AllocateProjectQuota(_ context.Context, projectID string, networks, ports int) error {
	if s.quotaAllocErr != nil {
		return s.quotaAllocErr
	}
	s.allocations = append(s.allocations, [3]any{projectID, networks, ports})
	return nil
}

func (s *memStore) ReleaseProjectQuota(_ context.Context, projectID string, networks, ports int) error {
	s.releases = append(s.releases, [3]any{projectID, networks, ports})
	if ports > 0 {
		s.releasedPorts++
	}
	return s.quotaReleaseErr
}

func (s *memStore) EnsureFinalizers(_ context.Context, resourceType, resourceID string, finalizers []string) error {
	if s.ensureFinalizersErr != nil {
		return s.ensureFinalizersErr
	}
	key := finalizerKey(resourceType, resourceID)
	if s.finalizers[key] == nil {
		s.finalizers[key] = map[string]struct{}{}
	}
	for _, item := range finalizers {
		s.finalizers[key][item] = struct{}{}
	}
	return nil
}

func (s *memStore) RemoveFinalizer(_ context.Context, resourceType, resourceID, finalizer string) error {
	if s.removeFinalizerErr != nil {
		return s.removeFinalizerErr
	}
	delete(s.finalizers[finalizerKey(resourceType, resourceID)], finalizer)
	return nil
}

func (s *memStore) ListFinalizers(_ context.Context, resourceType, resourceID string) ([]string, error) {
	if s.listFinalizersErr != nil {
		return nil, s.listFinalizersErr
	}
	items := make([]string, 0)
	for item := range s.finalizers[finalizerKey(resourceType, resourceID)] {
		items = append(items, item)
	}
	return items, nil
}

func (s *memStore) SaveNetwork(_ context.Context, item networkkit.Network) error {
	if s.saveNetworkErr != nil {
		return s.saveNetworkErr
	}
	s.networks[item.ID] = item
	return nil
}

func (s *memStore) GetNetwork(_ context.Context, id string) (networkkit.Network, error) {
	if s.getNetworkErr != nil {
		return networkkit.Network{}, s.getNetworkErr
	}
	item, ok := s.networks[id]
	if !ok {
		return networkkit.Network{}, ports.ErrNetworkRecordNotFound
	}
	return item, nil
}

func (s *memStore) ListNetworks(context.Context) ([]networkkit.Network, error) {
	if s.listNetworks != nil {
		return nil, s.listNetworks
	}
	items := make([]networkkit.Network, 0, len(s.networks))
	for _, item := range s.networks {
		items = append(items, item)
	}
	return items, nil
}

func (s *memStore) DeleteNetwork(_ context.Context, id string) error {
	if s.deleteNetwork != nil {
		return s.deleteNetwork
	}
	delete(s.networks, id)
	return nil
}

func (s *memStore) SaveSubnet(_ context.Context, item networkkit.Subnet) error {
	if s.saveSubnetErr != nil {
		return s.saveSubnetErr
	}
	s.subnets[item.ID] = item
	return nil
}

func (s *memStore) GetSubnet(_ context.Context, id string) (networkkit.Subnet, error) {
	if s.getSubnetErr != nil {
		return networkkit.Subnet{}, s.getSubnetErr
	}
	item, ok := s.subnets[id]
	if !ok {
		return networkkit.Subnet{}, ports.ErrSubnetRecordNotFound
	}
	return item, nil
}

func (s *memStore) ListSubnets(context.Context) ([]networkkit.Subnet, error) {
	if s.listSubnets != nil {
		return nil, s.listSubnets
	}
	items := make([]networkkit.Subnet, 0, len(s.subnets))
	for _, item := range s.subnets {
		items = append(items, item)
	}
	return items, nil
}

func (s *memStore) FirstSubnetByNetwork(_ context.Context, networkID string) (networkkit.Subnet, bool) {
	for _, item := range s.subnets {
		if item.NetworkID == networkID {
			return item, true
		}
	}
	return networkkit.Subnet{}, false
}

func (s *memStore) SavePort(_ context.Context, item networkkit.Port) error {
	if s.savePortErr != nil {
		return s.savePortErr
	}
	s.ports[item.ID] = item
	return nil
}

func (s *memStore) GetPort(_ context.Context, id string) (networkkit.Port, error) {
	if s.getPortErr != nil {
		return networkkit.Port{}, s.getPortErr
	}
	item, ok := s.ports[id]
	if !ok {
		return networkkit.Port{}, ports.ErrPortRecordNotFound
	}
	return item, nil
}

func (s *memStore) ListPorts(context.Context) ([]networkkit.Port, error) {
	if s.listPorts != nil {
		return nil, s.listPorts
	}
	items := make([]networkkit.Port, 0, len(s.ports))
	for _, item := range s.ports {
		items = append(items, item)
	}
	return items, nil
}

func (s *memStore) DeletePort(_ context.Context, id string) error {
	if s.deletePort != nil {
		return s.deletePort
	}
	delete(s.ports, id)
	return nil
}

func (s *memStore) UsedIPsBySubnet(_ context.Context, subnetID string) (map[string]struct{}, error) {
	if s.usedIPsErr != nil {
		return nil, s.usedIPsErr
	}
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

func (s *memStore) SaveSecurityGroup(_ context.Context, group networkkit.SecurityGroup) error {
	if s.saveGroupErr != nil {
		return s.saveGroupErr
	}
	s.groups[group.ID] = group
	return nil
}

func (s *memStore) GetSecurityGroup(_ context.Context, id string) (networkkit.SecurityGroup, error) {
	if s.getGroupErr != nil {
		return networkkit.SecurityGroup{}, s.getGroupErr
	}
	group, ok := s.groups[id]
	if !ok {
		return networkkit.SecurityGroup{}, ports.ErrSecurityGroupRecordNotFound
	}
	return group, nil
}

func (s *memStore) ListSecurityGroups(_ context.Context, projectID string) ([]networkkit.SecurityGroup, error) {
	if s.listGroups != nil {
		return nil, s.listGroups
	}
	items := make([]networkkit.SecurityGroup, 0)
	for _, group := range s.groups {
		if projectID == "" || group.ProjectID == projectID {
			items = append(items, group)
		}
	}
	return items, nil
}

func (s *memStore) DeleteSecurityGroup(_ context.Context, id string) error {
	if s.deleteGroup != nil {
		return s.deleteGroup
	}
	delete(s.groups, id)
	return nil
}

func (s *memStore) SaveSecurityGroupRule(_ context.Context, rule networkkit.SecurityGroupRule) error {
	if s.saveRuleErr != nil {
		return s.saveRuleErr
	}
	s.rules[rule.ID] = rule
	return nil
}

func (s *memStore) GetSecurityGroupRule(_ context.Context, id string) (networkkit.SecurityGroupRule, error) {
	if s.getRuleErr != nil {
		return networkkit.SecurityGroupRule{}, s.getRuleErr
	}
	rule, ok := s.rules[id]
	if !ok {
		return networkkit.SecurityGroupRule{}, ports.ErrSecurityGroupRuleRecordNotFound
	}
	return rule, nil
}

func (s *memStore) ListSecurityGroupRules(_ context.Context, groupID string) ([]networkkit.SecurityGroupRule, error) {
	if s.listRules != nil {
		return nil, s.listRules
	}
	items := make([]networkkit.SecurityGroupRule, 0)
	for _, rule := range s.rules {
		if groupID == "" || rule.SecurityGroupID == groupID {
			items = append(items, rule)
		}
	}
	return items, nil
}

func (s *memStore) DeleteSecurityGroupRule(_ context.Context, id string) error {
	if s.deleteRule != nil {
		return s.deleteRule
	}
	delete(s.rules, id)
	return nil
}

func (s *memStore) SaveRouter(_ context.Context, router networkkit.Router) error {
	if s.saveRouterErr != nil {
		return s.saveRouterErr
	}
	s.routers[router.ID] = router
	return nil
}

func (s *memStore) GetRouter(_ context.Context, id string) (networkkit.Router, error) {
	if s.getRouterErr != nil {
		return networkkit.Router{}, s.getRouterErr
	}
	router, ok := s.routers[id]
	if !ok {
		return networkkit.Router{}, ports.ErrRouterRecordNotFound
	}
	return router, nil
}

func (s *memStore) ListRouters(_ context.Context, projectID string) ([]networkkit.Router, error) {
	if s.listRouters != nil {
		return nil, s.listRouters
	}
	items := make([]networkkit.Router, 0)
	for _, router := range s.routers {
		if projectID == "" || router.ProjectID == projectID {
			items = append(items, router)
		}
	}
	return items, nil
}

func (s *memStore) DeleteRouter(_ context.Context, id string) error {
	if s.deleteRouter != nil {
		return s.deleteRouter
	}
	delete(s.routers, id)
	return nil
}

func (s *memStore) SaveRouterInterface(_ context.Context, item networkkit.RouterInterface) error {
	if s.saveIfaceErr != nil {
		return s.saveIfaceErr
	}
	s.interfaces[item.ID] = item
	return nil
}

func (s *memStore) GetRouterInterface(_ context.Context, id string) (networkkit.RouterInterface, error) {
	if s.getIfaceErr != nil {
		return networkkit.RouterInterface{}, s.getIfaceErr
	}
	item, ok := s.interfaces[id]
	if !ok {
		return networkkit.RouterInterface{}, ports.ErrRouterInterfaceRecordNotFound
	}
	return item, nil
}

func (s *memStore) ListRouterInterfaces(_ context.Context, routerID string) ([]networkkit.RouterInterface, error) {
	if s.listIfaces != nil {
		return nil, s.listIfaces
	}
	items := make([]networkkit.RouterInterface, 0)
	for _, item := range s.interfaces {
		if routerID == "" || item.RouterID == routerID {
			items = append(items, item)
		}
	}
	return items, nil
}

func (s *memStore) DeleteRouterInterface(_ context.Context, id string) error {
	if s.deleteIface != nil {
		return s.deleteIface
	}
	delete(s.interfaces, id)
	return nil
}

func (s *memStore) SaveFloatingIP(_ context.Context, item networkkit.FloatingIP) error {
	if s.saveFipErr != nil {
		return s.saveFipErr
	}
	s.floatingIPs[item.ID] = item
	return nil
}

func (s *memStore) GetFloatingIP(_ context.Context, id string) (networkkit.FloatingIP, error) {
	if s.getFipErr != nil {
		return networkkit.FloatingIP{}, s.getFipErr
	}
	item, ok := s.floatingIPs[id]
	if !ok {
		return networkkit.FloatingIP{}, ports.ErrFloatingIPRecordNotFound
	}
	return item, nil
}

func (s *memStore) ListFloatingIPs(_ context.Context, projectID string) ([]networkkit.FloatingIP, error) {
	if s.listFips != nil {
		return nil, s.listFips
	}
	items := make([]networkkit.FloatingIP, 0)
	for _, item := range s.floatingIPs {
		if projectID == "" || item.ProjectID == projectID {
			items = append(items, item)
		}
	}
	return items, nil
}

func (s *memStore) DeleteFloatingIP(_ context.Context, id string) error {
	if s.deleteFip != nil {
		return s.deleteFip
	}
	delete(s.floatingIPs, id)
	return nil
}

type testDriver struct {
	calls []string

	createSwitchErr error
	deleteSwitchErr error
	createSubnetErr error
	createPortErr   error
	deletePortErr   error
	portUpErr       error
	portUp          bool

	applyGroupsErr         error
	deleteGroupBindingsErr error

	createRouterErr error
	deleteRouterErr error
	addIfaceErr     error
	removeIfaceErr  error
	createFipErr    error
	deleteFipErr    error

	dhcpUUID string
}

func (d *testDriver) record(call string) {
	d.calls = append(d.calls, call)
}

func (d *testDriver) CreateLogicalSwitch(networkkit.Network) error {
	d.record("create-switch")
	return d.createSwitchErr
}

func (d *testDriver) DeleteLogicalSwitch(networkkit.Network) error {
	d.record("delete-switch")
	return d.deleteSwitchErr
}

func (d *testDriver) CreateSubnet(networkkit.Network, networkkit.Subnet) (string, error) {
	d.record("create-subnet")
	return d.dhcpUUID, d.createSubnetErr
}

func (d *testDriver) CreateLogicalSwitchPort(networkkit.Network, networkkit.Subnet, networkkit.Port) error {
	d.record("create-port")
	return d.createPortErr
}

func (d *testDriver) DeleteLogicalSwitchPort(string) error {
	d.record("delete-port")
	return d.deletePortErr
}

func (d *testDriver) GetLogicalSwitchPortUp(string) (bool, error) {
	d.record("port-up")
	return d.portUp, d.portUpErr
}

func (d *testDriver) ApplySecurityGroups(networkkit.Network, networkkit.Port, []networkkit.SecurityGroupRule) error {
	d.record("apply-groups")
	return d.applyGroupsErr
}

func (d *testDriver) DeleteSecurityGroupBindings(string) error {
	d.record("delete-group-bindings")
	return d.deleteGroupBindingsErr
}

func (d *testDriver) CreateRouter(networkkit.Router) error {
	d.record("create-router")
	return d.createRouterErr
}

func (d *testDriver) DeleteRouter(networkkit.Router) error {
	d.record("delete-router")
	return d.deleteRouterErr
}

func (d *testDriver) AddRouterInterface(networkkit.Router, networkkit.Subnet, networkkit.Port) error {
	d.record("add-interface")
	return d.addIfaceErr
}

func (d *testDriver) RemoveRouterInterface(networkkit.Router, networkkit.RouterInterface) error {
	d.record("remove-interface")
	return d.removeIfaceErr
}

func (d *testDriver) CreateFloatingIP(networkkit.Router, networkkit.FloatingIP, networkkit.Port) error {
	d.record("create-floating-ip")
	return d.createFipErr
}

func (d *testDriver) DeleteFloatingIP(networkkit.Router, networkkit.FloatingIP) error {
	d.record("delete-floating-ip")
	return d.deleteFipErr
}

type testPublisher struct {
	resources []events.ResourceEvent
	err       error
}

func (p *testPublisher) PublishTask(context.Context, events.TaskEvent) error { return nil }

func (p *testPublisher) PublishResource(_ context.Context, event events.ResourceEvent) error {
	if p.err != nil {
		return p.err
	}
	p.resources = append(p.resources, event)
	return nil
}

func backendUnavailable() error {
	return errors.Join(errors.New("ovn down"), ports.ErrBackendUnavailable)
}

func networkOnly(store ports.NetworkStore) ports.NetworkStore {
	return struct{ ports.NetworkStore }{store}
}
