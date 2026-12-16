package application

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"

	networkkit "github.com/horizon/orion/libs/go/kit/network"
	"github.com/horizon/orion/services/orion-network/internal/ports"
)

func seedNetwork(store *memStore, id, projectID string) networkkit.Network {
	item := networkkit.Network{ID: id, ProjectID: projectID, Name: "net-" + id, Status: "active"}
	store.networks[id] = item
	return item
}

func seedSubnet(store *memStore, id, networkID, cidr, gateway string) networkkit.Subnet {
	item := networkkit.Subnet{ID: id, ProjectID: "p1", NetworkID: networkID, Name: "sub-" + id, CIDR: cidr, GatewayIP: gateway}
	store.subnets[id] = item
	return item
}

func newTestService() (*memStore, *testDriver, *testPublisher, *Service) {
	store := newMemStore()
	driver := &testDriver{portUp: false}
	publisher := &testPublisher{}
	return store, driver, publisher, NewService(store, driver, publisher)
}

func TestNetworkLifecycle(t *testing.T) {
	ctx := context.Background()
	store, driver, publisher, service := newTestService()

	created, err := service.CreateNetwork(ctx, networkkit.CreateNetworkRequest{ProjectID: "p1", Name: "private"})
	if err != nil {
		t.Fatalf("create network: %v", err)
	}
	if !strings.HasPrefix(created.ID, "net_") || created.Status != "active" {
		t.Fatalf("unexpected created network: %+v", created)
	}
	if len(store.allocations) != 1 || len(publisher.resources) != 1 || publisher.resources[0].EventType != "network.created" {
		t.Fatalf("expected quota allocation and created event, got %+v %+v", store.allocations, publisher.resources)
	}

	fetched, err := service.GetNetwork(ctx, created.ID)
	if err != nil || fetched.ID != created.ID {
		t.Fatalf("get network: %v %+v", err, fetched)
	}
	if items := service.ListNetworks(ctx); len(items) != 1 {
		t.Fatalf("expected one network, got %d", len(items))
	}

	if err := service.DeleteNetwork(ctx, created.ID); err != nil {
		t.Fatalf("delete network: %v", err)
	}
	if len(store.networks) != 0 {
		t.Fatalf("expected network removed from store")
	}
	if len(store.releases) != 1 || store.releases[0][1] != 1 {
		t.Fatalf("expected quota release of one network, got %+v", store.releases)
	}
	if len(publisher.resources) != 2 || publisher.resources[1].EventType != "network.deleted" {
		t.Fatalf("expected deleted event, got %+v", publisher.resources)
	}
	if driver.calls[0] != "create-switch" || driver.calls[len(driver.calls)-1] != "delete-switch" {
		t.Fatalf("unexpected driver calls: %v", driver.calls)
	}

	if _, err := service.GetNetwork(ctx, "missing"); !errors.Is(err, ErrNetworkNotFound) {
		t.Fatalf("expected ErrNetworkNotFound, got %v", err)
	}
	if err := service.DeleteNetwork(ctx, "missing"); !errors.Is(err, ErrNetworkNotFound) {
		t.Fatalf("expected ErrNetworkNotFound on delete, got %v", err)
	}
}

func TestCreateNetworkErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("quota allocation failure", func(t *testing.T) {
		store, driver, _, service := newTestService()
		store.quotaAllocErr = ErrQuotaExceeded
		if _, err := service.CreateNetwork(ctx, networkkit.CreateNetworkRequest{ProjectID: "p1"}); !errors.Is(err, ErrQuotaExceeded) {
			t.Fatalf("expected quota error, got %v", err)
		}
		if len(driver.calls) != 0 {
			t.Fatalf("driver must not be called, got %v", driver.calls)
		}
	})

	t.Run("driver backend unavailable releases quota", func(t *testing.T) {
		store, driver, _, service := newTestService()
		driver.createSwitchErr = ports.ErrBackendUnavailable
		if _, err := service.CreateNetwork(ctx, networkkit.CreateNetworkRequest{ProjectID: "p1"}); !errors.Is(err, ErrBackendUnavailable) {
			t.Fatalf("expected ErrBackendUnavailable, got %v", err)
		}
		if len(store.releases) != 1 {
			t.Fatalf("expected quota release, got %+v", store.releases)
		}
	})

	t.Run("driver generic error", func(t *testing.T) {
		store, driver, _, service := newTestService()
		want := errors.New("switch creation failed")
		driver.createSwitchErr = want
		if _, err := service.CreateNetwork(ctx, networkkit.CreateNetworkRequest{ProjectID: "p1"}); !errors.Is(err, want) {
			t.Fatalf("expected driver error, got %v", err)
		}
		if len(store.releases) != 1 {
			t.Fatalf("expected quota release, got %+v", store.releases)
		}
	})

	t.Run("store failure releases quota", func(t *testing.T) {
		store, _, _, service := newTestService()
		want := errors.New("insert failed")
		store.saveNetworkErr = want
		if _, err := service.CreateNetwork(ctx, networkkit.CreateNetworkRequest{ProjectID: "p1"}); !errors.Is(err, want) {
			t.Fatalf("expected store error, got %v", err)
		}
		if len(store.releases) != 1 {
			t.Fatalf("expected quota release, got %+v", store.releases)
		}
	})

	t.Run("store without quota support", func(t *testing.T) {
		store, _, _, _ := newTestService()
		service := NewService(networkOnly(store), &testDriver{}, nil)
		if _, err := service.CreateNetwork(ctx, networkkit.CreateNetworkRequest{ProjectID: "p1"}); err != nil {
			t.Fatalf("create network without quota: %v", err)
		}
		if len(store.allocations) != 0 {
			t.Fatalf("quota must not be allocated, got %+v", store.allocations)
		}
	})

	t.Run("get network store error", func(t *testing.T) {
		store, _, _, service := newTestService()
		want := errors.New("query failed")
		store.getNetworkErr = want
		if _, err := service.GetNetwork(ctx, "any"); !errors.Is(err, want) {
			t.Fatalf("expected store error, got %v", err)
		}
	})
}

