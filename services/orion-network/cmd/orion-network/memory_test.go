package main

import (
	"context"
	"errors"
	"testing"

	networkkit "github.com/horizon/orion/libs/go/kit/network"
	"github.com/horizon/orion/services/orion-network/internal/ports"
)

func newMemoryTestStore() *memoryNetworkStore {
	return newMemoryNetworkStore().(*memoryNetworkStore)
}

func TestMemoryStoreNetworks(t *testing.T) {
	ctx := context.Background()
	store := newMemoryTestStore()

	if items, err := store.ListNetworks(ctx); err != nil || len(items) != 0 {
		t.Fatalf("expected empty store, got %+v %v", items, err)
	}
	if _, err := store.GetNetwork(ctx, "missing"); !errors.Is(err, ports.ErrNetworkRecordNotFound) {
		t.Fatalf("expected ErrNetworkRecordNotFound, got %v", err)
	}

	item := networkkit.Network{ID: "net_1", ProjectID: "p1", Name: "private", Status: "active"}
	if err := store.SaveNetwork(ctx, item); err != nil {
		t.Fatalf("save network: %v", err)
	}
	got, err := store.GetNetwork(ctx, "net_1")
	if err != nil || got.Name != "private" || got.ProjectID != "p1" {
		t.Fatalf("get network: %v %+v", err, got)
	}
	if items, err := store.ListNetworks(ctx); err != nil || len(items) != 1 {
		t.Fatalf("list networks: %v %+v", err, items)
	}

	item.Name = "renamed"
	if err := store.SaveNetwork(ctx, item); err != nil {
		t.Fatalf("update network: %v", err)
	}
	got, err = store.GetNetwork(ctx, "net_1")
	if err != nil || got.Name != "renamed" {
		t.Fatalf("get updated network: %v %+v", err, got)
	}

	if err := store.DeleteNetwork(ctx, "net_1"); err != nil {
		t.Fatalf("delete network: %v", err)
	}
	if _, err := store.GetNetwork(ctx, "net_1"); !errors.Is(err, ports.ErrNetworkRecordNotFound) {
		t.Fatalf("expected network removed, got %v", err)
	}
}

func TestMemoryStoreSubnets(t *testing.T) {
	ctx := context.Background()
	store := newMemoryTestStore()

	if _, err := store.GetSubnet(ctx, "missing"); !errors.Is(err, ports.ErrSubnetRecordNotFound) {
		t.Fatalf("expected ErrSubnetRecordNotFound, got %v", err)
	}
	if _, ok := store.FirstSubnetByNetwork(ctx, "net_1"); ok {
		t.Fatalf("expected no subnet for network")
	}

	first := networkkit.Subnet{ID: "sub_1", ProjectID: "p1", NetworkID: "net_1", CIDR: "10.0.0.0/24"}
	second := networkkit.Subnet{ID: "sub_2", ProjectID: "p2", NetworkID: "net_2", CIDR: "10.1.0.0/24"}
	for _, item := range []networkkit.Subnet{first, second} {
		if err := store.SaveSubnet(ctx, item); err != nil {
			t.Fatalf("save subnet %s: %v", item.ID, err)
		}
	}

	got, err := store.GetSubnet(ctx, "sub_1")
	if err != nil || got.CIDR != first.CIDR {
		t.Fatalf("get subnet: %v %+v", err, got)
	}
	if items, err := store.ListSubnets(ctx); err != nil || len(items) != 2 {
		t.Fatalf("list subnets: %v %+v", err, items)
	}
	found, ok := store.FirstSubnetByNetwork(ctx, "net_1")
	if !ok || found.ID != "sub_1" {
		t.Fatalf("expected subnet by network, got %+v %v", found, ok)
	}

	first.GatewayIP = "10.0.0.1"
	if err := store.SaveSubnet(ctx, first); err != nil {
		t.Fatalf("update subnet: %v", err)
	}
	got, err = store.GetSubnet(ctx, "sub_1")
	if err != nil || got.GatewayIP != "10.0.0.1" {
		t.Fatalf("get updated subnet: %v %+v", err, got)
	}
}

