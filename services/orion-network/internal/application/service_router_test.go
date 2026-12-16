package application

import (
	"context"
	"errors"
	"strings"
	"testing"

	networkkit "github.com/horizon/orion/libs/go/kit/network"
	"github.com/horizon/orion/services/orion-network/internal/ports"
)

func seedExternalNetwork(store *memStore) {
	seedNetwork(store, "ext_net", "p1")
	seedSubnet(store, "ext_sub", "ext_net", "203.0.113.0/24", "203.0.113.1")
}

func TestRouterUnsupportedBackend(t *testing.T) {
	ctx := context.Background()
	store, _, _, _ := newTestService()
	service := NewService(networkOnly(store), &testDriver{}, nil)

	if _, err := service.ListRouters(ctx, ""); !errors.Is(err, ErrRouterBackendUnsupported) {
		t.Fatalf("expected ErrRouterBackendUnsupported, got %v", err)
	}
	if _, err := service.CreateRouter(ctx, networkkit.CreateRouterRequest{ProjectID: "p1", Name: "r"}); !errors.Is(err, ErrRouterBackendUnsupported) {
		t.Fatalf("expected ErrRouterBackendUnsupported, got %v", err)
	}
	if _, err := service.GetRouter(ctx, "r"); !errors.Is(err, ErrRouterBackendUnsupported) {
		t.Fatalf("expected ErrRouterBackendUnsupported, got %v", err)
	}
	if err := service.DeleteRouter(ctx, "r"); !errors.Is(err, ErrRouterBackendUnsupported) {
		t.Fatalf("expected ErrRouterBackendUnsupported, got %v", err)
	}
	if _, err := service.ListRouterInterfaces(ctx, "r"); !errors.Is(err, ErrRouterBackendUnsupported) {
		t.Fatalf("expected ErrRouterBackendUnsupported, got %v", err)
	}
	if _, err := service.CreateRouterInterface(ctx, networkkit.CreateRouterInterfaceRequest{}); !errors.Is(err, ErrRouterBackendUnsupported) {
		t.Fatalf("expected ErrRouterBackendUnsupported, got %v", err)
	}
	if err := service.DeleteRouterInterface(ctx, "i"); !errors.Is(err, ErrRouterBackendUnsupported) {
		t.Fatalf("expected ErrRouterBackendUnsupported, got %v", err)
	}
	if _, err := service.ListFloatingIPs(ctx, ""); !errors.Is(err, ErrRouterBackendUnsupported) {
		t.Fatalf("expected ErrRouterBackendUnsupported, got %v", err)
	}
	if _, err := service.CreateFloatingIP(ctx, networkkit.CreateFloatingIPRequest{}); !errors.Is(err, ErrRouterBackendUnsupported) {
		t.Fatalf("expected ErrRouterBackendUnsupported, got %v", err)
	}
	if _, err := service.GetFloatingIP(ctx, "f"); !errors.Is(err, ErrRouterBackendUnsupported) {
		t.Fatalf("expected ErrRouterBackendUnsupported, got %v", err)
	}
	if err := service.DeleteFloatingIP(ctx, "f"); !errors.Is(err, ErrRouterBackendUnsupported) {
		t.Fatalf("expected ErrRouterBackendUnsupported, got %v", err)
	}
}