func TestDeleteNetworkRejectionsAndFailures(t *testing.T) {
	ctx := context.Background()

	t.Run("network with subnet", func(t *testing.T) {
		store, _, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		seedSubnet(store, "sub_1", "net_1", "10.0.0.0/24", "10.0.0.1")
		if err := service.DeleteNetwork(ctx, "net_1"); !errors.Is(err, ErrNetworkInUse) {
			t.Fatalf("expected ErrNetworkInUse, got %v", err)
		}
	})

	t.Run("network with port", func(t *testing.T) {
		store, _, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		store.ports["port_1"] = networkkit.Port{ID: "port_1", NetworkID: "net_1"}
		if err := service.DeleteNetwork(ctx, "net_1"); !errors.Is(err, ErrNetworkInUse) {
			t.Fatalf("expected ErrNetworkInUse, got %v", err)
		}
	})

	t.Run("driver backend unavailable", func(t *testing.T) {
		store, driver, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		driver.deleteSwitchErr = ports.ErrBackendUnavailable
		if err := service.DeleteNetwork(ctx, "net_1"); !errors.Is(err, ErrBackendUnavailable) {
			t.Fatalf("expected ErrBackendUnavailable, got %v", err)
		}
	})

	t.Run("driver generic error", func(t *testing.T) {
		store, driver, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		want := errors.New("ovsdb timeout")
		driver.deleteSwitchErr = want
		if err := service.DeleteNetwork(ctx, "net_1"); !errors.Is(err, want) {
			t.Fatalf("expected driver error, got %v", err)
		}
	})

	t.Run("finalizer registration failure", func(t *testing.T) {
		store, _, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		want := errors.New("finalizer insert failed")
		store.ensureFinalizersErr = want
		if err := service.DeleteNetwork(ctx, "net_1"); !errors.Is(err, want) {
			t.Fatalf("expected finalizer error, got %v", err)
		}
	})

	t.Run("finalizer removal failure", func(t *testing.T) {
		store, _, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		want := errors.New("finalizer delete failed")
		store.removeFinalizerErr = want
		if err := service.DeleteNetwork(ctx, "net_1"); !errors.Is(err, want) {
			t.Fatalf("expected finalizer error, got %v", err)
		}
	})

	t.Run("quota release failure", func(t *testing.T) {
		store, _, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		want := errors.New("quota update failed")
		store.quotaReleaseErr = want
		if err := service.DeleteNetwork(ctx, "net_1"); !errors.Is(err, want) {
			t.Fatalf("expected quota error, got %v", err)
		}
	})

	t.Run("remaining finalizers", func(t *testing.T) {
		store, _, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		store.finalizers[finalizerKey("network", "net_1")] = map[string]struct{}{"manual.hold": {}}
		err := service.DeleteNetwork(ctx, "net_1")
		if err == nil || !strings.Contains(err.Error(), "still has finalizers") {
			t.Fatalf("expected remaining finalizers error, got %v", err)
		}
	})

	t.Run("list finalizers failure", func(t *testing.T) {
		store, _, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		want := errors.New("list finalizers failed")
		store.listFinalizersErr = want
		if err := service.DeleteNetwork(ctx, "net_1"); !errors.Is(err, want) {
			t.Fatalf("expected list finalizers error, got %v", err)
		}
	})

	t.Run("store delete failure", func(t *testing.T) {
		store, _, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		want := errors.New("delete failed")
		store.deleteNetwork = want
		if err := service.DeleteNetwork(ctx, "net_1"); !errors.Is(err, want) {
			t.Fatalf("expected store error, got %v", err)
		}
	})

	t.Run("network without finalizer support", func(t *testing.T) {
		store, _, _, _ := newTestService()
		seedNetwork(store, "net_1", "p1")
		service := NewService(networkOnly(store), &testDriver{}, nil)
		if err := service.DeleteNetwork(ctx, "net_1"); err != nil {
			t.Fatalf("delete network without finalizers: %v", err)
		}
	})
}

func TestSubnetLifecycle(t *testing.T) {
	ctx := context.Background()
	store, driver, publisher, service := newTestService()
	seedNetwork(store, "net_1", "p1")
	driver.dhcpUUID = "dhcp-1"

	created, err := service.CreateSubnet(ctx, networkkit.CreateSubnetRequest{ProjectID: "p1", NetworkID: "net_1", Name: "sub", CIDR: "10.0.0.0/24", EnableDHCP: true})
	if err != nil {
		t.Fatalf("create subnet: %v", err)
	}
	if created.GatewayIP != "10.0.0.1" || created.DHCPOptionsUUID != "dhcp-1" || !created.EnableDHCP {
		t.Fatalf("unexpected subnet: %+v", created)
	}
	if len(publisher.resources) != 1 || publisher.resources[0].EventType != "subnet.created" {
		t.Fatalf("expected subnet event, got %+v", publisher.resources)
	}
	if items := service.ListSubnets(ctx); len(items) != 1 {
		t.Fatalf("expected one subnet, got %d", len(items))
	}
	fetched, err := service.GetSubnet(ctx, created.ID)
	if err != nil || fetched.ID != created.ID {
		t.Fatalf("get subnet: %v %+v", err, fetched)
	}

	explicit, err := service.CreateSubnet(ctx, networkkit.CreateSubnetRequest{ProjectID: "p1", NetworkID: "net_1", CIDR: "10.1.0.0/24", GatewayIP: "10.1.0.254"})
	if err != nil || explicit.GatewayIP != "10.1.0.254" {
		t.Fatalf("create subnet with explicit gateway: %v %+v", err, explicit)
	}
}

func TestSubnetErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("network not found", func(t *testing.T) {
		store, _, _, service := newTestService()
		if _, err := service.CreateSubnet(ctx, networkkit.CreateSubnetRequest{NetworkID: "net_missing", CIDR: "10.0.0.0/24"}); !errors.Is(err, ErrNetworkNotFound) {
			t.Fatalf("expected ErrNetworkNotFound, got %v", err)
		}
		seedNetwork(store, "net_1", "p1")
		store.getNetworkErr = errors.New("db down")
		if _, err := service.CreateSubnet(ctx, networkkit.CreateSubnetRequest{NetworkID: "net_1", CIDR: "10.0.0.0/24"}); err == nil {
			t.Fatalf("expected store error")
		}
	})

	t.Run("invalid cidr", func(t *testing.T) {
		store, _, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		if _, err := service.CreateSubnet(ctx, networkkit.CreateSubnetRequest{NetworkID: "net_1", CIDR: "not-a-cidr"}); !errors.Is(err, ErrInvalidCIDR) {
			t.Fatalf("expected ErrInvalidCIDR, got %v", err)
		}
		if _, err := service.CreateSubnet(ctx, networkkit.CreateSubnetRequest{NetworkID: "net_1", CIDR: "2001:db8::/64"}); !errors.Is(err, ErrInvalidCIDR) {
			t.Fatalf("expected ErrInvalidCIDR for ipv6, got %v", err)
		}
	})

	t.Run("driver errors", func(t *testing.T) {
		store, driver, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		driver.createSubnetErr = ports.ErrBackendUnavailable
		if _, err := service.CreateSubnet(ctx, networkkit.CreateSubnetRequest{NetworkID: "net_1", CIDR: "10.0.0.0/24"}); !errors.Is(err, ErrBackendUnavailable) {
			t.Fatalf("expected ErrBackendUnavailable, got %v", err)
		}
		want := errors.New("dhcp failed")
		driver.createSubnetErr = want
		if _, err := service.CreateSubnet(ctx, networkkit.CreateSubnetRequest{NetworkID: "net_1", CIDR: "10.0.0.0/24"}); !errors.Is(err, want) {
			t.Fatalf("expected driver error, got %v", err)
		}
	})

	t.Run("store save error", func(t *testing.T) {
		store, _, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		want := errors.New("insert failed")
		store.saveSubnetErr = want
		if _, err := service.CreateSubnet(ctx, networkkit.CreateSubnetRequest{NetworkID: "net_1", CIDR: "10.0.0.0/24"}); !errors.Is(err, want) {
			t.Fatalf("expected store error, got %v", err)
		}
	})

	t.Run("get subnet", func(t *testing.T) {
		store, _, _, service := newTestService()
		if _, err := service.GetSubnet(ctx, "missing"); !errors.Is(err, ErrSubnetNotFound) {
			t.Fatalf("expected ErrSubnetNotFound, got %v", err)
		}
		store.getSubnetErr = errors.New("db down")
		if _, err := service.GetSubnet(ctx, "any"); err == nil {
			t.Fatalf("expected store error")
		}
	})
}

func TestPortLifecycle(t *testing.T) {
	ctx := context.Background()
	store, driver, publisher, service := newTestService()
	seedNetwork(store, "net_1", "p1")
	seedSubnet(store, "sub_1", "net_1", "10.0.0.0/24", "10.0.0.1")

	created, err := service.CreatePort(ctx, networkkit.CreatePortRequest{ProjectID: "p1", NetworkID: "net_1"})
	if err != nil {
		t.Fatalf("create port: %v", err)
	}
	if len(created.FixedIPs) != 1 || created.FixedIPs[0].IPAddress != "10.0.0.2" {
		t.Fatalf("unexpected fixed ips: %+v", created.FixedIPs)
	}
	if !strings.HasPrefix(created.MACAddress, "fa:16:3e:") || created.Status != "down" {
		t.Fatalf("unexpected port: %+v", created)
	}
	if created.VIFType != "ovs" || created.VNICType != "normal" {
		t.Fatalf("unexpected vif/vnic: %+v", created)
	}
	if len(store.allocations) != 1 || store.allocations[0][2] != 1 {
		t.Fatalf("expected port quota allocation, got %+v", store.allocations)
	}
	if len(publisher.resources) != 1 || publisher.resources[0].EventType != "port.created" {
		t.Fatalf("expected port event, got %+v", publisher.resources)
	}

	next, err := service.CreatePort(ctx, networkkit.CreatePortRequest{ProjectID: "p1", NetworkID: "net_1"})
	if err != nil {
		t.Fatalf("create second port: %v", err)
	}
	if next.FixedIPs[0].IPAddress != "10.0.0.3" {
		t.Fatalf("expected next free ip, got %q", next.FixedIPs[0].IPAddress)
	}

	if items := service.ListPorts(ctx, ""); len(items) != 2 {
		t.Fatalf("expected two ports, got %d", len(items))
	}
	if items := service.ListPorts(ctx, "host-a"); len(items) != 0 {
		t.Fatalf("expected no ports for host-a, got %d", len(items))
	}

	driver.portUp = true
	up, err := service.GetPort(ctx, created.ID)
	if err != nil {
		t.Fatalf("get port: %v", err)
	}
	if up.Status != "active" {
		t.Fatalf("expected active port, got %q", up.Status)
	}

	if err := service.DeletePort(ctx, created.ID); err != nil {
		t.Fatalf("delete port: %v", err)
	}
	if len(store.ports) != 1 {
		t.Fatalf("expected one port left, got %d", len(store.ports))
	}
	if store.releasedPorts != 1 {
		t.Fatalf("expected one released port quota, got %d", store.releasedPorts)
	}
	if !containsString(driver.calls, "delete-port") {
		t.Fatalf("expected delete-port call, got %v", driver.calls)
	}
}