func TestMemoryStorePorts(t *testing.T) {
	ctx := context.Background()
	store := newMemoryTestStore()

	if _, err := store.GetPort(ctx, "missing"); !errors.Is(err, ports.ErrPortRecordNotFound) {
		t.Fatalf("expected ErrPortRecordNotFound, got %v", err)
	}
	used, err := store.UsedIPsBySubnet(ctx, "sub_1")
	if err != nil || len(used) != 0 {
		t.Fatalf("expected no used ips, got %+v %v", used, err)
	}

	item := networkkit.Port{
		ID: "port_1", ProjectID: "p1", NetworkID: "net_1", BindingHostID: "host-a",
		FixedIPs: []networkkit.FixedIP{
			{SubnetID: "sub_1", IPAddress: "10.0.0.2"},
			{SubnetID: "sub_2", IPAddress: "10.1.0.2"},
		},
	}
	if err := store.SavePort(ctx, item); err != nil {
		t.Fatalf("save port: %v", err)
	}
	got, err := store.GetPort(ctx, "port_1")
	if err != nil || len(got.FixedIPs) != 2 || got.BindingHostID != "host-a" {
		t.Fatalf("get port: %v %+v", err, got)
	}
	if items, err := store.ListPorts(ctx); err != nil || len(items) != 1 {
		t.Fatalf("list ports: %v %+v", err, items)
	}

	used, err = store.UsedIPsBySubnet(ctx, "sub_1")
	if err != nil || len(used) != 1 {
		t.Fatalf("expected one used ip, got %+v %v", used, err)
	}
	if _, ok := used["10.0.0.2"]; !ok {
		t.Fatalf("expected 10.0.0.2 in used ips, got %+v", used)
	}
	other, err := store.UsedIPsBySubnet(ctx, "sub_other")
	if err != nil || len(other) != 0 {
		t.Fatalf("expected no used ips for other subnet, got %+v %v", other, err)
	}

	item.Status = "active"
	if err := store.SavePort(ctx, item); err != nil {
		t.Fatalf("update port: %v", err)
	}
	got, err = store.GetPort(ctx, "port_1")
	if err != nil || got.Status != "active" {
		t.Fatalf("get updated port: %v %+v", err, got)
	}

	if err := store.DeletePort(ctx, "port_1"); err != nil {
		t.Fatalf("delete port: %v", err)
	}
	if _, err := store.GetPort(ctx, "port_1"); !errors.Is(err, ports.ErrPortRecordNotFound) {
		t.Fatalf("expected port removed, got %v", err)
	}
}