func TestRouterLifecycle(t *testing.T) {
	ctx := context.Background()
	store, driver, _, service := newTestService()
	seedExternalNetwork(store)

	router, err := service.CreateRouter(ctx, networkkit.CreateRouterRequest{
		ProjectID:         "p1",
		Name:              "edge",
		ExternalNetworkID: "ext_net",
		EnableSNAT:        true,
		SNATExternalIP:    "203.0.113.10",
	})
	if err != nil {
		t.Fatalf("create router: %v", err)
	}
	if !strings.HasPrefix(router.ID, "router_") || router.Status != "active" || !router.EnableSNAT {
		t.Fatalf("unexpected router: %+v", router)
	}
	if !containsString(driver.calls, "create-router") {
		t.Fatalf("expected create-router call, got %v", driver.calls)
	}

	fetched, err := service.GetRouter(ctx, router.ID)
	if err != nil || fetched.ID != router.ID {
		t.Fatalf("get router: %v %+v", err, fetched)
	}
	if items, err := service.ListRouters(ctx, "p1"); err != nil || len(items) != 1 {
		t.Fatalf("list routers: %v %+v", err, items)
	}

	if _, err := service.CreateRouterInterface(ctx, networkkit.CreateRouterInterfaceRequest{RouterID: router.ID, SubnetID: "ext_sub"}); err != nil {
		t.Fatalf("create router interface: %v", err)
	}
	if items, err := service.ListRouterInterfaces(ctx, router.ID); err != nil || len(items) != 1 {
		t.Fatalf("list interfaces: %v %+v", err, items)
	}
	if err := service.DeleteRouter(ctx, router.ID); !errors.Is(err, ErrRouterInUse) {
		t.Fatalf("expected ErrRouterInUse with interfaces, got %v", err)
	}

	interfaces, _ := service.ListRouterInterfaces(ctx, router.ID)
	if err := service.DeleteRouterInterface(ctx, interfaces[0].ID); err != nil {
		t.Fatalf("delete router interface: %v", err)
	}
	if _, err := service.GetPort(ctx, interfaces[0].PortID); !errors.Is(err, ErrPortNotFound) {
		t.Fatalf("expected interface port removed, got %v", err)
	}
	if err := service.DeleteRouter(ctx, router.ID); err != nil {
		t.Fatalf("delete router: %v", err)
	}
}

func TestCreateRouterValidation(t *testing.T) {
	ctx := context.Background()

	t.Run("required fields", func(t *testing.T) {
		_, _, _, service := newTestService()
		if _, err := service.CreateRouter(ctx, networkkit.CreateRouterRequest{ProjectID: "p1"}); !errors.Is(err, ErrInvalidRouterRequest) {
			t.Fatalf("expected ErrInvalidRouterRequest, got %v", err)
		}
	})

	t.Run("external network missing", func(t *testing.T) {
		_, _, _, service := newTestService()
		if _, err := service.CreateRouter(ctx, networkkit.CreateRouterRequest{ProjectID: "p1", Name: "r", ExternalNetworkID: "missing"}); !errors.Is(err, ErrNetworkNotFound) {
			t.Fatalf("expected ErrNetworkNotFound, got %v", err)
		}
	})

	t.Run("snat validation", func(t *testing.T) {
		store, _, _, service := newTestService()
		seedExternalNetwork(store)
		if _, err := service.CreateRouter(ctx, networkkit.CreateRouterRequest{ProjectID: "p1", Name: "r", EnableSNAT: true}); !errors.Is(err, ErrInvalidRouterRequest) {
			t.Fatalf("expected ErrInvalidRouterRequest, got %v", err)
		}
		if _, err := service.CreateRouter(ctx, networkkit.CreateRouterRequest{ProjectID: "p1", Name: "r", ExternalNetworkID: "ext_net", EnableSNAT: true, SNATExternalIP: "198.51.100.7"}); !errors.Is(err, ErrInvalidRouterRequest) {
			t.Fatalf("expected ErrInvalidRouterRequest for outside ip, got %v", err)
		}
		if _, err := service.CreateRouter(ctx, networkkit.CreateRouterRequest{ProjectID: "p1", Name: "r", ExternalNetworkID: "ext_net", SNATExternalIP: "203.0.113.1"}); !errors.Is(err, ErrInvalidRouterRequest) {
			t.Fatalf("expected ErrInvalidRouterRequest for gateway ip, got %v", err)
		}
		if _, err := service.CreateRouter(ctx, networkkit.CreateRouterRequest{ProjectID: "p1", Name: "r", ExternalNetworkID: "ext_net", SNATExternalIP: "not-an-ip"}); !errors.Is(err, ErrInvalidRouterRequest) {
			t.Fatalf("expected ErrInvalidRouterRequest for invalid ip, got %v", err)
		}
	})

	t.Run("driver and store failures", func(t *testing.T) {
		store, driver, _, service := newTestService()
		driver.createRouterErr = ports.ErrBackendUnavailable
		if _, err := service.CreateRouter(ctx, networkkit.CreateRouterRequest{ProjectID: "p1", Name: "r"}); !errors.Is(err, ErrBackendUnavailable) {
			t.Fatalf("expected ErrBackendUnavailable, got %v", err)
		}
		driver.createRouterErr = nil
		store.saveRouterErr = errors.New("insert failed")
		if _, err := service.CreateRouter(ctx, networkkit.CreateRouterRequest{ProjectID: "p1", Name: "r"}); err == nil {
			t.Fatalf("expected store error")
		}
		if !containsString(driver.calls, "delete-router") {
			t.Fatalf("expected rollback delete, got %v", driver.calls)
		}
	})
}