func TestCreatePortWithBindingAndSecurityGroups(t *testing.T) {
	ctx := context.Background()
	store, driver, publisher, service := newTestService()
	seedNetwork(store, "net_1", "p1")
	seedSubnet(store, "sub_1", "net_1", "10.0.0.0/24", "10.0.0.1")
	store.groups["sg_1"] = networkkit.SecurityGroup{ID: "sg_1", ProjectID: "p1"}
	store.rules["sgr_1"] = networkkit.SecurityGroupRule{ID: "sgr_1", SecurityGroupID: "sg_1", Direction: "ingress"}

	created, err := service.CreatePort(ctx, networkkit.CreatePortRequest{
		ProjectID:        "p1",
		NetworkID:        "net_1",
		BindingHostID:    "host-a",
		DeviceID:         "vm-1",
		DeviceOwner:      "compute:nova",
		SecurityGroupIDs: []string{"sg_1"},
	})
	if err != nil {
		t.Fatalf("create port: %v", err)
	}
	if created.Status != "binding" || created.BindingStatus != "pending" || created.BindingDetail == "" {
		t.Fatalf("unexpected binding state: %+v", created)
	}
	if !containsString(driver.calls, "apply-groups") {
		t.Fatalf("expected security groups applied, got %v", driver.calls)
	}
	if len(publisher.resources) != 1 {
		t.Fatalf("expected one event, got %+v", publisher.resources)
	}
}

func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func TestCreatePortErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("network errors", func(t *testing.T) {
		store, _, _, service := newTestService()
		if _, err := service.CreatePort(ctx, networkkit.CreatePortRequest{NetworkID: "missing"}); !errors.Is(err, ErrNetworkNotFound) {
			t.Fatalf("expected ErrNetworkNotFound, got %v", err)
		}
		seedNetwork(store, "net_1", "p1")
		store.getNetworkErr = errors.New("db down")
		if _, err := service.CreatePort(ctx, networkkit.CreatePortRequest{NetworkID: "net_1"}); err == nil {
			t.Fatalf("expected store error")
		}
	})

	t.Run("security group validation", func(t *testing.T) {
		store, _, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		seedSubnet(store, "sub_1", "net_1", "10.0.0.0/24", "10.0.0.1")
		if _, err := service.CreatePort(ctx, networkkit.CreatePortRequest{ProjectID: "p1", NetworkID: "net_1", SecurityGroupIDs: []string{"missing"}}); !errors.Is(err, ErrSecurityGroupNotFound) {
			t.Fatalf("expected ErrSecurityGroupNotFound, got %v", err)
		}
		store.groups["sg_other"] = networkkit.SecurityGroup{ID: "sg_other", ProjectID: "p2"}
		if _, err := service.CreatePort(ctx, networkkit.CreatePortRequest{ProjectID: "p1", NetworkID: "net_1", SecurityGroupIDs: []string{"sg_other"}}); !errors.Is(err, ErrSecurityGroupNotFound) {
			t.Fatalf("expected ErrSecurityGroupNotFound for other project, got %v", err)
		}
		store.getGroupErr = errors.New("db down")
		if _, err := service.CreatePort(ctx, networkkit.CreatePortRequest{ProjectID: "p1", NetworkID: "net_1", SecurityGroupIDs: []string{"missing"}}); !errors.Is(err, ErrSecurityGroupNotFound) {
			t.Fatalf("expected ErrSecurityGroupNotFound on store error, got %v", err)
		}
	})

	t.Run("no subnet", func(t *testing.T) {
		store, _, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		if _, err := service.CreatePort(ctx, networkkit.CreatePortRequest{ProjectID: "p1", NetworkID: "net_1"}); !errors.Is(err, ErrNoSubnetOnNet) {
			t.Fatalf("expected ErrNoSubnetOnNet, got %v", err)
		}
	})

	t.Run("quota allocation", func(t *testing.T) {
		store, _, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		seedSubnet(store, "sub_1", "net_1", "10.0.0.0/24", "10.0.0.1")
		store.quotaAllocErr = ErrQuotaExceeded
		if _, err := service.CreatePort(ctx, networkkit.CreatePortRequest{ProjectID: "p1", NetworkID: "net_1"}); !errors.Is(err, ErrQuotaExceeded) {
			t.Fatalf("expected quota error, got %v", err)
		}
	})

	t.Run("ip allocation failures", func(t *testing.T) {
		store, _, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		seedSubnet(store, "sub_1", "net_1", "10.0.0.0/30", "10.0.0.1")
		store.ports["used_1"] = networkkit.Port{ID: "used_1", FixedIPs: []networkkit.FixedIP{{SubnetID: "sub_1", IPAddress: "10.0.0.1"}}}
		store.ports["used_2"] = networkkit.Port{ID: "used_2", FixedIPs: []networkkit.FixedIP{{SubnetID: "sub_1", IPAddress: "10.0.0.2"}}}
		if _, err := service.CreatePort(ctx, networkkit.CreatePortRequest{ProjectID: "p1", NetworkID: "net_1"}); err == nil || !strings.Contains(err.Error(), "no available IPs") {
			t.Fatalf("expected ip exhaustion, got %v", err)
		}
		store.usedIPsErr = errors.New("lookup failed")
		if _, err := service.CreatePort(ctx, networkkit.CreatePortRequest{ProjectID: "p1", NetworkID: "net_1"}); err == nil {
			t.Fatalf("expected used ip error")
		}
		store.usedIPsErr = nil
		store.listFips = errors.New("floating lookup failed")
		if _, err := service.CreatePort(ctx, networkkit.CreatePortRequest{ProjectID: "p1", NetworkID: "net_1"}); err == nil {
			t.Fatalf("expected floating ip lookup error")
		}
	})

	t.Run("driver and store failures", func(t *testing.T) {
		store, driver, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		seedSubnet(store, "sub_1", "net_1", "10.0.0.0/24", "10.0.0.1")
		driver.createPortErr = ports.ErrBackendUnavailable
		if _, err := service.CreatePort(ctx, networkkit.CreatePortRequest{ProjectID: "p1", NetworkID: "net_1"}); !errors.Is(err, ErrBackendUnavailable) {
			t.Fatalf("expected ErrBackendUnavailable, got %v", err)
		}
		want := errors.New("lsp create failed")
		driver.createPortErr = want
		if _, err := service.CreatePort(ctx, networkkit.CreatePortRequest{ProjectID: "p1", NetworkID: "net_1"}); !errors.Is(err, want) {
			t.Fatalf("expected driver error, got %v", err)
		}
		driver.createPortErr = nil
		store.savePortErr = errors.New("insert failed")
		if _, err := service.CreatePort(ctx, networkkit.CreatePortRequest{ProjectID: "p1", NetworkID: "net_1"}); err == nil {
			t.Fatalf("expected store error")
		}
	})

	t.Run("security group application failures", func(t *testing.T) {
		store, driver, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		seedSubnet(store, "sub_1", "net_1", "10.0.0.0/24", "10.0.0.1")
		store.groups["sg_1"] = networkkit.SecurityGroup{ID: "sg_1", ProjectID: "p1"}
		store.listRules = errors.New("rules failed")
		if _, err := service.CreatePort(ctx, networkkit.CreatePortRequest{ProjectID: "p1", NetworkID: "net_1", SecurityGroupIDs: []string{"sg_1"}}); err == nil {
			t.Fatalf("expected rules error")
		}
		store.listRules = nil
		driver.applyGroupsErr = errors.New("acl failed")
		if _, err := service.CreatePort(ctx, networkkit.CreatePortRequest{ProjectID: "p1", NetworkID: "net_1", SecurityGroupIDs: []string{"sg_1"}}); err == nil {
			t.Fatalf("expected apply error")
		}
		if !containsString(driver.calls, "delete-port") {
			t.Fatalf("expected rollback of logical switch port, got %v", driver.calls)
		}
	})

	t.Run("status refresh failures", func(t *testing.T) {
		store, driver, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		seedSubnet(store, "sub_1", "net_1", "10.0.0.0/24", "10.0.0.1")
		driver.portUpErr = errors.New("lsp read failed")
		if _, err := service.CreatePort(ctx, networkkit.CreatePortRequest{ProjectID: "p1", NetworkID: "net_1"}); err == nil {
			t.Fatalf("expected refresh error")
		}
		driver.portUpErr = ports.ErrBackendUnavailable
		item, err := service.CreatePort(ctx, networkkit.CreatePortRequest{ProjectID: "p1", NetworkID: "net_1"})
		if err != nil || item.Status != "down" {
			t.Fatalf("expected tolerant backend failure, got %v %+v", err, item)
		}
	})
}

func TestGetAndDeletePortErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("get port", func(t *testing.T) {
		store, driver, _, service := newTestService()
		if _, err := service.GetPort(ctx, "missing"); !errors.Is(err, ErrPortNotFound) {
			t.Fatalf("expected ErrPortNotFound, got %v", err)
		}
		store.getPortErr = errors.New("db down")
		if _, err := service.GetPort(ctx, "any"); err == nil {
			t.Fatalf("expected store error")
		}
		store.getPortErr = nil
		store.ports["port_1"] = networkkit.Port{ID: "port_1", BindingStatus: "ready", BindingHostID: "host-a", Status: "binding"}
		driver.portUpErr = errors.New("ovsdb read failed")
		if _, err := service.GetPort(ctx, "port_1"); err == nil {
			t.Fatalf("expected refresh error")
		}
		driver.portUpErr = ports.ErrBackendUnavailable
		item, err := service.GetPort(ctx, "port_1")
		if err != nil || item.Status != "binding" {
			t.Fatalf("expected stale port on backend failure, got %v %+v", err, item)
		}
	})

	t.Run("delete port missing", func(t *testing.T) {
		_, _, _, service := newTestService()
		if err := service.DeletePort(ctx, "missing"); !errors.Is(err, ErrPortNotFound) {
			t.Fatalf("expected ErrPortNotFound, got %v", err)
		}
	})

	t.Run("delete port store read failure", func(t *testing.T) {
		store, _, _, service := newTestService()
		store.getPortErr = errors.New("db down")
		if err := service.DeletePort(ctx, "port_1"); err == nil {
			t.Fatalf("expected store error")
		}
	})

	t.Run("delete port driver failures", func(t *testing.T) {
		store, driver, _, service := newTestService()
		store.ports["port_1"] = networkkit.Port{ID: "port_1", ProjectID: "p1"}
		driver.deletePortErr = ports.ErrBackendUnavailable
		if err := service.DeletePort(ctx, "port_1"); !errors.Is(err, ErrBackendUnavailable) {
			t.Fatalf("expected ErrBackendUnavailable, got %v", err)
		}
		want := errors.New("lsp delete failed")
		driver.deletePortErr = want
		if err := service.DeletePort(ctx, "port_1"); !errors.Is(err, want) {
			t.Fatalf("expected driver error, got %v", err)
		}
	})

	t.Run("delete port security binding failure", func(t *testing.T) {
		store, driver, _, service := newTestService()
		store.ports["port_1"] = networkkit.Port{ID: "port_1"}
		driver.deleteGroupBindingsErr = errors.New("acl cleanup failed")
		if err := service.DeletePort(ctx, "port_1"); err == nil {
			t.Fatalf("expected security binding error")
		}
	})

	t.Run("delete port store failure", func(t *testing.T) {
		store, _, _, service := newTestService()
		store.ports["port_1"] = networkkit.Port{ID: "port_1"}
		store.deletePort = errors.New("delete failed")
		if err := service.DeletePort(ctx, "port_1"); err == nil {
			t.Fatalf("expected store error")
		}
	})
}

func TestUpdatePortBindingErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("port lookup", func(t *testing.T) {
		store, _, _, service := newTestService()
		if _, err := service.UpdatePortBinding(ctx, "missing", networkkit.UpdatePortBindingRequest{}); !errors.Is(err, ErrPortNotFound) {
			t.Fatalf("expected ErrPortNotFound, got %v", err)
		}
		store.getPortErr = errors.New("db down")
		if _, err := service.UpdatePortBinding(ctx, "any", networkkit.UpdatePortBindingRequest{}); err == nil {
			t.Fatalf("expected store error")
		}
	})

	t.Run("host mismatch", func(t *testing.T) {
		store, _, _, service := newTestService()
		store.ports["port_1"] = networkkit.Port{ID: "port_1", BindingHostID: "host-a"}
		if _, err := service.UpdatePortBinding(ctx, "port_1", networkkit.UpdatePortBindingRequest{BindingHostID: "host-b"}); !errors.Is(err, ErrBindingHostMismatch) {
			t.Fatalf("expected ErrBindingHostMismatch, got %v", err)
		}
	})

	t.Run("save failure", func(t *testing.T) {
		store, _, _, service := newTestService()
		store.ports["port_1"] = networkkit.Port{ID: "port_1"}
		store.savePortErr = errors.New("update failed")
		if _, err := service.UpdatePortBinding(ctx, "port_1", networkkit.UpdatePortBindingRequest{BindingStatus: "ready"}); err == nil {
			t.Fatalf("expected store error")
		}
	})

	t.Run("refresh failure", func(t *testing.T) {
		store, driver, _, service := newTestService()
		store.ports["port_1"] = networkkit.Port{ID: "port_1"}
		driver.portUpErr = errors.New("ovsdb read failed")
		if _, err := service.UpdatePortBinding(ctx, "port_1", networkkit.UpdatePortBindingRequest{BindingStatus: "ready"}); err == nil {
			t.Fatalf("expected refresh error")
		}
	})

	t.Run("backend unavailable falls back to composed status", func(t *testing.T) {
		store, driver, publisher, service := newTestService()
		store.ports["port_1"] = networkkit.Port{ID: "port_1", ProjectID: "p1", BindingHostID: "host-a", BindingStatus: "pending"}
		driver.portUpErr = ports.ErrBackendUnavailable
		item, err := service.UpdatePortBinding(ctx, "port_1", networkkit.UpdatePortBindingRequest{BindingHostID: "host-a", BindingStatus: "ready"})
		if err != nil {
			t.Fatalf("update binding: %v", err)
		}
		if item.Status != "down" || item.BindingStatus != "ready" {
			t.Fatalf("unexpected port state: %+v", item)
		}
		if len(publisher.resources) != 1 || publisher.resources[0].EventType != "port.binding_updated" {
			t.Fatalf("expected binding event, got %+v", publisher.resources)
		}
	})

	t.Run("binding host assigned from request", func(t *testing.T) {
		store, driver, _, service := newTestService()
		store.ports["port_1"] = networkkit.Port{ID: "port_1", BindingStatus: "ready"}
		driver.portUp = true
		item, err := service.UpdatePortBinding(ctx, "port_1", networkkit.UpdatePortBindingRequest{BindingHostID: "host-a", BindingStatus: "ready"})
		if err != nil {
			t.Fatalf("update binding: %v", err)
		}
		if item.BindingHostID != "host-a" || item.Status != "active" {
			t.Fatalf("unexpected port: %+v", item)
		}
	})
}

func TestReconcile(t *testing.T) {
	ctx := context.Background()

	t.Run("list failure", func(t *testing.T) {
		store, _, _, service := newTestService()
		store.listPorts = errors.New("query failed")
		if _, err := service.Reconcile(ctx); err == nil {
			t.Fatalf("expected store error")
		}
	})

	t.Run("no changes", func(t *testing.T) {
		store, driver, _, service := newTestService()
		store.ports["port_1"] = networkkit.Port{ID: "port_1", Status: "down"}
		driver.portUp = false
		reconciled, err := service.Reconcile(ctx)
		if err != nil || reconciled != 0 {
			t.Fatalf("expected no changes, got %d %v", reconciled, err)
		}
	})

	t.Run("status changes", func(t *testing.T) {
		store, driver, publisher, service := newTestService()
		store.ports["port_1"] = networkkit.Port{ID: "port_1", ProjectID: "p1", Status: "down"}
		driver.portUp = true
		reconciled, err := service.Reconcile(ctx)
		if err != nil || reconciled != 1 {
			t.Fatalf("expected one reconciled port, got %d %v", reconciled, err)
		}
		if store.ports["port_1"].Status != "active" {
			t.Fatalf("expected active status persisted, got %q", store.ports["port_1"].Status)
		}
		if len(publisher.resources) != 1 || publisher.resources[0].EventType != "port.status_changed" {
			t.Fatalf("expected status event, got %+v", publisher.resources)
		}
	})

	t.Run("backend failure", func(t *testing.T) {
		store, driver, _, service := newTestService()
		store.ports["port_1"] = networkkit.Port{ID: "port_1"}
		driver.portUpErr = ports.ErrBackendUnavailable
		if _, err := service.Reconcile(ctx); err == nil {
			t.Fatalf("expected backend error")
		}
	})

	t.Run("generic failure", func(t *testing.T) {
		store, driver, _, service := newTestService()
		store.ports["port_1"] = networkkit.Port{ID: "port_1"}
		driver.portUpErr = errors.New("ovsdb read failed")
		if _, err := service.Reconcile(ctx); err == nil {
			t.Fatalf("expected driver error")
		}
	})
}