func TestMemoryStoreSecurityGroups(t *testing.T) {
	ctx := context.Background()
	store := newMemoryTestStore()

	if _, err := store.GetSecurityGroup(ctx, "missing"); !errors.Is(err, ports.ErrSecurityGroupRecordNotFound) {
		t.Fatalf("expected ErrSecurityGroupRecordNotFound, got %v", err)
	}
	if _, err := store.GetSecurityGroupRule(ctx, "missing"); !errors.Is(err, ports.ErrSecurityGroupRuleRecordNotFound) {
		t.Fatalf("expected ErrSecurityGroupRuleRecordNotFound, got %v", err)
	}

	groups := []networkkit.SecurityGroup{
		{ID: "sg_1", ProjectID: "p1", Name: "default", Description: "base"},
		{ID: "sg_2", ProjectID: "p2", Name: "other"},
	}
	for _, group := range groups {
		if err := store.SaveSecurityGroup(ctx, group); err != nil {
			t.Fatalf("save group: %v", err)
		}
	}
	got, err := store.GetSecurityGroup(ctx, "sg_1")
	if err != nil || got.Description != "base" {
		t.Fatalf("get group: %v %+v", err, got)
	}
	if items, err := store.ListSecurityGroups(ctx, "p1"); err != nil || len(items) != 1 || items[0].ID != "sg_1" {
		t.Fatalf("list project groups: %v %+v", err, items)
	}
	if items, err := store.ListSecurityGroups(ctx, ""); err != nil || len(items) != 2 {
		t.Fatalf("list all groups: %v %+v", err, items)
	}

	rule := networkkit.SecurityGroupRule{ID: "sgr_1", SecurityGroupID: "sg_1", Direction: "ingress", EtherType: "IPv4", PortMin: 22}
	if err := store.SaveSecurityGroupRule(ctx, rule); err != nil {
		t.Fatalf("save rule: %v", err)
	}
	gotRule, err := store.GetSecurityGroupRule(ctx, "sgr_1")
	if err != nil || gotRule.PortMin != 22 {
		t.Fatalf("get rule: %v %+v", err, gotRule)
	}
	if items, err := store.ListSecurityGroupRules(ctx, "sg_1"); err != nil || len(items) != 1 {
		t.Fatalf("list group rules: %v %+v", err, items)
	}
	if items, err := store.ListSecurityGroupRules(ctx, ""); err != nil || len(items) != 1 {
		t.Fatalf("list all rules: %v %+v", err, items)
	}
	if items, err := store.ListSecurityGroupRules(ctx, "sg_missing"); err != nil || len(items) != 0 {
		t.Fatalf("expected no rules for other group, got %+v %v", items, err)
	}

	if err := store.DeleteSecurityGroupRule(ctx, "sgr_1"); err != nil {
		t.Fatalf("delete rule: %v", err)
	}
	if items, err := store.ListSecurityGroupRules(ctx, "sg_1"); err != nil || len(items) != 0 {
		t.Fatalf("expected rules removed, got %+v %v", items, err)
	}
	if err := store.DeleteSecurityGroup(ctx, "sg_1"); err != nil {
		t.Fatalf("delete group: %v", err)
	}
	if _, err := store.GetSecurityGroup(ctx, "sg_1"); !errors.Is(err, ports.ErrSecurityGroupRecordNotFound) {
		t.Fatalf("expected group removed, got %v", err)
	}
}

