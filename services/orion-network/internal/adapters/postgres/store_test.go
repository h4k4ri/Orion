package postgres

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	networkkit "github.com/horizon/orion/libs/go/kit/network"
	"github.com/horizon/orion/services/orion-network/internal/ports"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv("ORION_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ORION_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test database: %v", err)
	}
	t.Cleanup(pool.Close)
	store, err := New(ctx, pool)
	if err != nil {
		t.Fatalf("migrate test database: %v", err)
	}
	return store
}

func uniqueID(prefix string) string {
	return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
}

func TestStoreNetworkCRUD(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	id := uniqueID("net")
	now := time.Now().UTC().Truncate(time.Microsecond)
	item := networkkit.Network{ID: id, ProjectID: "p1", Name: "private", Status: "active", CreatedAt: now, UpdatedAt: now}

	if err := store.SaveNetwork(ctx, item); err != nil {
		t.Fatalf("save network: %v", err)
	}
	got, err := store.GetNetwork(ctx, id)
	if err != nil {
		t.Fatalf("get network: %v", err)
	}
	if got.Name != "private" || got.ProjectID != "p1" || !got.CreatedAt.Equal(now) {
		t.Fatalf("unexpected network: %+v", got)
	}

	item.Name = "renamed"
	item.UpdatedAt = now.Add(time.Second)
	if err := store.SaveNetwork(ctx, item); err != nil {
		t.Fatalf("update network: %v", err)
	}
	got, err = store.GetNetwork(ctx, id)
	if err != nil || got.Name != "renamed" {
		t.Fatalf("get updated network: %v %+v", err, got)
	}

	items, err := store.ListNetworks(ctx)
	if err != nil {
		t.Fatalf("list networks: %v", err)
	}
	found := false
	for _, entry := range items {
		if entry.ID == id {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected network %s in list", id)
	}

	if err := store.DeleteNetwork(ctx, id); err != nil {
		t.Fatalf("delete network: %v", err)
	}
	if _, err := store.GetNetwork(ctx, id); !errors.Is(err, ports.ErrNetworkRecordNotFound) {
		t.Fatalf("expected ErrNetworkRecordNotFound, got %v", err)
	}
}

func TestStoreSubnetCRUD(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	networkID := uniqueID("net")
	id := uniqueID("sub")
	now := time.Now().UTC()
	item := networkkit.Subnet{
		ID: id, ProjectID: "p1", NetworkID: networkID, Name: "sub", CIDR: "10.0.0.0/24",
		GatewayIP: "10.0.0.1", EnableDHCP: true, DHCPOptionsUUID: "dhcp-1", CreatedAt: now, UpdatedAt: now,
	}

	if err := store.SaveSubnet(ctx, item); err != nil {
		t.Fatalf("save subnet: %v", err)
	}
	got, err := store.GetSubnet(ctx, id)
	if err != nil {
		t.Fatalf("get subnet: %v", err)
	}
	if got.CIDR != item.CIDR || !got.EnableDHCP || got.DHCPOptionsUUID != "dhcp-1" || got.GatewayIP != "10.0.0.1" {
		t.Fatalf("unexpected subnet: %+v", got)
	}

	first, ok := store.FirstSubnetByNetwork(ctx, networkID)
	if !ok || first.ID != id {
		t.Fatalf("expected subnet by network, got %+v %v", first, ok)
	}
	if _, ok := store.FirstSubnetByNetwork(ctx, uniqueID("missing")); ok {
		t.Fatalf("expected no subnet for unknown network")
	}

	items, err := store.ListSubnets(ctx)
	if err != nil {
		t.Fatalf("list subnets: %v", err)
	}
	found := false
	for _, entry := range items {
		if entry.ID == id {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected subnet %s in list", id)
	}

	if _, err := store.GetSubnet(ctx, uniqueID("missing")); !errors.Is(err, ports.ErrSubnetRecordNotFound) {
		t.Fatalf("expected ErrSubnetRecordNotFound, got %v", err)
	}
}

func TestStorePortCRUD(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	id := uniqueID("port")
	subnetID := uniqueID("sub")
	now := time.Now().UTC()
	item := networkkit.Port{
		ID: id, ProjectID: "p1", NetworkID: "net_1", DeviceID: "vm-1", DeviceOwner: "compute:nova",
		BindingHostID: "host-a", BindingStatus: "ready", BindingDetail: "realized",
		MACAddress:       "fa:16:3e:00:00:01",
		FixedIPs:         []networkkit.FixedIP{{SubnetID: subnetID, IPAddress: "10.0.0.5"}},
		SecurityGroupIDs: []string{"sg_1"}, Status: "active", VIFType: "ovs", VNICType: "normal",
		CreatedAt: now, UpdatedAt: now,
	}

	if err := store.SavePort(ctx, item); err != nil {
		t.Fatalf("save port: %v", err)
	}
	got, err := store.GetPort(ctx, id)
	if err != nil {
		t.Fatalf("get port: %v", err)
	}
	if len(got.FixedIPs) != 1 || got.FixedIPs[0].IPAddress != "10.0.0.5" || got.FixedIPs[0].SubnetID != subnetID {
		t.Fatalf("unexpected fixed ips: %+v", got.FixedIPs)
	}
	if len(got.SecurityGroupIDs) != 1 || got.SecurityGroupIDs[0] != "sg_1" {
		t.Fatalf("unexpected security groups: %+v", got.SecurityGroupIDs)
	}
	if got.BindingStatus != "ready" || got.BindingDetail != "realized" || got.BindingHostID != "host-a" {
		t.Fatalf("unexpected binding: %+v", got)
	}

	used, err := store.UsedIPsBySubnet(ctx, subnetID)
	if err != nil {
		t.Fatalf("used ips: %v", err)
	}
	if _, ok := used["10.0.0.5"]; !ok {
		t.Fatalf("expected used ip, got %+v", used)
	}
	other, err := store.UsedIPsBySubnet(ctx, uniqueID("sub"))
	if err != nil || len(other) != 0 {
		t.Fatalf("expected no used ips, got %+v %v", other, err)
	}

	items, err := store.ListPorts(ctx)
	if err != nil {
		t.Fatalf("list ports: %v", err)
	}
	found := false
	for _, entry := range items {
		if entry.ID == id {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected port %s in list", id)
	}

	item.Status = "down"
	item.BindingStatus = ""
	if err := store.SavePort(ctx, item); err != nil {
		t.Fatalf("update port: %v", err)
	}
	got, err = store.GetPort(ctx, id)
	if err != nil || got.Status != "down" || got.BindingStatus != "" {
		t.Fatalf("get updated port: %v %+v", err, got)
	}

	if err := store.DeletePort(ctx, id); err != nil {
		t.Fatalf("delete port: %v", err)
	}
	if _, err := store.GetPort(ctx, id); !errors.Is(err, ports.ErrPortRecordNotFound) {
		t.Fatalf("expected ErrPortRecordNotFound, got %v", err)
	}
}

type failingScanner struct{}

func (failingScanner) Scan(...any) error { return errors.New("scan failed") }

type staticScanner struct{ values []any }

func (s staticScanner) Scan(dest ...any) error {
	if len(dest) != len(s.values) {
		return fmt.Errorf("expected %d destinations, got %d", len(s.values), len(dest))
	}
	for index, value := range s.values {
		target, ok := dest[index].(*string)
		if ok {
			if text, isText := value.(string); isText {
				*target = text
				continue
			}
		}
	}
	return nil
}

func TestScanPortErrors(t *testing.T) {
	if _, err := scanPort(failingScanner{}); err == nil {
		t.Fatalf("expected scan error")
	}

	fixed, err := scanPort(staticScanner{values: []any{
		"port_1", "p1", "net_1", "", "", "", "", "", "fa:16:3e:00:00:01",
		[]byte("invalid"), []byte("invalid"), "down", "ovs", "normal", time.Now(), time.Now(),
	}})
	if err != nil {
		t.Fatalf("scan port with invalid json: %v", err)
	}
	if fixed.ID != "port_1" || len(fixed.FixedIPs) != 0 || len(fixed.SecurityGroupIDs) != 0 {
		t.Fatalf("unexpected port: %+v", fixed)
	}
}

func TestStoreQuota(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	projectID := uniqueID("project")

	if err := store.AllocateProjectQuota(ctx, projectID, 1, 2); err != nil {
		t.Fatalf("allocate quota: %v", err)
	}
	if err := store.AllocateProjectQuota(ctx, projectID, 1, 2); err != nil {
		t.Fatalf("allocate quota again: %v", err)
	}
	if err := store.AllocateProjectQuota(ctx, projectID, 1000, 0); !errors.Is(err, ports.ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded, got %v", err)
	}
	if err := store.ReleaseProjectQuota(ctx, projectID, 5, 5); err != nil {
		t.Fatalf("release quota: %v", err)
	}
	if err := store.ReleaseProjectQuota(ctx, uniqueID("project"), 1, 1); err != nil {
		t.Fatalf("release missing quota: %v", err)
	}
}

func TestStoreFinalizers(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	resourceID := uniqueID("res")

	if err := store.EnsureFinalizers(ctx, "network", resourceID, []string{"quota.release", "backend.delete"}); err != nil {
		t.Fatalf("ensure finalizers: %v", err)
	}
	if err := store.EnsureFinalizers(ctx, "network", resourceID, []string{"quota.release"}); err != nil {
		t.Fatalf("ensure finalizers again: %v", err)
	}
	items, err := store.ListFinalizers(ctx, "network", resourceID)
	if err != nil {
		t.Fatalf("list finalizers: %v", err)
	}
	if len(items) != 2 || items[0] != "backend.delete" || items[1] != "quota.release" {
		t.Fatalf("unexpected finalizers: %+v", items)
	}

	if err := store.RemoveFinalizer(ctx, "network", resourceID, "backend.delete"); err != nil {
		t.Fatalf("remove finalizer: %v", err)
	}
	items, err = store.ListFinalizers(ctx, "network", resourceID)
	if err != nil || len(items) != 1 || items[0] != "quota.release" {
		t.Fatalf("unexpected finalizers after removal: %+v %v", items, err)
	}
}

func TestStoreSecurityGroups(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	groupID := uniqueID("sg")
	now := time.Now().UTC()
	group := networkkit.SecurityGroup{ID: groupID, ProjectID: uniqueID("project"), Name: "default", Description: "base", CreatedAt: now, UpdatedAt: now}

	if err := store.SaveSecurityGroup(ctx, group); err != nil {
		t.Fatalf("save group: %v", err)
	}
	got, err := store.GetSecurityGroup(ctx, groupID)
	if err != nil {
		t.Fatalf("get group: %v", err)
	}
	if got.ProjectID != group.ProjectID || got.Description != "base" {
		t.Fatalf("unexpected group: %+v", got)
	}

	groups, err := store.ListSecurityGroups(ctx, group.ProjectID)
	if err != nil || len(groups) != 1 || groups[0].ID != groupID {
		t.Fatalf("list groups: %v %+v", err, groups)
	}
	all, err := store.ListSecurityGroups(ctx, "")
	if err != nil {
		t.Fatalf("list all groups: %v", err)
	}
	found := false
	for _, entry := range all {
		if entry.ID == groupID {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected group in unfiltered list")
	}

	group.Name = "renamed"
	if err := store.SaveSecurityGroup(ctx, group); err != nil {
		t.Fatalf("update group: %v", err)
	}
	got, err = store.GetSecurityGroup(ctx, groupID)
	if err != nil || got.Name != "renamed" {
		t.Fatalf("get updated group: %v %+v", err, got)
	}

	ruleID := uniqueID("sgr")
	rule := networkkit.SecurityGroupRule{
		ID: ruleID, SecurityGroupID: groupID, Direction: "ingress", EtherType: "IPv4",
		Protocol: "tcp", PortMin: 22, PortMax: 22, RemoteCIDR: "10.0.0.0/24", Description: "ssh", CreatedAt: now,
	}
	if err := store.SaveSecurityGroupRule(ctx, rule); err != nil {
		t.Fatalf("save rule: %v", err)
	}
	gotRule, err := store.GetSecurityGroupRule(ctx, ruleID)
	if err != nil {
		t.Fatalf("get rule: %v", err)
	}
	if gotRule.PortMin != 22 || gotRule.RemoteCIDR != "10.0.0.0/24" || gotRule.Protocol != "tcp" {
		t.Fatalf("unexpected rule: %+v", gotRule)
	}

	rules, err := store.ListSecurityGroupRules(ctx, groupID)
	if err != nil || len(rules) != 1 || rules[0].ID != ruleID {
		t.Fatalf("list rules: %v %+v", err, rules)
	}
	allRules, err := store.ListSecurityGroupRules(ctx, "")
	if err != nil {
		t.Fatalf("list all rules: %v", err)
	}
	found = false
	for _, entry := range allRules {
		if entry.ID == ruleID {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected rule in unfiltered list")
	}

	rule.Description = "ssh updated"
	if err := store.SaveSecurityGroupRule(ctx, rule); err != nil {
		t.Fatalf("update rule: %v", err)
	}
	gotRule, err = store.GetSecurityGroupRule(ctx, ruleID)
	if err != nil || gotRule.Description != "ssh updated" {
		t.Fatalf("get updated rule: %v %+v", err, gotRule)
	}

	if _, err := store.GetSecurityGroup(ctx, uniqueID("missing")); !errors.Is(err, ports.ErrSecurityGroupRecordNotFound) {
		t.Fatalf("expected ErrSecurityGroupRecordNotFound, got %v", err)
	}
	if _, err := store.GetSecurityGroupRule(ctx, uniqueID("missing")); !errors.Is(err, ports.ErrSecurityGroupRuleRecordNotFound) {
		t.Fatalf("expected ErrSecurityGroupRuleRecordNotFound, got %v", err)
	}

	if err := store.DeleteSecurityGroupRule(ctx, ruleID); err != nil {
		t.Fatalf("delete rule: %v", err)
	}
	if err := store.DeleteSecurityGroup(ctx, groupID); err != nil {
		t.Fatalf("delete group: %v", err)
	}
	if _, err := store.GetSecurityGroup(ctx, groupID); !errors.Is(err, ports.ErrSecurityGroupRecordNotFound) {
		t.Fatalf("expected group removed, got %v", err)
	}
}

func TestStoreRouters(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	projectID := uniqueID("project")
	routerID := uniqueID("router")
	now := time.Now().UTC()
	router := networkkit.Router{
		ID: routerID, ProjectID: projectID, Name: "edge", ExternalNetworkID: "ext_net",
		EnableSNAT: true, SNATExternalIP: "203.0.113.10", Status: "active", CreatedAt: now, UpdatedAt: now,
	}

	if err := store.SaveRouter(ctx, router); err != nil {
		t.Fatalf("save router: %v", err)
	}
	got, err := store.GetRouter(ctx, routerID)
	if err != nil {
		t.Fatalf("get router: %v", err)
	}
	if !got.EnableSNAT || got.SNATExternalIP != "203.0.113.10" || got.ExternalNetworkID != "ext_net" {
		t.Fatalf("unexpected router: %+v", got)
	}

	routers, err := store.ListRouters(ctx, projectID)
	if err != nil || len(routers) != 1 || routers[0].ID != routerID {
		t.Fatalf("list routers: %v %+v", err, routers)
	}
	all, err := store.ListRouters(ctx, "")
	if err != nil {
		t.Fatalf("list all routers: %v", err)
	}
	found := false
	for _, entry := range all {
		if entry.ID == routerID {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected router in unfiltered list")
	}

	router.Name = "renamed"
	if err := store.SaveRouter(ctx, router); err != nil {
		t.Fatalf("update router: %v", err)
	}
	got, err = store.GetRouter(ctx, routerID)
	if err != nil || got.Name != "renamed" {
		t.Fatalf("get updated router: %v %+v", err, got)
	}

	interfaceID := uniqueID("rtrif")
	item := networkkit.RouterInterface{ID: interfaceID, RouterID: routerID, SubnetID: uniqueID("sub"), PortID: uniqueID("port"), CreatedAt: now}
	if err := store.SaveRouterInterface(ctx, item); err != nil {
		t.Fatalf("save router interface: %v", err)
	}
	gotInterface, err := store.GetRouterInterface(ctx, interfaceID)
	if err != nil {
		t.Fatalf("get router interface: %v", err)
	}
	if gotInterface.RouterID != routerID || gotInterface.PortID != item.PortID {
		t.Fatalf("unexpected router interface: %+v", gotInterface)
	}
	interfaces, err := store.ListRouterInterfaces(ctx, routerID)
	if err != nil || len(interfaces) != 1 || interfaces[0].ID != interfaceID {
		t.Fatalf("list router interfaces: %v %+v", err, interfaces)
	}
	allInterfaces, err := store.ListRouterInterfaces(ctx, "")
	if err != nil {
		t.Fatalf("list all router interfaces: %v", err)
	}
	found = false
	for _, entry := range allInterfaces {
		if entry.ID == interfaceID {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected router interface in unfiltered list")
	}

	item.SubnetID = uniqueID("sub2")
	if err := store.SaveRouterInterface(ctx, item); err != nil {
		t.Fatalf("update router interface: %v", err)
	}
	gotInterface, err = store.GetRouterInterface(ctx, interfaceID)
	if err != nil || gotInterface.SubnetID != item.SubnetID {
		t.Fatalf("get updated router interface: %v %+v", err, gotInterface)
	}

	floatingID := uniqueID("fip")
	floating := networkkit.FloatingIP{
		ID: floatingID, ProjectID: projectID, FloatingNetworkID: "ext_net", FloatingIP: "203.0.113.20",
		PortID: uniqueID("port"), FixedIP: "10.0.0.5", RouterID: routerID, Status: "active", CreatedAt: now, UpdatedAt: now,
	}
	if err := store.SaveFloatingIP(ctx, floating); err != nil {
		t.Fatalf("save floating ip: %v", err)
	}
	gotFloating, err := store.GetFloatingIP(ctx, floatingID)
	if err != nil {
		t.Fatalf("get floating ip: %v", err)
	}
	if gotFloating.FloatingIP != "203.0.113.20" || gotFloating.RouterID != routerID || gotFloating.FixedIP != "10.0.0.5" {
		t.Fatalf("unexpected floating ip: %+v", gotFloating)
	}
	floatingIPs, err := store.ListFloatingIPs(ctx, projectID)
	if err != nil || len(floatingIPs) != 1 || floatingIPs[0].ID != floatingID {
		t.Fatalf("list floating ips: %v %+v", err, floatingIPs)
	}
	allFloating, err := store.ListFloatingIPs(ctx, "")
	if err != nil {
		t.Fatalf("list all floating ips: %v", err)
	}
	found = false
	for _, entry := range allFloating {
		if entry.ID == floatingID {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected floating ip in unfiltered list")
	}

	floating.Status = "down"
	if err := store.SaveFloatingIP(ctx, floating); err != nil {
		t.Fatalf("update floating ip: %v", err)
	}
	gotFloating, err = store.GetFloatingIP(ctx, floatingID)
	if err != nil || gotFloating.Status != "down" {
		t.Fatalf("get updated floating ip: %v %+v", err, gotFloating)
	}

	if _, err := store.GetRouter(ctx, uniqueID("missing")); !errors.Is(err, ports.ErrRouterRecordNotFound) {
		t.Fatalf("expected ErrRouterRecordNotFound, got %v", err)
	}
	if _, err := store.GetRouterInterface(ctx, uniqueID("missing")); !errors.Is(err, ports.ErrRouterInterfaceRecordNotFound) {
		t.Fatalf("expected ErrRouterInterfaceRecordNotFound, got %v", err)
	}
	if _, err := store.GetFloatingIP(ctx, uniqueID("missing")); !errors.Is(err, ports.ErrFloatingIPRecordNotFound) {
		t.Fatalf("expected ErrFloatingIPRecordNotFound, got %v", err)
	}

	if err := store.DeleteFloatingIP(ctx, floatingID); err != nil {
		t.Fatalf("delete floating ip: %v", err)
	}
	if err := store.DeleteRouterInterface(ctx, interfaceID); err != nil {
		t.Fatalf("delete router interface: %v", err)
	}
	if err := store.DeleteRouter(ctx, routerID); err != nil {
		t.Fatalf("delete router: %v", err)
	}
	if _, err := store.GetRouter(ctx, routerID); !errors.Is(err, ports.ErrRouterRecordNotFound) {
		t.Fatalf("expected router removed, got %v", err)
	}
}

func TestStoreQueryHelper(t *testing.T) {
	store := &Store{schema: "orion_network"}
	if got := store.q("networks"); got != "orion_network.networks" {
		t.Fatalf("unexpected qualified table: %q", got)
	}
	if !strings.Contains(store.q("ports"), ".") {
		t.Fatalf("expected schema qualified name")
	}
}

func TestNewWithClosedPool(t *testing.T) {
	dsn := os.Getenv("ORION_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ORION_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test database: %v", err)
	}
	pool.Close()
	if _, err := New(ctx, pool); err == nil {
		t.Fatalf("expected migration failure on closed pool")
	}
}