func TestSecurityGroups(t *testing.T) {
	ctx := context.Background()

	t.Run("unsupported store", func(t *testing.T) {
		store, _, _, _ := newTestService()
		service := NewService(networkOnly(store), &testDriver{}, nil)
		if _, err := service.ListSecurityGroups(ctx, ""); err == nil {
			t.Fatalf("expected unsupported error")
		}
		if _, err := service.CreateSecurityGroup(ctx, networkkit.CreateSecurityGroupRequest{ProjectID: "p1", Name: "default"}); err == nil {
			t.Fatalf("expected unsupported error")
		}
		if _, err := service.GetSecurityGroup(ctx, "id"); err == nil {
			t.Fatalf("expected unsupported error")
		}
		if err := service.DeleteSecurityGroup(ctx, "id"); err == nil {
			t.Fatalf("expected unsupported error")
		}
		if _, err := service.ListSecurityGroupRules(ctx, "id"); err == nil {
			t.Fatalf("expected unsupported error")
		}
		if _, err := service.CreateSecurityGroupRule(ctx, networkkit.CreateSecurityGroupRuleRequest{SecurityGroupID: "id"}); err == nil {
			t.Fatalf("expected unsupported error")
		}
		if err := service.DeleteSecurityGroupRule(ctx, "id"); err == nil {
			t.Fatalf("expected unsupported error")
		}
	})

	t.Run("lifecycle", func(t *testing.T) {
		_, _, _, service := newTestService()
		group, err := service.CreateSecurityGroup(ctx, networkkit.CreateSecurityGroupRequest{ProjectID: "p1", Name: "default", Description: "base"})
		if err != nil {
			t.Fatalf("create group: %v", err)
		}
		if !strings.HasPrefix(group.ID, "sg_") {
			t.Fatalf("unexpected group id: %q", group.ID)
		}
		if _, err := service.GetSecurityGroup(ctx, group.ID); err != nil {
			t.Fatalf("get group: %v", err)
		}
		if items, err := service.ListSecurityGroups(ctx, "p1"); err != nil || len(items) != 1 {
			t.Fatalf("list groups: %v %+v", err, items)
		}

		rule, err := service.CreateSecurityGroupRule(ctx, networkkit.CreateSecurityGroupRuleRequest{
			SecurityGroupID: group.ID,
			Direction:       "ingress",
			Protocol:        "tcp",
			PortMin:         80,
			PortMax:         8080,
			RemoteCIDR:      "10.0.0.0/24",
		})
		if err != nil {
			t.Fatalf("create rule: %v", err)
		}
		if rule.EtherType != "IPv4" || !strings.HasPrefix(rule.ID, "sgr_") {
			t.Fatalf("unexpected rule: %+v", rule)
		}
		if items, err := service.ListSecurityGroupRules(ctx, group.ID); err != nil || len(items) != 1 {
			t.Fatalf("list rules: %v %+v", err, items)
		}
		if err := service.DeleteSecurityGroup(ctx, group.ID); err == nil || !strings.Contains(err.Error(), "has rules") {
			t.Fatalf("expected group in use error, got %v", err)
		}
		if err := service.DeleteSecurityGroupRule(ctx, rule.ID); err != nil {
			t.Fatalf("delete rule: %v", err)
		}
		if err := service.DeleteSecurityGroup(ctx, group.ID); err != nil {
			t.Fatalf("delete group: %v", err)
		}
	})

	t.Run("create validation", func(t *testing.T) {
		store, _, _, service := newTestService()
		if _, err := service.CreateSecurityGroup(ctx, networkkit.CreateSecurityGroupRequest{ProjectID: ""}); err == nil {
			t.Fatalf("expected validation error")
		}
		store.saveGroupErr = errors.New("insert failed")
		if _, err := service.CreateSecurityGroup(ctx, networkkit.CreateSecurityGroupRequest{ProjectID: "p1", Name: "x"}); err == nil {
			t.Fatalf("expected store error")
		}
	})

	t.Run("lookup and delete failures", func(t *testing.T) {
		store, _, _, service := newTestService()
		if _, err := service.GetSecurityGroup(ctx, "missing"); !errors.Is(err, ErrSecurityGroupNotFound) {
			t.Fatalf("expected ErrSecurityGroupNotFound, got %v", err)
		}
		store.getGroupErr = errors.New("db down")
		if _, err := service.GetSecurityGroup(ctx, "any"); err == nil {
			t.Fatalf("expected store error")
		}
		if _, err := service.ListSecurityGroupRules(ctx, "any"); err == nil {
			t.Fatalf("expected store error")
		}
		if err := service.DeleteSecurityGroup(ctx, "any"); err == nil {
			t.Fatalf("expected store error")
		}
		store.getGroupErr = nil
		store.groups["sg_1"] = networkkit.SecurityGroup{ID: "sg_1", ProjectID: "p1"}
		store.listRules = errors.New("query failed")
		if err := service.DeleteSecurityGroup(ctx, "sg_1"); err == nil {
			t.Fatalf("expected rules query error")
		}
		store.listRules = nil
		store.deleteGroup = errors.New("delete failed")
		if err := service.DeleteSecurityGroup(ctx, "sg_1"); err == nil {
			t.Fatalf("expected delete error")
		}
	})

	t.Run("rule validation", func(t *testing.T) {
		store, _, _, service := newTestService()
		store.groups["sg_1"] = networkkit.SecurityGroup{ID: "sg_1", ProjectID: "p1"}
		base := networkkit.CreateSecurityGroupRuleRequest{SecurityGroupID: "sg_1", Direction: "ingress"}
		cases := []networkkit.CreateSecurityGroupRuleRequest{
			{SecurityGroupID: "sg_1", Direction: "sideways"},
			{SecurityGroupID: "sg_1", Direction: "ingress", EtherType: "IPv5"},
			{SecurityGroupID: "sg_1", Direction: "ingress", PortMin: -1},
			{SecurityGroupID: "sg_1", Direction: "ingress", PortMax: 70000},
			{SecurityGroupID: "sg_1", Direction: "ingress", PortMin: 100, PortMax: 10},
			{SecurityGroupID: "sg_1", Direction: "ingress", RemoteCIDR: "not-a-cidr"},
		}
		for _, req := range cases {
			if _, err := service.CreateSecurityGroupRule(ctx, req); !errors.Is(err, ErrInvalidSecurityGroupRule) {
				t.Fatalf("expected ErrInvalidSecurityGroupRule for %+v, got %v", req, err)
			}
		}
		if _, err := service.CreateSecurityGroupRule(ctx, networkkit.CreateSecurityGroupRuleRequest{SecurityGroupID: "missing", Direction: "ingress"}); !errors.Is(err, ErrSecurityGroupNotFound) {
			t.Fatalf("expected ErrSecurityGroupNotFound, got %v", err)
		}
		ipv6 := base
		ipv6.EtherType = "IPv6"
		ipv6.Direction = "egress"
		ipv6.Protocol = "udp"
		ipv6.PortMin = 53
		rule, err := service.CreateSecurityGroupRule(ctx, ipv6)
		if err != nil || rule.EtherType != "IPv6" {
			t.Fatalf("create ipv6 rule: %v %+v", err, rule)
		}
		store.saveRuleErr = errors.New("insert failed")
		if _, err := service.CreateSecurityGroupRule(ctx, base); err == nil {
			t.Fatalf("expected store error")
		}
	})

	t.Run("rule deletion", func(t *testing.T) {
		store, _, _, service := newTestService()
		if err := service.DeleteSecurityGroupRule(ctx, "missing"); !errors.Is(err, ErrSecurityGroupRuleNotFound) {
			t.Fatalf("expected ErrSecurityGroupRuleNotFound, got %v", err)
		}
		store.getRuleErr = errors.New("db down")
		if err := service.DeleteSecurityGroupRule(ctx, "any"); err == nil {
			t.Fatalf("expected store error")
		}
		store.getRuleErr = nil
		store.rules["sgr_1"] = networkkit.SecurityGroupRule{ID: "sgr_1", SecurityGroupID: "sg_1"}
		store.deleteRule = errors.New("delete failed")
		if err := service.DeleteSecurityGroupRule(ctx, "sgr_1"); err == nil {
			t.Fatalf("expected delete error")
		}
	})
}