func TestMemoryStoreRouters(t *testing.T) {
	ctx := context.Background()
	store := newMemoryTestStore()

	if _, err := store.GetRouter(ctx, "missing"); !errors.Is(err, ports.ErrRouterRecordNotFound) {
		t.Fatalf("expected ErrRouterRecordNotFound, got %v", err)
	}
	if _, err := store.GetRouterInterface(ctx, "missing"); !errors.Is(err, ports.ErrRouterInterfaceRecordNotFound) {
		t.Fatalf("expected ErrRouterInterfaceRecordNotFound, got %v", err)
	}
	if _, err := store.GetFloatingIP(ctx, "missing"); !errors.Is(err, ports.ErrFloatingIPRecordNotFound) {
		t.Fatalf("expected ErrFloatingIPRecordNotFound, got %v", err)
	}

	routers := []networkkit.Router{
		{ID: "r1", ProjectID: "p1", Name: "edge", EnableSNAT: true},
		{ID: "r2", ProjectID: "p2", Name: "other"},
	}
	for _, router := range routers {
		if err := store.SaveRouter(ctx, router); err != nil {
			t.Fatalf("save router: %v", err)
		}
	}
	got, err := store.GetRouter(ctx, "r1")
	if err != nil || !got.EnableSNAT {
		t.Fatalf("get router: %v %+v", err, got)
	}
	if items, err := store.ListRouters(ctx, "p1"); err != nil || len(items) != 1 || items[0].ID != "r1" {
		t.Fatalf("list project routers: %v %+v", err, items)
	}
	if items, err := store.ListRouters(ctx, ""); err != nil || len(items) != 2 {
		t.Fatalf("list all routers: %v %+v", err, items)
	}

	interfaces := []networkkit.RouterInterface{
		{ID: "i1", RouterID: "r1", SubnetID: "sub_1", PortID: "port_1"},
		{ID: "i2", RouterID: "r2", SubnetID: "sub_2", PortID: "port_2"},
	}
	for _, item := range interfaces {
		if err := store.SaveRouterInterface(ctx, item); err != nil {
			t.Fatalf("save interface: %v", err)
		}
	}
	gotInterface, err := store.GetRouterInterface(ctx, "i1")
	if err != nil || gotInterface.PortID != "port_1" {
		t.Fatalf("get interface: %v %+v", err, gotInterface)
	}
	if items, err := store.ListRouterInterfaces(ctx, "r1"); err != nil || len(items) != 1 || items[0].ID != "i1" {
		t.Fatalf("list router interfaces: %v %+v", err, items)
	}
	if items, err := store.ListRouterInterfaces(ctx, ""); err != nil || len(items) != 2 {
		t.Fatalf("list all interfaces: %v %+v", err, items)
	}

	floatingIPs := []networkkit.FloatingIP{
		{ID: "f1", ProjectID: "p1", FloatingNetworkID: "ext", FloatingIP: "203.0.113.10", RouterID: "r1"},
		{ID: "f2", ProjectID: "p2", FloatingNetworkID: "ext", FloatingIP: "203.0.113.11", RouterID: "r2"},
	}
	for _, item := range floatingIPs {
		if err := store.SaveFloatingIP(ctx, item); err != nil {
			t.Fatalf("save floating ip: %v", err)
		}
	}
	gotFloating, err := store.GetFloatingIP(ctx, "f1")
	if err != nil || gotFloating.FloatingIP != "203.0.113.10" {
		t.Fatalf("get floating ip: %v %+v", err, gotFloating)
	}
	if items, err := store.ListFloatingIPs(ctx, "p1"); err != nil || len(items) != 1 || items[0].ID != "f1" {
		t.Fatalf("list project floating ips: %v %+v", err, items)
	}
	if items, err := store.ListFloatingIPs(ctx, ""); err != nil || len(items) != 2 {
		t.Fatalf("list all floating ips: %v %+v", err, items)
	}

	if err := store.DeleteRouterInterface(ctx, "i1"); err != nil {
		t.Fatalf("delete interface: %v", err)
	}
	if err := store.DeleteFloatingIP(ctx, "f1"); err != nil {
		t.Fatalf("delete floating ip: %v", err)
	}
	if err := store.DeleteRouter(ctx, "r1"); err != nil {
		t.Fatalf("delete router: %v", err)
	}
	if _, err := store.GetRouter(ctx, "r1"); !errors.Is(err, ports.ErrRouterRecordNotFound) {
		t.Fatalf("expected router removed, got %v", err)
	}
	if _, err := store.GetRouterInterface(ctx, "i1"); !errors.Is(err, ports.ErrRouterInterfaceRecordNotFound) {
		t.Fatalf("expected interface removed, got %v", err)
	}
	if _, err := store.GetFloatingIP(ctx, "f1"); !errors.Is(err, ports.ErrFloatingIPRecordNotFound) {
		t.Fatalf("expected floating ip removed, got %v", err)
	}
}

func TestMemoryStoreOptionalInterfaces(t *testing.T) {
	store := newMemoryNetworkStore()
	if _, ok := store.(ports.SecurityGroupStore); !ok {
		t.Fatalf("expected security group store support")
	}
	if _, ok := store.(ports.RouterStore); !ok {
		t.Fatalf("expected router store support")
	}
	if _, ok := store.(ports.QuotaStore); ok {
		t.Fatalf("memory store must not enforce quotas")
	}
	if _, ok := store.(ports.FinalizerStore); ok {
		t.Fatalf("memory store must not persist finalizers")
	}
}