func TestGetRouterErrors(t *testing.T) {
	ctx := context.Background()
	store, _, _, service := newTestService()
	if _, err := service.GetRouter(ctx, "missing"); !errors.Is(err, ErrRouterNotFound) {
		t.Fatalf("expected ErrRouterNotFound, got %v", err)
	}
	store.getRouterErr = errors.New("db down")
	if _, err := service.GetRouter(ctx, "any"); err == nil {
		t.Fatalf("expected store error")
	}
	store.getRouterErr = nil
	if _, err := service.ListRouters(ctx, ""); err != nil {
		t.Fatalf("list routers: %v", err)
	}
	store.listRouters = errors.New("query failed")
	if _, err := service.ListRouters(ctx, ""); err == nil {
		t.Fatalf("expected list error")
	}
}

func TestDeleteRouterErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("missing", func(t *testing.T) {
		_, _, _, service := newTestService()
		if err := service.DeleteRouter(ctx, "missing"); !errors.Is(err, ErrRouterNotFound) {
			t.Fatalf("expected ErrRouterNotFound, got %v", err)
		}
	})

	t.Run("interface listing failure", func(t *testing.T) {
		store, _, _, service := newTestService()
		store.routers["r1"] = networkkit.Router{ID: "r1", ProjectID: "p1"}
		store.listIfaces = errors.New("query failed")
		if err := service.DeleteRouter(ctx, "r1"); err == nil {
			t.Fatalf("expected list error")
		}
	})

	t.Run("floating ip listing failure", func(t *testing.T) {
		store, _, _, service := newTestService()
		store.routers["r1"] = networkkit.Router{ID: "r1", ProjectID: "p1"}
		store.listFips = errors.New("query failed")
		if err := service.DeleteRouter(ctx, "r1"); err == nil {
			t.Fatalf("expected list error")
		}
	})

	t.Run("floating ip attached", func(t *testing.T) {
		store, _, _, service := newTestService()
		store.routers["r1"] = networkkit.Router{ID: "r1", ProjectID: "p1"}
		store.floatingIPs["f1"] = networkkit.FloatingIP{ID: "f1", RouterID: "r1"}
		if err := service.DeleteRouter(ctx, "r1"); !errors.Is(err, ErrRouterInUse) {
			t.Fatalf("expected ErrRouterInUse, got %v", err)
		}
	})

	t.Run("driver failures", func(t *testing.T) {
		store, driver, _, service := newTestService()
		store.routers["r1"] = networkkit.Router{ID: "r1", ProjectID: "p1"}
		driver.deleteRouterErr = ports.ErrBackendUnavailable
		if err := service.DeleteRouter(ctx, "r1"); !errors.Is(err, ErrBackendUnavailable) {
			t.Fatalf("expected ErrBackendUnavailable, got %v", err)
		}
		want := errors.New("delete failed")
		driver.deleteRouterErr = want
		if err := service.DeleteRouter(ctx, "r1"); !errors.Is(err, want) {
			t.Fatalf("expected driver error, got %v", err)
		}
	})

	t.Run("store failure", func(t *testing.T) {
		store, _, _, service := newTestService()
		store.routers["r1"] = networkkit.Router{ID: "r1", ProjectID: "p1"}
		store.deleteRouter = errors.New("delete failed")
		if err := service.DeleteRouter(ctx, "r1"); err == nil {
			t.Fatalf("expected store error")
		}
	})
}