func TestPortStatusHelpers(t *testing.T) {
	up := true
	down := false
	cases := []struct {
		name  string
		port  networkkit.Port
		ovnUp *bool
		want  string
	}{
		{name: "error binding", port: networkkit.Port{BindingStatus: "error"}, ovnUp: &up, want: "error"},
		{name: "pending binding on host", port: networkkit.Port{BindingStatus: "pending", BindingHostID: "host-a"}, ovnUp: &up, want: "binding"},
		{name: "pending binding without host", port: networkkit.Port{BindingStatus: "pending"}, ovnUp: nil, want: "down"},
		{name: "ready without ovn state", port: networkkit.Port{BindingStatus: "ready", BindingHostID: "host-a"}, ovnUp: nil, want: "down"},
		{name: "keeps existing status without host", port: networkkit.Port{Status: "active"}, ovnUp: nil, want: "active"},
		{name: "empty status without host", port: networkkit.Port{}, ovnUp: nil, want: "down"},
		{name: "up", port: networkkit.Port{}, ovnUp: &up, want: "active"},
		{name: "down", port: networkkit.Port{}, ovnUp: &down, want: "down"},
	}
	for _, item := range cases {
		if got := composePortStatus(item.port, item.ovnUp); got != item.want {
			t.Fatalf("%s: expected %q, got %q", item.name, item.want, got)
		}
	}

	if got := initialBindingStatus(""); got != "" {
		t.Fatalf("expected empty binding status, got %q", got)
	}
	if got := initialBindingStatus("host-a"); got != "pending" {
		t.Fatalf("expected pending binding status, got %q", got)
	}
	if got := initialBindingDetail(""); got != "" {
		t.Fatalf("expected empty binding detail, got %q", got)
	}
	if got := initialBindingDetail("host-a"); got == "" {
		t.Fatalf("expected binding detail")
	}
}

func TestIPHelpers(t *testing.T) {
	_, ipnet, err := net.ParseCIDR("10.0.0.0/30")
	if err != nil {
		t.Fatalf("parse cidr: %v", err)
	}
	items, err := usableIPs(ipnet)
	if err != nil || len(items) != 2 || items[0] != "10.0.0.1" || items[1] != "10.0.0.2" {
		t.Fatalf("unexpected usable ips: %v %v", items, err)
	}
	if _, err := usableIPs(&net.IPNet{IP: net.ParseIP("2001:db8::"), Mask: net.CIDRMask(64, 128)}); !errors.Is(err, ErrInvalidCIDR) {
		t.Fatalf("expected ErrInvalidCIDR for ipv6, got %v", err)
	}
	if _, err := usableIPs(&net.IPNet{IP: net.ParseIP("10.0.0.0"), Mask: net.CIDRMask(31, 32)}); !errors.Is(err, ErrInvalidCIDR) {
		t.Fatalf("expected ErrInvalidCIDR for /31, got %v", err)
	}
	first, err := firstUsableIP(ipnet)
	if err != nil || first != "10.0.0.1" {
		t.Fatalf("first usable ip: %q %v", first, err)
	}

	subnet := networkkit.Subnet{CIDR: "10.0.0.0/24", GatewayIP: "10.0.0.1"}
	if !subnetContainsHost(subnet, "10.0.0.5") {
		t.Fatalf("expected host inside subnet")
	}
	if subnetContainsHost(subnet, subnet.GatewayIP) || subnetContainsHost(subnet, "10.0.1.5") || subnetContainsHost(subnet, "invalid") {
		t.Fatalf("expected host outside subnet or gateway rejected")
	}
	if subnetContainsHost(networkkit.Subnet{CIDR: "bad"}, "10.0.0.5") {
		t.Fatalf("expected invalid cidr rejected")
	}

	if maskToUint32(net.CIDRMask(24, 32)) != 0xffffff00 {
		t.Fatalf("unexpected mask conversion")
	}
	if ipv4ToUint32(net.ParseIP("10.0.0.1")) != 0x0a000001 {
		t.Fatalf("unexpected ip conversion")
	}
	if got := uint32ToIPv4(0x0a000001).String(); got != "10.0.0.1" {
		t.Fatalf("unexpected ip rendering: %q", got)
	}

	mac := randomMAC()
	if !strings.HasPrefix(mac, "fa:16:3e:") || len(mac) != len("fa:16:3e:00:00:01") {
		t.Fatalf("unexpected mac: %q", mac)
	}
}

func TestMapBackendError(t *testing.T) {
	if got := mapBackendError(fmt.Errorf("wrapped: %w", ports.ErrBackendUnavailable)); !errors.Is(got, ErrBackendUnavailable) {
		t.Fatalf("expected ErrBackendUnavailable, got %v", got)
	}
	want := errors.New("other")
	if got := mapBackendError(want); !errors.Is(got, want) {
		t.Fatalf("expected original error, got %v", got)
	}
}

func TestListPortsWithoutStoreErrors(t *testing.T) {
	store, _, _, _ := newTestService()
	store.listPorts = errors.New("query failed")
	service := NewService(store, &testDriver{}, nil)
	if items := service.ListPorts(context.Background(), ""); items != nil {
		t.Fatalf("expected nil ports on store error, got %+v", items)
	}
}