func TestRouterInterfaceErrors(t *testing.T) {
	ctx := context.Background()

	setup := func() (*memStore, *testDriver, *Service) {
		store, driver, _, service := newTestService()
		seedNetwork(store, "net_1", "p1")
		seedSubnet(store, "sub_1", "net_1", "10.0.0.0/24", "10.0.0.1")
		store.routers["r1"] = networkkit.Router{ID: "r1", ProjectID: "p1"}
		return store, driver, service
	}

	t.Run("router missing", func(t *testing.T) {
		_, _, service := setup()
		if _, err := service.CreateRouterInterface(ctx, networkkit.CreateRouterInterfaceRequest{RouterID: "missing", SubnetID: "sub_1"}); !errors.Is(err, ErrRouterNotFound) {
			t.Fatalf("expected ErrRouterNotFound, got %v", err)
		}
	})

	t.Run("subnet missing", func(t *testing.T) {
		_, _, service := setup()
		if _, err := service.CreateRouterInterface(ctx, networkkit.CreateRouterInterfaceRequest{RouterID: "r1", SubnetID: "missing"}); !errors.Is(err, ErrSubnetNotFound) {
			t.Fatalf("expected ErrSubnetNotFound, got %v", err)
		}
	})

	t.Run("project mismatch", func(t *testing.T) {
		store, _, service := setup()
		store.subnets["sub_1"] = networkkit.Subnet{ID: "sub_1", ProjectID: "p2", NetworkID: "net_1", CIDR: "10.0.0.0/24", GatewayIP: "10.0.0.1"}
		if _, err := service.CreateRouterInterface(ctx, networkkit.CreateRouterInterfaceRequest{RouterID: "r1", SubnetID: "sub_1"}); !errors.Is(err, ErrInvalidRouterRequest) {
			t.Fatalf("expected ErrInvalidRouterRequest, got %v", err)
		}
	})

	t.Run("port creation failure", func(t *testing.T) {
		store, _, service := setup()
		store.subnets["sub_1"] = networkkit.Subnet{ID: "sub_1", ProjectID: "p1", NetworkID: "net_missing", CIDR: "10.0.0.0/24", GatewayIP: "10.0.0.1"}
		if _, err := service.CreateRouterInterface(ctx, networkkit.CreateRouterInterfaceRequest{RouterID: "r1", SubnetID: "sub_1"}); !errors.Is(err, ErrNetworkNotFound) {
			t.Fatalf("expected ErrNetworkNotFound, got %v", err)
		}
	})

	t.Run("driver failure rolls back port", func(t *testing.T) {
		store, driver, service := setup()
		driver.addIfaceErr = errors.New("lrp create failed")
		if _, err := service.CreateRouterInterface(ctx, networkkit.CreateRouterInterfaceRequest{RouterID: "r1", SubnetID: "sub_1"}); err == nil {
			t.Fatalf("expected driver error")
		}
		if len(store.ports) != 0 {
			t.Fatalf("expected port rollback, got %+v", store.ports)
		}
	})

	t.Run("store failure rolls back", func(t *testing.T) {
		store, driver, service := setup()
		store.saveIfaceErr = errors.New("insert failed")
		if _, err := service.CreateRouterInterface(ctx, networkkit.CreateRouterInterfaceRequest{RouterID: "r1", SubnetID: "sub_1"}); err == nil {
			t.Fatalf("expected store error")
		}
		if !containsString(driver.calls, "remove-interface") {
			t.Fatalf("expected interface rollback, got %v", driver.calls)
		}
		if len(store.ports) != 0 {
			t.Fatalf("expected port rollback, got %+v", store.ports)
		}
	})

	t.Run("list interfaces", func(t *testing.T) {
		store, _, service := setup()
		store.interfaces["i1"] = networkkit.RouterInterface{ID: "i1", RouterID: "r1"}
		store.interfaces["i2"] = networkkit.RouterInterface{ID: "i2", RouterID: "r2"}
		if items, err := service.ListRouterInterfaces(ctx, "r1"); err != nil || len(items) != 1 {
			t.Fatalf("list interfaces: %v %+v", err, items)
		}
		store.listIfaces = errors.New("query failed")
		if _, err := service.ListRouterInterfaces(ctx, "r1"); err == nil {
			t.Fatalf("expected list error")
		}
	})
}

func TestDeleteRouterInterfaceErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("missing", func(t *testing.T) {
		_, _, _, service := newTestService()
		if err := service.DeleteRouterInterface(ctx, "missing"); !errors.Is(err, ErrRouterInterfaceNotFound) {
			t.Fatalf("expected ErrRouterInterfaceNotFound, got %v", err)
		}
	})

	t.Run("store lookup failure", func(t *testing.T) {
		store, _, _, service := newTestService()
		store.getIfaceErr = errors.New("db down")
		if err := service.DeleteRouterInterface(ctx, "i1"); err == nil {
			t.Fatalf("expected store error")
		}
	})

	t.Run("router missing", func(t *testing.T) {
		store, _, _, service := newTestService()
		store.interfaces["i1"] = networkkit.RouterInterface{ID: "i1", RouterID: "r1", PortID: "port_1"}
		if err := service.DeleteRouterInterface(ctx, "i1"); !errors.Is(err, ErrRouterNotFound) {
			t.Fatalf("expected ErrRouterNotFound, got %v", err)
		}
	})

	t.Run("driver failure", func(t *testing.T) {
		store, driver, _, service := newTestService()
		store.routers["r1"] = networkkit.Router{ID: "r1"}
		store.interfaces["i1"] = networkkit.RouterInterface{ID: "i1", RouterID: "r1", PortID: "port_1"}
		driver.removeIfaceErr = errors.New("lrp delete failed")
		if err := service.DeleteRouterInterface(ctx, "i1"); err == nil {
			t.Fatalf("expected driver error")
		}
	})

	t.Run("port delete failure", func(t *testing.T) {
		store, driver, _, service := newTestService()
		store.routers["r1"] = networkkit.Router{ID: "r1"}
		store.ports["port_1"] = networkkit.Port{ID: "port_1", NetworkID: "net_1"}
		store.interfaces["i1"] = networkkit.RouterInterface{ID: "i1", RouterID: "r1", PortID: "port_1"}
		driver.deletePortErr = errors.New("lsp delete failed")
		if err := service.DeleteRouterInterface(ctx, "i1"); err == nil {
			t.Fatalf("expected port delete error")
		}
	})

	t.Run("missing port tolerated and store failure", func(t *testing.T) {
		store, driver, _, service := newTestService()
		store.routers["r1"] = networkkit.Router{ID: "r1"}
		store.interfaces["i1"] = networkkit.RouterInterface{ID: "i1", RouterID: "r1", PortID: "port_missing"}
		if err := service.DeleteRouterInterface(ctx, "i1"); err != nil {
			t.Fatalf("delete interface with missing port: %v", err)
		}
		store.interfaces["i2"] = networkkit.RouterInterface{ID: "i2", RouterID: "r1", PortID: "port_missing"}
		store.deleteIface = errors.New("delete failed")
		if err := service.DeleteRouterInterface(ctx, "i2"); err == nil {
			t.Fatalf("expected store error")
		}
		if !containsString(driver.calls, "remove-interface") {
			t.Fatalf("expected remove-interface call, got %v", driver.calls)
		}
	})
}

func TestFloatingIPLifecycle(t *testing.T) {
	ctx := context.Background()
	store, driver, _, service := newTestService()
	seedExternalNetwork(store)
	store.routers["r1"] = networkkit.Router{ID: "r1", ProjectID: "p1", ExternalNetworkID: "ext_net"}

	item, err := service.CreateFloatingIP(ctx, networkkit.CreateFloatingIPRequest{ProjectID: "p1", FloatingNetworkID: "ext_net", RouterID: "r1"})
	if err != nil {
		t.Fatalf("create floating ip: %v", err)
	}
	if item.FloatingIP != "203.0.113.2" || item.Status != "active" || item.RouterID != "r1" {
		t.Fatalf("unexpected floating ip: %+v", item)
	}
	if !strings.HasPrefix(item.ID, "fip_") {
		t.Fatalf("unexpected floating ip id: %q", item.ID)
	}
	if !containsString(driver.calls, "create-floating-ip") {
		t.Fatalf("expected driver call, got %v", driver.calls)
	}

	fetched, err := service.GetFloatingIP(ctx, item.ID)
	if err != nil || fetched.ID != item.ID {
		t.Fatalf("get floating ip: %v %+v", err, fetched)
	}
	if items, err := service.ListFloatingIPs(ctx, "p1"); err != nil || len(items) != 1 {
		t.Fatalf("list floating ips: %v %+v", err, items)
	}

	if err := service.DeleteFloatingIP(ctx, item.ID); err != nil {
		t.Fatalf("delete floating ip: %v", err)
	}
	if len(store.floatingIPs) != 0 {
		t.Fatalf("expected floating ip removed")
	}

	explicit, err := service.CreateFloatingIP(ctx, networkkit.CreateFloatingIPRequest{ProjectID: "p1", FloatingNetworkID: "ext_net", RouterID: "r1", FloatingIP: "203.0.113.30"})
	if err != nil || explicit.FloatingIP != "203.0.113.30" {
		t.Fatalf("create explicit floating ip: %v %+v", err, explicit)
	}
}

func TestFloatingIPWithPort(t *testing.T) {
	ctx := context.Background()
	store, driver, _, service := newTestService()
	seedExternalNetwork(store)
	seedNetwork(store, "net_1", "p1")
	seedSubnet(store, "sub_1", "net_1", "10.0.0.0/24", "10.0.0.1")
	store.routers["r1"] = networkkit.Router{ID: "r1", ProjectID: "p1", ExternalNetworkID: "ext_net"}
	store.ports["port_1"] = networkkit.Port{ID: "port_1", ProjectID: "p1", NetworkID: "net_1", FixedIPs: []networkkit.FixedIP{{SubnetID: "sub_1", IPAddress: "10.0.0.2"}}}

	item, err := service.CreateFloatingIP(ctx, networkkit.CreateFloatingIPRequest{ProjectID: "p1", FloatingNetworkID: "ext_net", RouterID: "r1", PortID: "port_1"})
	if err != nil {
		t.Fatalf("create floating ip: %v", err)
	}
	if item.PortID != "port_1" || item.FixedIP != "10.0.0.2" {
		t.Fatalf("unexpected floating ip binding: %+v", item)
	}
	if !containsString(driver.calls, "create-floating-ip") {
		t.Fatalf("expected driver call, got %v", driver.calls)
	}
}

func TestCreateFloatingIPErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("required fields", func(t *testing.T) {
		_, _, _, service := newTestService()
		if _, err := service.CreateFloatingIP(ctx, networkkit.CreateFloatingIPRequest{ProjectID: "p1"}); !errors.Is(err, ErrInvalidRouterRequest) {
			t.Fatalf("expected ErrInvalidRouterRequest, got %v", err)
		}
	})

	t.Run("network lookup", func(t *testing.T) {
		store, _, _, service := newTestService()
		if _, err := service.CreateFloatingIP(ctx, networkkit.CreateFloatingIPRequest{ProjectID: "p1", FloatingNetworkID: "missing"}); !errors.Is(err, ErrNetworkNotFound) {
			t.Fatalf("expected ErrNetworkNotFound, got %v", err)
		}
		seedExternalNetwork(store)
		store.getNetworkErr = errors.New("db down")
		if _, err := service.CreateFloatingIP(ctx, networkkit.CreateFloatingIPRequest{ProjectID: "p1", FloatingNetworkID: "ext_net"}); err == nil {
			t.Fatalf("expected store error")
		}
	})

	t.Run("no subnet", func(t *testing.T) {
		store, _, _, service := newTestService()
		seedNetwork(store, "ext_net", "p1")
		if _, err := service.CreateFloatingIP(ctx, networkkit.CreateFloatingIPRequest{ProjectID: "p1", FloatingNetworkID: "ext_net"}); !errors.Is(err, ErrNoSubnetOnNet) {
			t.Fatalf("expected ErrNoSubnetOnNet, got %v", err)
		}
	})

	t.Run("router lookup and ownership", func(t *testing.T) {
		store, _, _, service := newTestService()
		seedExternalNetwork(store)
		if _, err := service.CreateFloatingIP(ctx, networkkit.CreateFloatingIPRequest{ProjectID: "p1", FloatingNetworkID: "ext_net", RouterID: "missing"}); !errors.Is(err, ErrRouterNotFound) {
			t.Fatalf("expected ErrRouterNotFound, got %v", err)
		}
		store.routers["r1"] = networkkit.Router{ID: "r1", ProjectID: "p2", ExternalNetworkID: "ext_net"}
		if _, err := service.CreateFloatingIP(ctx, networkkit.CreateFloatingIPRequest{ProjectID: "p1", FloatingNetworkID: "ext_net", RouterID: "r1"}); !errors.Is(err, ErrInvalidRouterRequest) {
			t.Fatalf("expected ErrInvalidRouterRequest for project mismatch, got %v", err)
		}
		store.routers["r1"] = networkkit.Router{ID: "r1", ProjectID: "p1", ExternalNetworkID: "other"}
		if _, err := service.CreateFloatingIP(ctx, networkkit.CreateFloatingIPRequest{ProjectID: "p1", FloatingNetworkID: "ext_net", RouterID: "r1"}); !errors.Is(err, ErrInvalidRouterRequest) {
			t.Fatalf("expected ErrInvalidRouterRequest for network mismatch, got %v", err)
		}
	})

	t.Run("explicit ip validation", func(t *testing.T) {
		store, _, _, service := newTestService()
		seedExternalNetwork(store)
		store.routers["r1"] = networkkit.Router{ID: "r1", ProjectID: "p1", ExternalNetworkID: "ext_net"}
		base := networkkit.CreateFloatingIPRequest{ProjectID: "p1", FloatingNetworkID: "ext_net", RouterID: "r1"}
		for _, ip := range []string{"not-an-ip", "198.51.100.1", "203.0.113.1"} {
			req := base
			req.FloatingIP = ip
			if _, err := service.CreateFloatingIP(ctx, req); !errors.Is(err, ErrInvalidRouterRequest) {
				t.Fatalf("expected ErrInvalidRouterRequest for %q, got %v", ip, err)
			}
		}
		store.floatingIPs["f1"] = networkkit.FloatingIP{ID: "f1", FloatingNetworkID: "ext_net", FloatingIP: "203.0.113.40"}
		dup := base
		dup.FloatingIP = "203.0.113.40"
		if _, err := service.CreateFloatingIP(ctx, dup); !errors.Is(err, ErrInvalidRouterRequest) {
			t.Fatalf("expected duplicate error, got %v", err)
		}
		store.listFips = errors.New("query failed")
		if _, err := service.CreateFloatingIP(ctx, dup); err == nil {
			t.Fatalf("expected list error")
		}
	})

	t.Run("port validation", func(t *testing.T) {
		store, _, _, service := newTestService()
		seedExternalNetwork(store)
		store.routers["r1"] = networkkit.Router{ID: "r1", ProjectID: "p1", ExternalNetworkID: "ext_net"}
		base := networkkit.CreateFloatingIPRequest{ProjectID: "p1", FloatingNetworkID: "ext_net", RouterID: "r1", PortID: "port_1"}
		if _, err := service.CreateFloatingIP(ctx, base); !errors.Is(err, ErrPortNotFound) {
			t.Fatalf("expected ErrPortNotFound, got %v", err)
		}
		store.ports["port_1"] = networkkit.Port{ID: "port_1", ProjectID: "p2"}
		if _, err := service.CreateFloatingIP(ctx, base); !errors.Is(err, ErrPortNotFound) {
			t.Fatalf("expected ErrPortNotFound for other project, got %v", err)
		}
		store.ports["port_1"] = networkkit.Port{ID: "port_1", ProjectID: "p1"}
		if _, err := service.CreateFloatingIP(ctx, base); !errors.Is(err, ErrInvalidRouterRequest) {
			t.Fatalf("expected ErrInvalidRouterRequest for port without fixed ip, got %v", err)
		}
	})

	t.Run("driver failures", func(t *testing.T) {
		store, driver, _, service := newTestService()
		seedExternalNetwork(store)
		seedNetwork(store, "net_1", "p1")
		seedSubnet(store, "sub_1", "net_1", "10.0.0.0/24", "10.0.0.1")
		store.routers["r1"] = networkkit.Router{ID: "r1", ProjectID: "p1", ExternalNetworkID: "ext_net"}
		base := networkkit.CreateFloatingIPRequest{ProjectID: "p1", FloatingNetworkID: "ext_net", RouterID: "r1"}
		driver.createFipErr = ports.ErrBackendUnavailable
		if _, err := service.CreateFloatingIP(ctx, base); !errors.Is(err, ErrBackendUnavailable) {
			t.Fatalf("expected ErrBackendUnavailable, got %v", err)
		}
		driver.createFipErr = nil
		store.ports["port_1"] = networkkit.Port{ID: "port_1", ProjectID: "p1", FixedIPs: []networkkit.FixedIP{{SubnetID: "sub_1", IPAddress: "10.0.0.2"}}}
		withPort := base
		withPort.PortID = "port_1"
		driver.createFipErr = errors.New("nat create failed")
		if _, err := service.CreateFloatingIP(ctx, withPort); err == nil {
			t.Fatalf("expected driver error")
		}
	})

	t.Run("store failure rolls back", func(t *testing.T) {
		store, driver, _, service := newTestService()
		seedExternalNetwork(store)
		store.routers["r1"] = networkkit.Router{ID: "r1", ProjectID: "p1", ExternalNetworkID: "ext_net"}
		store.saveFipErr = errors.New("insert failed")
		if _, err := service.CreateFloatingIP(ctx, networkkit.CreateFloatingIPRequest{ProjectID: "p1", FloatingNetworkID: "ext_net", RouterID: "r1"}); err == nil {
			t.Fatalf("expected store error")
		}
		if !containsString(driver.calls, "delete-floating-ip") {
			t.Fatalf("expected rollback delete, got %v", driver.calls)
		}
	})
}

func TestGetAndDeleteFloatingIPErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("get", func(t *testing.T) {
		store, _, _, service := newTestService()
		if _, err := service.GetFloatingIP(ctx, "missing"); !errors.Is(err, ErrFloatingIPNotFound) {
			t.Fatalf("expected ErrFloatingIPNotFound, got %v", err)
		}
		store.getFipErr = errors.New("db down")
		if _, err := service.GetFloatingIP(ctx, "any"); err == nil {
			t.Fatalf("expected store error")
		}
		store.getFipErr = nil
		store.listFips = errors.New("query failed")
		if _, err := service.ListFloatingIPs(ctx, ""); err == nil {
			t.Fatalf("expected list error")
		}
	})

	t.Run("delete missing", func(t *testing.T) {
		_, _, _, service := newTestService()
		if err := service.DeleteFloatingIP(ctx, "missing"); !errors.Is(err, ErrFloatingIPNotFound) {
			t.Fatalf("expected ErrFloatingIPNotFound, got %v", err)
		}
	})

	t.Run("delete router missing", func(t *testing.T) {
		store, _, _, service := newTestService()
		store.floatingIPs["f1"] = networkkit.FloatingIP{ID: "f1", RouterID: "r1"}
		if err := service.DeleteFloatingIP(ctx, "f1"); !errors.Is(err, ErrRouterNotFound) {
			t.Fatalf("expected ErrRouterNotFound, got %v", err)
		}
	})

	t.Run("delete driver failure", func(t *testing.T) {
		store, driver, _, service := newTestService()
		store.routers["r1"] = networkkit.Router{ID: "r1"}
		store.floatingIPs["f1"] = networkkit.FloatingIP{ID: "f1", RouterID: "r1"}
		driver.deleteFipErr = ports.ErrBackendUnavailable
		if err := service.DeleteFloatingIP(ctx, "f1"); !errors.Is(err, ErrBackendUnavailable) {
			t.Fatalf("expected ErrBackendUnavailable, got %v", err)
		}
		driver.deleteFipErr = errors.New("nat delete failed")
		if err := service.DeleteFloatingIP(ctx, "f1"); err == nil {
			t.Fatalf("expected driver error")
		}
	})

	t.Run("delete store failure", func(t *testing.T) {
		store, _, _, service := newTestService()
		store.routers["r1"] = networkkit.Router{ID: "r1"}
		store.floatingIPs["f1"] = networkkit.FloatingIP{ID: "f1", RouterID: "r1"}
		store.deleteFip = errors.New("delete failed")
		if err := service.DeleteFloatingIP(ctx, "f1"); err == nil {
			t.Fatalf("expected store error")
		}
	})
}
