package ovn

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	networkkit "github.com/horizon/orion/libs/go/kit/network"
	"github.com/horizon/orion/services/orion-network/internal/ports"
	"github.com/ovn-org/libovsdb/cache"
	libovsdbclient "github.com/ovn-org/libovsdb/client"
	"github.com/ovn-org/libovsdb/model"
	"github.com/ovn-org/libovsdb/ovsdb"
)

type fakeConditional struct {
	client    *fakeClient
	predicate reflect.Value
}

func (c *fakeConditional) List(ctx context.Context, result interface{}) error {
	return c.client.list(ctx, result, c.predicate)
}

func (c *fakeConditional) Mutate(model.Model, ...model.Mutation) ([]ovsdb.Operation, error) {
	if c.client.mutateErr != nil {
		return nil, c.client.mutateErr
	}
	return []ovsdb.Operation{{Op: ovsdb.OperationMutate}}, nil
}

func (c *fakeConditional) Update(model.Model, ...interface{}) ([]ovsdb.Operation, error) {
	if c.client.updateErr != nil {
		return nil, c.client.updateErr
	}
	return []ovsdb.Operation{{Op: ovsdb.OperationUpdate}}, nil
}

func (c *fakeConditional) Delete() ([]ovsdb.Operation, error) {
	if c.client.deleteErr != nil {
		return nil, c.client.deleteErr
	}
	return []ovsdb.Operation{{Op: ovsdb.OperationDelete}}, nil
}

func (c *fakeConditional) Wait(ovsdb.WaitCondition, *int, model.Model, ...interface{}) ([]ovsdb.Operation, error) {
	return nil, nil
}

type fakeClient struct {
	connected bool

	getFn func(model.Model) error

	createErr    error
	updateErr    error
	mutateErr    error
	deleteErr    error
	listErr      error
	transactErr  error
	transactHook func(ops []ovsdb.Operation) error

	tables   map[reflect.Type][]reflect.Value
	ops      []ovsdb.Operation
	transact int
}

func newFakeClient() *fakeClient {
	return &fakeClient{connected: true, tables: map[reflect.Type][]reflect.Value{}}
}

func (c *fakeClient) seed(items ...interface{}) *fakeClient {
	for _, item := range items {
		value := reflect.ValueOf(item)
		c.tables[value.Type()] = append(c.tables[value.Type()], value)
	}
	return c
}

func (c *fakeClient) Connect(context.Context) error         { c.connected = true; return nil }
func (c *fakeClient) Disconnect()                           { c.connected = false }
func (c *fakeClient) Close()                                {}
func (c *fakeClient) Schema() ovsdb.DatabaseSchema          { return ovsdb.DatabaseSchema{} }
func (c *fakeClient) Cache() *cache.TableCache              { return nil }
func (c *fakeClient) UpdateEndpoints([]string)              {}
func (c *fakeClient) SetOption(libovsdbclient.Option) error { return nil }
func (c *fakeClient) Connected() bool                       { return c.connected }
func (c *fakeClient) DisconnectNotify() chan struct{}       { return make(chan struct{}) }
func (c *fakeClient) Echo(context.Context) error            { return nil }
func (c *fakeClient) CurrentEndpoint() string               { return "unix:/fake" }
func (c *fakeClient) Monitor(context.Context, *libovsdbclient.Monitor) (libovsdbclient.MonitorCookie, error) {
	return libovsdbclient.MonitorCookie{}, nil
}
func (c *fakeClient) MonitorAll(context.Context) (libovsdbclient.MonitorCookie, error) {
	return libovsdbclient.MonitorCookie{}, nil
}
func (c *fakeClient) MonitorCancel(context.Context, libovsdbclient.MonitorCookie) error {
	return nil
}
func (c *fakeClient) NewMonitor(...libovsdbclient.MonitorOption) *libovsdbclient.Monitor {
	return nil
}

func (c *fakeClient) Transact(_ context.Context, ops ...ovsdb.Operation) ([]ovsdb.OperationResult, error) {
	c.transact++
	c.ops = append(c.ops, ops...)
	if c.transactHook != nil {
		if err := c.transactHook(ops); err != nil {
			return nil, err
		}
	}
	if c.transactErr != nil {
		return nil, c.transactErr
	}
	return make([]ovsdb.OperationResult, len(ops)), nil
}

func (c *fakeClient) Get(_ context.Context, target model.Model) error {
	if c.getFn != nil {
		return c.getFn(target)
	}
	value := reflect.ValueOf(target)
	if value.Kind() != reflect.Ptr || value.IsNil() {
		return libovsdbclient.ErrNotFound
	}
	elem := value.Elem()
	rows := c.tables[elem.Type()]
	if len(rows) == 0 {
		return libovsdbclient.ErrNotFound
	}
	elem.Set(rows[0])
	return nil
}

func (c *fakeClient) Create(models ...model.Model) ([]ovsdb.Operation, error) {
	if c.createErr != nil {
		return nil, c.createErr
	}
	ops := make([]ovsdb.Operation, 0, len(models))
	for range models {
		ops = append(ops, ovsdb.Operation{Op: ovsdb.OperationInsert})
	}
	return ops, nil
}

func (c *fakeClient) Where(...model.Model) libovsdbclient.ConditionalAPI {
	return &fakeConditional{client: c}
}

func (c *fakeClient) WhereAny(model.Model, ...model.Condition) libovsdbclient.ConditionalAPI {
	return &fakeConditional{client: c}
}

func (c *fakeClient) WhereAll(model.Model, ...model.Condition) libovsdbclient.ConditionalAPI {
	return &fakeConditional{client: c}
}

func (c *fakeClient) WhereCache(predicate interface{}) libovsdbclient.ConditionalAPI {
	return &fakeConditional{client: c, predicate: reflect.ValueOf(predicate)}
}

func (c *fakeClient) List(ctx context.Context, result interface{}) error {
	return c.list(ctx, result, reflect.Value{})
}

func (c *fakeClient) list(_ context.Context, result interface{}, predicate reflect.Value) error {
	if c.listErr != nil {
		return c.listErr
	}
	slice := reflect.ValueOf(result)
	if slice.Kind() != reflect.Ptr || slice.Elem().Kind() != reflect.Slice {
		return fmt.Errorf("fake client list requires a pointer to slice, got %T", result)
	}
	target := slice.Elem()
	elemType := target.Type().Elem()
	rows := c.tables[elemType]
	out := reflect.MakeSlice(target.Type(), 0, len(rows))
	for _, row := range rows {
		if predicate.IsValid() {
			pointer := reflect.New(elemType)
			pointer.Elem().Set(row)
			matched := predicate.Call([]reflect.Value{pointer})
			if len(matched) != 1 || !matched[0].Bool() {
				continue
			}
		}
		out = reflect.Append(out, row)
	}
	target.Set(out)
	return nil
}

func fakeDriver(client *fakeClient) *Driver {
	return &Driver{nbDB: "unix:/fake", client: client}
}

var errBackend = errors.New("ovn operation failed")

func TestNewAndEndpoint(t *testing.T) {
	if got := New("  unix:/custom.sock  ").endpoint(); got != "unix:/custom.sock" {
		t.Fatalf("unexpected endpoint: %q", got)
	}
	if got := New("").endpoint(); got != defaultNBAddress {
		t.Fatalf("expected default endpoint, got %q", got)
	}
}

func TestCreateLogicalSwitch(t *testing.T) {
	network := networkkit.Network{ID: "net_1", ProjectID: "p1", Name: "private"}

	t.Run("creates new switch", func(t *testing.T) {
		client := newFakeClient()
		if err := fakeDriver(client).CreateLogicalSwitch(network); err != nil {
			t.Fatalf("create logical switch: %v", err)
		}
		if client.transact != 1 || len(client.ops) != 1 || client.ops[0].Op != ovsdb.OperationInsert {
			t.Fatalf("unexpected operations: %+v", client.ops)
		}
	})

	t.Run("updates existing switch", func(t *testing.T) {
		client := newFakeClient().seed(logicalSwitch{Name: "net_1"})
		if err := fakeDriver(client).CreateLogicalSwitch(network); err != nil {
			t.Fatalf("update logical switch: %v", err)
		}
		if len(client.ops) != 1 || client.ops[0].Op != ovsdb.OperationUpdate {
			t.Fatalf("unexpected operations: %+v", client.ops)
		}
	})

	t.Run("get failure", func(t *testing.T) {
		client := newFakeClient()
		client.getFn = func(model.Model) error { return errBackend }
		if err := fakeDriver(client).CreateLogicalSwitch(network); !errors.Is(err, errBackend) {
			t.Fatalf("expected get error, got %v", err)
		}
	})

	t.Run("create failure", func(t *testing.T) {
		client := newFakeClient()
		client.createErr = errBackend
		if err := fakeDriver(client).CreateLogicalSwitch(network); !errors.Is(err, errBackend) {
			t.Fatalf("expected create error, got %v", err)
		}
	})

	t.Run("update failure", func(t *testing.T) {
		client := newFakeClient().seed(logicalSwitch{Name: "net_1"})
		client.updateErr = errBackend
		if err := fakeDriver(client).CreateLogicalSwitch(network); !errors.Is(err, errBackend) {
			t.Fatalf("expected update error, got %v", err)
		}
	})

	t.Run("transact failure", func(t *testing.T) {
		client := newFakeClient()
		client.transactErr = errBackend
		if err := fakeDriver(client).CreateLogicalSwitch(network); !errors.Is(err, errBackend) {
			t.Fatalf("expected transact error, got %v", err)
		}
	})
}

func TestDeleteLogicalSwitch(t *testing.T) {
	network := networkkit.Network{ID: "net_1"}

	t.Run("missing switch", func(t *testing.T) {
		client := newFakeClient()
		if err := fakeDriver(client).DeleteLogicalSwitch(network); err != nil {
			t.Fatalf("delete missing switch: %v", err)
		}
		if client.transact != 0 {
			t.Fatalf("expected no transaction")
		}
	})

	t.Run("deletes switch", func(t *testing.T) {
		client := newFakeClient().seed(logicalSwitch{Name: "net_1"})
		if err := fakeDriver(client).DeleteLogicalSwitch(network); err != nil {
			t.Fatalf("delete switch: %v", err)
		}
		if len(client.ops) != 1 || client.ops[0].Op != ovsdb.OperationDelete {
			t.Fatalf("unexpected operations: %+v", client.ops)
		}
	})

	t.Run("failures", func(t *testing.T) {
		client := newFakeClient()
		client.getFn = func(model.Model) error { return errBackend }
		if err := fakeDriver(client).DeleteLogicalSwitch(network); !errors.Is(err, errBackend) {
			t.Fatalf("expected get error, got %v", err)
		}

		client = newFakeClient().seed(logicalSwitch{Name: "net_1"})
		client.deleteErr = errBackend
		if err := fakeDriver(client).DeleteLogicalSwitch(network); !errors.Is(err, errBackend) {
			t.Fatalf("expected delete error, got %v", err)
		}

		client = newFakeClient().seed(logicalSwitch{Name: "net_1"})
		client.transactErr = errBackend
		if err := fakeDriver(client).DeleteLogicalSwitch(network); !errors.Is(err, errBackend) {
			t.Fatalf("expected transact error, got %v", err)
		}
	})
}

func TestCreateSubnet(t *testing.T) {
	subnet := networkkit.Subnet{ID: "sub_1", CIDR: "10.0.0.0/24", NetworkID: "net_1", GatewayIP: "10.0.0.1", EnableDHCP: true}

	t.Run("success", func(t *testing.T) {
		client := newFakeClient()
		client.getFn = func(model.Model) error { return nil }
		uuid, err := fakeDriver(client).CreateSubnet(networkkit.Network{}, subnet)
		if err != nil || uuid != "dhcp_sub_1" {
			t.Fatalf("create subnet: %q %v", uuid, err)
		}
	})

	t.Run("failures", func(t *testing.T) {
		client := newFakeClient()
		client.createErr = errBackend
		if _, err := fakeDriver(client).CreateSubnet(networkkit.Network{}, subnet); !errors.Is(err, errBackend) {
			t.Fatalf("expected create error, got %v", err)
		}

		client = newFakeClient()
		client.transactErr = errBackend
		if _, err := fakeDriver(client).CreateSubnet(networkkit.Network{}, subnet); !errors.Is(err, errBackend) {
			t.Fatalf("expected transact error, got %v", err)
		}

		client = newFakeClient()
		client.getFn = func(model.Model) error { return errBackend }
		if _, err := fakeDriver(client).CreateSubnet(networkkit.Network{}, subnet); !errors.Is(err, errBackend) {
			t.Fatalf("expected get error, got %v", err)
		}
	})
}

func TestCreateLogicalSwitchPort(t *testing.T) {
	network := networkkit.Network{ID: "net_1"}
	subnet := networkkit.Subnet{ID: "sub_1", EnableDHCP: true, DHCPOptionsUUID: "dhcp-1"}
	port := networkkit.Port{ID: "port_1", MACAddress: "fa:16:3e:00:00:01", FixedIPs: []networkkit.FixedIP{{SubnetID: "sub_1", IPAddress: "10.0.0.2"}}}

	t.Run("creates port", func(t *testing.T) {
		client := newFakeClient().seed(logicalSwitch{Name: "net_1"})
		if err := fakeDriver(client).CreateLogicalSwitchPort(network, subnet, port); err != nil {
			t.Fatalf("create port: %v", err)
		}
		if len(client.ops) != 2 || client.ops[0].Op != ovsdb.OperationInsert || client.ops[1].Op != ovsdb.OperationMutate {
			t.Fatalf("unexpected operations: %+v", client.ops)
		}
	})

	t.Run("updates existing port", func(t *testing.T) {
		client := newFakeClient().seed(logicalSwitch{Name: "net_1"}, logicalSwitchPort{Name: "port_1"})
		if err := fakeDriver(client).CreateLogicalSwitchPort(network, subnet, port); err != nil {
			t.Fatalf("update port: %v", err)
		}
		if len(client.ops) != 1 || client.ops[0].Op != ovsdb.OperationUpdate {
			t.Fatalf("unexpected operations: %+v", client.ops)
		}
	})

	t.Run("switch missing", func(t *testing.T) {
		client := newFakeClient()
		if err := fakeDriver(client).CreateLogicalSwitchPort(network, subnet, port); !errors.Is(err, libovsdbclient.ErrNotFound) {
			t.Fatalf("expected not found, got %v", err)
		}
	})

	t.Run("port lookup failure", func(t *testing.T) {
		client := newFakeClient().seed(logicalSwitch{Name: "net_1"})
		client.getFn = func(m model.Model) error {
			if _, ok := m.(*logicalSwitch); ok {
				return nil
			}
			return errBackend
		}
		if err := fakeDriver(client).CreateLogicalSwitchPort(network, subnet, port); !errors.Is(err, errBackend) {
			t.Fatalf("expected lookup error, got %v", err)
		}
	})

	t.Run("create failure", func(t *testing.T) {
		client := newFakeClient().seed(logicalSwitch{Name: "net_1"})
		client.createErr = errBackend
		if err := fakeDriver(client).CreateLogicalSwitchPort(network, subnet, port); !errors.Is(err, errBackend) {
			t.Fatalf("expected create error, got %v", err)
		}
	})

	t.Run("mutate failure", func(t *testing.T) {
		client := newFakeClient().seed(logicalSwitch{Name: "net_1"})
		client.mutateErr = errBackend
		if err := fakeDriver(client).CreateLogicalSwitchPort(network, subnet, port); !errors.Is(err, errBackend) {
			t.Fatalf("expected mutate error, got %v", err)
		}
	})

	t.Run("update failure", func(t *testing.T) {
		client := newFakeClient().seed(logicalSwitch{Name: "net_1"}, logicalSwitchPort{Name: "port_1"})
		client.updateErr = errBackend
		if err := fakeDriver(client).CreateLogicalSwitchPort(network, subnet, port); !errors.Is(err, errBackend) {
			t.Fatalf("expected update error, got %v", err)
		}
	})

	t.Run("transact failure", func(t *testing.T) {
		client := newFakeClient().seed(logicalSwitch{Name: "net_1"})
		client.transactErr = errBackend
		if err := fakeDriver(client).CreateLogicalSwitchPort(network, subnet, port); !errors.Is(err, errBackend) {
			t.Fatalf("expected transact error, got %v", err)
		}
	})
}

func TestCreateRouter(t *testing.T) {
	router := networkkit.Router{ID: "r1", ProjectID: "p1", EnableSNAT: true, SNATExternalIP: "203.0.113.10"}

	t.Run("creates router without snat", func(t *testing.T) {
		client := newFakeClient()
		if err := fakeDriver(client).CreateRouter(networkkit.Router{ID: "r1"}); err != nil {
			t.Fatalf("create router: %v", err)
		}
		if len(client.ops) != 1 || client.ops[0].Op != ovsdb.OperationInsert {
			t.Fatalf("unexpected operations: %+v", client.ops)
		}
	})

	t.Run("creates router with snat", func(t *testing.T) {
		client := newFakeClient()
		client.getFn = func(m model.Model) error {
			if _, ok := m.(*logicalRouter); ok {
				return nil
			}
			return libovsdbclient.ErrNotFound
		}
		if err := fakeDriver(client).CreateRouter(router); err != nil {
			t.Fatalf("create router with snat: %v", err)
		}
		if len(client.ops) != 3 {
			t.Fatalf("expected create router, create nat and mutate, got %+v", client.ops)
		}
	})

	t.Run("updates existing router", func(t *testing.T) {
		client := newFakeClient().seed(logicalRouter{Name: "r1"})
		client.getFn = func(m model.Model) error {
			if _, ok := m.(*logicalRouter); ok {
				return nil
			}
			return libovsdbclient.ErrNotFound
		}
		if err := fakeDriver(client).CreateRouter(router); err != nil {
			t.Fatalf("update router: %v", err)
		}
		if client.ops[0].Op != ovsdb.OperationUpdate {
			t.Fatalf("expected update operation, got %+v", client.ops)
		}
	})

	t.Run("existing snat is kept", func(t *testing.T) {
		client := newFakeClient().seed(
			logicalRouter{Name: "r1"},
			nat{ExternalIDs: map[string]string{"orion_router_id": "r1"}, Type: "snat"},
		)
		client.getFn = func(m model.Model) error {
			if _, ok := m.(*logicalRouter); ok {
				return nil
			}
			return libovsdbclient.ErrNotFound
		}
		if err := fakeDriver(client).CreateRouter(router); err != nil {
			t.Fatalf("create router: %v", err)
		}
	})

	t.Run("failures", func(t *testing.T) {
		client := newFakeClient()
		client.getFn = func(model.Model) error { return errBackend }
		if err := fakeDriver(client).CreateRouter(router); !errors.Is(err, errBackend) {
			t.Fatalf("expected get error, got %v", err)
		}

		client = newFakeClient()
		client.createErr = errBackend
		if err := fakeDriver(client).CreateRouter(networkkit.Router{ID: "r1"}); !errors.Is(err, errBackend) {
			t.Fatalf("expected create error, got %v", err)
		}

		client = newFakeClient()
		client.transactErr = errBackend
		if err := fakeDriver(client).CreateRouter(networkkit.Router{ID: "r1"}); !errors.Is(err, errBackend) {
			t.Fatalf("expected transact error, got %v", err)
		}

		client = newFakeClient().seed(logicalRouter{Name: "r1"})
		client.updateErr = errBackend
		if err := fakeDriver(client).CreateRouter(networkkit.Router{ID: "r1"}); !errors.Is(err, errBackend) {
			t.Fatalf("expected update error, got %v", err)
		}
	})

	t.Run("snat failures", func(t *testing.T) {
		client := newFakeClient()
		client.getFn = func(m model.Model) error {
			if _, ok := m.(*logicalRouter); ok {
				return errBackend
			}
			return libovsdbclient.ErrNotFound
		}
		if err := fakeDriver(client).CreateRouter(router); !errors.Is(err, errBackend) {
			t.Fatalf("expected get error, got %v", err)
		}

		client = newFakeClient()
		client.getFn = func(m model.Model) error {
			if _, ok := m.(*logicalRouter); ok {
				return nil
			}
			return libovsdbclient.ErrNotFound
		}
		client.listErr = errBackend
		if err := fakeDriver(client).CreateRouter(router); !errors.Is(err, errBackend) {
			t.Fatalf("expected list error, got %v", err)
		}

		client = newFakeClient()
		client.getFn = func(m model.Model) error {
			if _, ok := m.(*logicalRouter); ok {
				return nil
			}
			return libovsdbclient.ErrNotFound
		}
		client.mutateErr = errBackend
		if err := fakeDriver(client).CreateRouter(router); !errors.Is(err, errBackend) {
			t.Fatalf("expected mutate error, got %v", err)
		}
	})
}

func TestDeleteRouter(t *testing.T) {
	router := networkkit.Router{ID: "r1"}

	t.Run("missing router", func(t *testing.T) {
		client := newFakeClient()
		if err := fakeDriver(client).DeleteRouter(router); err != nil {
			t.Fatalf("delete missing router: %v", err)
		}
	})

	t.Run("deletes router and nat rows", func(t *testing.T) {
		client := newFakeClient().seed(
			logicalRouter{Name: "r1"},
			nat{ExternalIDs: map[string]string{"orion_router_id": "r1"}},
			nat{ExternalIDs: map[string]string{"orion_router_id": "r2"}},
		)
		if err := fakeDriver(client).DeleteRouter(router); err != nil {
			t.Fatalf("delete router: %v", err)
		}
		if len(client.ops) != 2 || client.ops[0].Op != ovsdb.OperationDelete || client.ops[1].Op != ovsdb.OperationDelete {
			t.Fatalf("unexpected operations: %+v", client.ops)
		}
	})

	t.Run("failures", func(t *testing.T) {
		client := newFakeClient()
		client.getFn = func(model.Model) error { return errBackend }
		if err := fakeDriver(client).DeleteRouter(router); !errors.Is(err, errBackend) {
			t.Fatalf("expected get error, got %v", err)
		}

		client = newFakeClient().seed(logicalRouter{Name: "r1"})
		client.listErr = errBackend
		if err := fakeDriver(client).DeleteRouter(router); !errors.Is(err, errBackend) {
			t.Fatalf("expected list error, got %v", err)
		}

		client = newFakeClient().seed(logicalRouter{Name: "r1"})
		client.deleteErr = errBackend
		if err := fakeDriver(client).DeleteRouter(router); !errors.Is(err, errBackend) {
			t.Fatalf("expected delete error, got %v", err)
		}

		client = newFakeClient().seed(logicalRouter{Name: "r1"})
		client.transactErr = errBackend
		if err := fakeDriver(client).DeleteRouter(router); !errors.Is(err, errBackend) {
			t.Fatalf("expected transact error, got %v", err)
		}
	})
}

func TestAddRouterInterface(t *testing.T) {
	router := networkkit.Router{ID: "r1"}
	subnet := networkkit.Subnet{ID: "sub_1", CIDR: "10.0.0.0/24"}
	port := networkkit.Port{ID: "port_1", MACAddress: "fa:16:3e:00:00:01", FixedIPs: []networkkit.FixedIP{{IPAddress: "10.0.0.2"}}}

	t.Run("success", func(t *testing.T) {
		client := newFakeClient().seed(logicalRouter{Name: "r1"}, logicalSwitchPort{Name: "port_1"})
		client.getFn = func(m model.Model) error {
			switch m.(type) {
			case *logicalRouter:
				return nil
			case *logicalSwitchPort:
				return nil
			}
			return libovsdbclient.ErrNotFound
		}
		if err := fakeDriver(client).AddRouterInterface(router, subnet, port); err != nil {
			t.Fatalf("add router interface: %v", err)
		}
		if len(client.ops) != 3 {
			t.Fatalf("expected create, update and mutate ops, got %+v", client.ops)
		}
	})

	t.Run("existing router port", func(t *testing.T) {
		client := newFakeClient()
		client.getFn = func(m model.Model) error {
			switch m.(type) {
			case *logicalRouter:
				return nil
			case *logicalRouterPort:
				return nil
			}
			return libovsdbclient.ErrNotFound
		}
		if err := fakeDriver(client).AddRouterInterface(router, subnet, port); err != nil {
			t.Fatalf("add router interface: %v", err)
		}
		if client.transact != 0 {
			t.Fatalf("expected no transaction")
		}
	})

	t.Run("missing fixed ip", func(t *testing.T) {
		client := newFakeClient()
		client.getFn = func(model.Model) error { return nil }
		if err := fakeDriver(client).AddRouterInterface(router, subnet, networkkit.Port{ID: "port_1"}); err == nil {
			t.Fatalf("expected fixed ip error")
		}
	})

	t.Run("failures", func(t *testing.T) {
		client := newFakeClient()
		client.getFn = func(model.Model) error { return errBackend }
		if err := fakeDriver(client).AddRouterInterface(router, subnet, port); !errors.Is(err, errBackend) {
			t.Fatalf("expected router get error, got %v", err)
		}

		client = newFakeClient()
		client.getFn = func(m model.Model) error {
			if _, ok := m.(*logicalRouter); ok {
				return nil
			}
			if _, ok := m.(*logicalRouterPort); ok {
				return errBackend
			}
			return libovsdbclient.ErrNotFound
		}
		if err := fakeDriver(client).AddRouterInterface(router, subnet, port); !errors.Is(err, errBackend) {
			t.Fatalf("expected router port get error, got %v", err)
		}

		client = newFakeClient()
		client.getFn = func(m model.Model) error {
			switch m.(type) {
			case *logicalRouter:
				return nil
			case *logicalSwitchPort:
				return errBackend
			}
			return libovsdbclient.ErrNotFound
		}
		if err := fakeDriver(client).AddRouterInterface(router, subnet, port); !errors.Is(err, errBackend) {
			t.Fatalf("expected switch port get error, got %v", err)
		}

		for name, inject := range map[string]func(*fakeClient){
			"create":   func(c *fakeClient) { c.createErr = errBackend },
			"update":   func(c *fakeClient) { c.updateErr = errBackend },
			"mutate":   func(c *fakeClient) { c.mutateErr = errBackend },
			"transact": func(c *fakeClient) { c.transactErr = errBackend },
		} {
			client := newFakeClient()
			client.getFn = func(m model.Model) error {
				switch m.(type) {
				case *logicalRouter, *logicalSwitchPort:
					return nil
				}
				return libovsdbclient.ErrNotFound
			}
			inject(client)
			if err := fakeDriver(client).AddRouterInterface(router, subnet, port); !errors.Is(err, errBackend) {
				t.Fatalf("%s: expected error, got %v", name, err)
			}
		}
	})
}

func TestRemoveRouterInterface(t *testing.T) {
	router := networkkit.Router{ID: "r1"}
	item := networkkit.RouterInterface{PortID: "port_1", SubnetID: "sub_1"}

	t.Run("deletes port and router port", func(t *testing.T) {
		client := newFakeClient().seed(
			logicalRouter{Name: "r1"},
			logicalSwitchPort{Name: "port_1"},
			logicalRouterPort{Name: "orion-lrp-r1-port_1", UUID: "lrp_1"},
		)
		client.getFn = func(m model.Model) error {
			switch m.(type) {
			case *logicalRouter, *logicalSwitchPort, *logicalRouterPort:
				return nil
			}
			return libovsdbclient.ErrNotFound
		}
		if err := fakeDriver(client).RemoveRouterInterface(router, item); err != nil {
			t.Fatalf("remove router interface: %v", err)
		}
		if len(client.ops) != 3 {
			t.Fatalf("expected update, delete and mutate ops, got %+v", client.ops)
		}
	})

	t.Run("missing children", func(t *testing.T) {
		client := newFakeClient()
		client.getFn = func(m model.Model) error {
			if _, ok := m.(*logicalRouter); ok {
				return nil
			}
			return libovsdbclient.ErrNotFound
		}
		if err := fakeDriver(client).RemoveRouterInterface(router, item); err != nil {
			t.Fatalf("remove router interface: %v", err)
		}
		if client.transact != 0 {
			t.Fatalf("expected no transaction")
		}
	})

	t.Run("failures", func(t *testing.T) {
		client := newFakeClient()
		client.getFn = func(model.Model) error { return errBackend }
		if err := fakeDriver(client).RemoveRouterInterface(router, item); !errors.Is(err, errBackend) {
			t.Fatalf("expected router get error, got %v", err)
		}

		client = newFakeClient()
		client.getFn = func(m model.Model) error {
			if _, ok := m.(*logicalRouter); ok {
				return nil
			}
			return errBackend
		}
		if err := fakeDriver(client).RemoveRouterInterface(router, item); !errors.Is(err, errBackend) {
			t.Fatalf("expected port get error, got %v", err)
		}

		client = newFakeClient()
		client.getFn = func(m model.Model) error {
			if _, ok := m.(*logicalRouter); ok {
				return nil
			}
			if _, ok := m.(*logicalSwitchPort); ok {
				return nil
			}
			return errBackend
		}
		if err := fakeDriver(client).RemoveRouterInterface(router, item); !errors.Is(err, errBackend) {
			t.Fatalf("expected router port get error, got %v", err)
		}

		for name, inject := range map[string]func(*fakeClient){
			"update":   func(c *fakeClient) { c.updateErr = errBackend },
			"delete":   func(c *fakeClient) { c.deleteErr = errBackend },
			"mutate":   func(c *fakeClient) { c.mutateErr = errBackend },
			"transact": func(c *fakeClient) { c.transactErr = errBackend },
		} {
			client := newFakeClient()
			client.getFn = func(m model.Model) error {
				switch m.(type) {
				case *logicalRouter, *logicalSwitchPort, *logicalRouterPort:
					return nil
				}
				return libovsdbclient.ErrNotFound
			}
			inject(client)
			if err := fakeDriver(client).RemoveRouterInterface(router, item); !errors.Is(err, errBackend) {
				t.Fatalf("%s: expected error, got %v", name, err)
			}
		}
	})
}

func TestCreateFloatingIP(t *testing.T) {
	router := networkkit.Router{ID: "r1"}
	item := networkkit.FloatingIP{ID: "f1", FixedIP: "10.0.0.2", FloatingIP: "203.0.113.10"}
	port := networkkit.Port{ID: "port_1"}

	t.Run("without port", func(t *testing.T) {
		client := newFakeClient()
		if err := fakeDriver(client).CreateFloatingIP(router, item, networkkit.Port{}); err != nil {
			t.Fatalf("create floating ip: %v", err)
		}
		if client.transact != 0 {
			t.Fatalf("expected no transaction")
		}
	})

	t.Run("with port", func(t *testing.T) {
		client := newFakeClient().seed(logicalRouter{Name: "r1"})
		client.getFn = func(m model.Model) error {
			if _, ok := m.(*logicalRouter); ok {
				return nil
			}
			return libovsdbclient.ErrNotFound
		}
		if err := fakeDriver(client).CreateFloatingIP(router, item, port); err != nil {
			t.Fatalf("create floating ip: %v", err)
		}
		if len(client.ops) != 2 {
			t.Fatalf("expected create and mutate ops, got %+v", client.ops)
		}
	})

	t.Run("failures", func(t *testing.T) {
		client := newFakeClient()
		client.getFn = func(model.Model) error { return errBackend }
		if err := fakeDriver(client).CreateFloatingIP(router, item, port); !errors.Is(err, errBackend) {
			t.Fatalf("expected get error, got %v", err)
		}

		for name, inject := range map[string]func(*fakeClient){
			"create":   func(c *fakeClient) { c.createErr = errBackend },
			"mutate":   func(c *fakeClient) { c.mutateErr = errBackend },
			"transact": func(c *fakeClient) { c.transactErr = errBackend },
		} {
			client := newFakeClient()
			client.getFn = func(m model.Model) error {
				if _, ok := m.(*logicalRouter); ok {
					return nil
				}
				return libovsdbclient.ErrNotFound
			}
			inject(client)
			if err := fakeDriver(client).CreateFloatingIP(router, item, port); !errors.Is(err, errBackend) {
				t.Fatalf("%s: expected error, got %v", name, err)
			}
		}
	})
}

func TestDeleteFloatingIP(t *testing.T) {
	router := networkkit.Router{ID: "r1"}
	item := networkkit.FloatingIP{ID: "f1"}

	t.Run("deletes nat", func(t *testing.T) {
		client := newFakeClient().seed(logicalRouter{Name: "r1"}, nat{UUID: "nat_f1"})
		client.getFn = func(m model.Model) error {
			switch m.(type) {
			case *logicalRouter, *nat:
				return nil
			}
			return libovsdbclient.ErrNotFound
		}
		if err := fakeDriver(client).DeleteFloatingIP(router, item); err != nil {
			t.Fatalf("delete floating ip: %v", err)
		}
		if len(client.ops) != 2 {
			t.Fatalf("expected delete and mutate ops, got %+v", client.ops)
		}
	})

	t.Run("missing nat", func(t *testing.T) {
		client := newFakeClient().seed(logicalRouter{Name: "r1"})
		client.getFn = func(m model.Model) error {
			if _, ok := m.(*logicalRouter); ok {
				return nil
			}
			return libovsdbclient.ErrNotFound
		}
		if err := fakeDriver(client).DeleteFloatingIP(router, item); err != nil {
			t.Fatalf("delete floating ip: %v", err)
		}
		if client.transact != 0 {
			t.Fatalf("expected no transaction")
		}
	})

	t.Run("failures", func(t *testing.T) {
		client := newFakeClient()
		client.getFn = func(model.Model) error { return errBackend }
		if err := fakeDriver(client).DeleteFloatingIP(router, item); !errors.Is(err, errBackend) {
			t.Fatalf("expected get error, got %v", err)
		}

		client = newFakeClient()
		client.getFn = func(m model.Model) error {
			if _, ok := m.(*logicalRouter); ok {
				return nil
			}
			return errBackend
		}
		if err := fakeDriver(client).DeleteFloatingIP(router, item); !errors.Is(err, errBackend) {
			t.Fatalf("expected nat get error, got %v", err)
		}

		for name, inject := range map[string]func(*fakeClient){
			"delete":   func(c *fakeClient) { c.deleteErr = errBackend },
			"mutate":   func(c *fakeClient) { c.mutateErr = errBackend },
			"transact": func(c *fakeClient) { c.transactErr = errBackend },
		} {
			client := newFakeClient()
			client.getFn = func(m model.Model) error {
				switch m.(type) {
				case *logicalRouter, *nat:
					return nil
				}
				return libovsdbclient.ErrNotFound
			}
			inject(client)
			if err := fakeDriver(client).DeleteFloatingIP(router, item); !errors.Is(err, errBackend) {
				t.Fatalf("%s: expected error, got %v", name, err)
			}
		}
	})
}

func TestApplySecurityGroups(t *testing.T) {
	network := networkkit.Network{ID: "net_1"}
	port := networkkit.Port{ID: "port_1"}
	rules := []networkkit.SecurityGroupRule{
		{ID: "sgr_1", Direction: "ingress", EtherType: "IPv4", Protocol: "tcp", PortMin: 22, PortMax: 22},
		{ID: "sgr_2", Direction: "egress", EtherType: "IPv6", RemoteCIDR: "2001:db8::/64"},
	}

	t.Run("applies acls", func(t *testing.T) {
		client := newFakeClient().seed(logicalSwitch{Name: "net_1"})
		client.getFn = func(m model.Model) error {
			if _, ok := m.(*logicalSwitch); ok {
				return nil
			}
			return libovsdbclient.ErrNotFound
		}
		if err := fakeDriver(client).ApplySecurityGroups(network, port, rules); err != nil {
			t.Fatalf("apply security groups: %v", err)
		}
		if len(client.ops) != 4 {
			t.Fatalf("expected default acl, two rule acls and update, got %+v", client.ops)
		}
	})

	t.Run("replaces existing acls", func(t *testing.T) {
		client := newFakeClient().seed(
			logicalSwitch{Name: "net_1", ACLs: []string{"acl_1"}},
			acl{UUID: "acl_1", ExternalIDs: map[string]string{"orion_port_id": "port_1"}},
		)
		client.getFn = func(m model.Model) error {
			if _, ok := m.(*logicalSwitch); ok {
				return nil
			}
			return libovsdbclient.ErrNotFound
		}
		if err := fakeDriver(client).ApplySecurityGroups(network, port, nil); err != nil {
			t.Fatalf("apply security groups: %v", err)
		}
		if len(client.ops) != 4 {
			t.Fatalf("expected delete, update, create and update ops, got %+v", client.ops)
		}
	})

	t.Run("failures", func(t *testing.T) {
		client := newFakeClient()
		client.getFn = func(model.Model) error { return errBackend }
		if err := fakeDriver(client).ApplySecurityGroups(network, port, rules); !errors.Is(err, errBackend) {
			t.Fatalf("expected switch get error, got %v", err)
		}

		client = newFakeClient().seed(logicalSwitch{Name: "net_1"})
		client.getFn = func(m model.Model) error {
			if _, ok := m.(*logicalSwitch); ok {
				return nil
			}
			return libovsdbclient.ErrNotFound
		}
		client.listErr = errBackend
		if err := fakeDriver(client).ApplySecurityGroups(network, port, rules); !errors.Is(err, errBackend) {
			t.Fatalf("expected acl list error, got %v", err)
		}

		for name, inject := range map[string]func(*fakeClient){
			"create":   func(c *fakeClient) { c.createErr = errBackend },
			"update":   func(c *fakeClient) { c.updateErr = errBackend },
			"transact": func(c *fakeClient) { c.transactErr = errBackend },
		} {
			client := newFakeClient().seed(logicalSwitch{Name: "net_1"})
			client.getFn = func(m model.Model) error {
				if _, ok := m.(*logicalSwitch); ok {
					return nil
				}
				return libovsdbclient.ErrNotFound
			}
			inject(client)
			if err := fakeDriver(client).ApplySecurityGroups(network, port, rules); !errors.Is(err, errBackend) {
				t.Fatalf("%s: expected error, got %v", name, err)
			}
		}
	})
}

func TestDeleteSecurityGroupBindings(t *testing.T) {
	t.Run("deletes acls from switches", func(t *testing.T) {
		client := newFakeClient().seed(
			logicalSwitch{Name: "net_1", ACLs: []string{"acl_1"}},
			logicalSwitch{Name: "net_2"},
			acl{UUID: "acl_1", ExternalIDs: map[string]string{"orion_port_id": "port_1"}},
		)
		if err := fakeDriver(client).DeleteSecurityGroupBindings("port_1"); err != nil {
			t.Fatalf("delete bindings: %v", err)
		}
		if len(client.ops) != 4 {
			t.Fatalf("expected delete and update ops per switch, got %+v", client.ops)
		}
	})

	t.Run("failures", func(t *testing.T) {
		client := newFakeClient()
		client.listErr = errBackend
		if err := fakeDriver(client).DeleteSecurityGroupBindings("port_1"); !errors.Is(err, errBackend) {
			t.Fatalf("expected list error, got %v", err)
		}

		client = newFakeClient().seed(
			logicalSwitch{Name: "net_1"},
			acl{UUID: "acl_1", ExternalIDs: map[string]string{"orion_port_id": "port_1"}},
		)
		client.deleteErr = errBackend
		if err := fakeDriver(client).DeleteSecurityGroupBindings("port_1"); !errors.Is(err, errBackend) {
			t.Fatalf("expected acl delete error, got %v", err)
		}
	})
}

func TestDeleteLogicalSwitchPortDriver(t *testing.T) {
	t.Run("missing port", func(t *testing.T) {
		client := newFakeClient()
		if err := fakeDriver(client).DeleteLogicalSwitchPort("port_1"); err != nil {
			t.Fatalf("delete missing port: %v", err)
		}
	})

	t.Run("deletes port and detaches switch", func(t *testing.T) {
		client := newFakeClient().seed(
			logicalSwitchPort{Name: "port_1", UUID: "lsp_1"},
			logicalSwitch{Name: "net_1", Ports: []string{"lsp_1"}},
		)
		if err := fakeDriver(client).DeleteLogicalSwitchPort("port_1"); err != nil {
			t.Fatalf("delete port: %v", err)
		}
		if len(client.ops) != 2 {
			t.Fatalf("expected mutate and delete ops, got %+v", client.ops)
		}
	})

	t.Run("failures", func(t *testing.T) {
		client := newFakeClient()
		client.getFn = func(model.Model) error { return errBackend }
		if err := fakeDriver(client).DeleteLogicalSwitchPort("port_1"); !errors.Is(err, errBackend) {
			t.Fatalf("expected get error, got %v", err)
		}

		client = newFakeClient().seed(logicalSwitchPort{Name: "port_1"})
		client.getFn = func(m model.Model) error {
			if _, ok := m.(*logicalSwitchPort); ok {
				return nil
			}
			return libovsdbclient.ErrNotFound
		}
		client.listErr = nil
		client.listErr = errBackend
		if err := fakeDriver(client).DeleteLogicalSwitchPort("port_1"); !errors.Is(err, errBackend) {
			t.Fatalf("expected switch list error, got %v", err)
		}

		client = newFakeClient().seed(logicalSwitchPort{Name: "port_1"})
		client.getFn = func(m model.Model) error {
			if _, ok := m.(*logicalSwitchPort); ok {
				return nil
			}
			return libovsdbclient.ErrNotFound
		}
		client.deleteErr = errBackend
		if err := fakeDriver(client).DeleteLogicalSwitchPort("port_1"); !errors.Is(err, errBackend) {
			t.Fatalf("expected delete error, got %v", err)
		}

		client = newFakeClient().seed(logicalSwitchPort{Name: "port_1"})
		client.getFn = func(m model.Model) error {
			if _, ok := m.(*logicalSwitchPort); ok {
				return nil
			}
			return libovsdbclient.ErrNotFound
		}
		client.transactErr = errBackend
		if err := fakeDriver(client).DeleteLogicalSwitchPort("port_1"); !errors.Is(err, errBackend) {
			t.Fatalf("expected transact error, got %v", err)
		}
	})
}

func TestGetLogicalSwitchPortUp(t *testing.T) {
	up := true
	down := false

	t.Run("up", func(t *testing.T) {
		client := newFakeClient()
		client.getFn = func(m model.Model) error {
			if value, ok := m.(*logicalSwitchPort); ok {
				value.Up = &up
				return nil
			}
			return libovsdbclient.ErrNotFound
		}
		state, err := fakeDriver(client).GetLogicalSwitchPortUp("port_1")
		if err != nil || !state {
			t.Fatalf("expected up state, got %v %v", state, err)
		}
	})

	t.Run("down", func(t *testing.T) {
		client := newFakeClient()
		client.getFn = func(m model.Model) error {
			if value, ok := m.(*logicalSwitchPort); ok {
				value.Up = &down
				return nil
			}
			return libovsdbclient.ErrNotFound
		}
		state, err := fakeDriver(client).GetLogicalSwitchPortUp("port_1")
		if err != nil || state {
			t.Fatalf("expected down state, got %v %v", state, err)
		}
	})

	t.Run("unknown state", func(t *testing.T) {
		client := newFakeClient()
		client.getFn = func(model.Model) error { return nil }
		state, err := fakeDriver(client).GetLogicalSwitchPortUp("port_1")
		if err != nil || state {
			t.Fatalf("expected unknown state, got %v %v", state, err)
		}
	})

	t.Run("failure", func(t *testing.T) {
		client := newFakeClient()
		client.getFn = func(model.Model) error { return errBackend }
		if _, err := fakeDriver(client).GetLogicalSwitchPortUp("port_1"); !errors.Is(err, errBackend) {
			t.Fatalf("expected get error, got %v", err)
		}
	})
}

func TestEnsureClientUnavailableBackend(t *testing.T) {
	driver := New("unix:/tmp/opencode/orion-missing-ovn.sock")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- driver.CreateLogicalSwitch(networkkit.Network{ID: "net_1"})
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ports.ErrBackendUnavailable) {
			t.Fatalf("expected ErrBackendUnavailable, got %v", err)
		}
	case <-ctx.Done():
		t.Fatalf("ensureClient did not fail within timeout")
	}
}

func TestSecurityRuleMatch(t *testing.T) {
	cases := []struct {
		name string
		rule networkkit.SecurityGroupRule
		want string
	}{
		{name: "ingress ipv4", rule: networkkit.SecurityGroupRule{Direction: "ingress", EtherType: "IPv4"}, want: `inport == "1" && ip4`},
		{name: "egress ipv6", rule: networkkit.SecurityGroupRule{Direction: "egress", EtherType: "IPv6"}, want: `outport == "1" && ip6`},
		{name: "ingress cidr", rule: networkkit.SecurityGroupRule{Direction: "ingress", RemoteCIDR: "10.0.0.0/24"}, want: `inport == "1" && ip4 && ip4.src == 10.0.0.0/24`},
		{name: "egress cidr", rule: networkkit.SecurityGroupRule{Direction: "egress", RemoteCIDR: "10.0.0.0/24"}, want: `outport == "1" && ip4 && ip4.dst == 10.0.0.0/24`},
		{name: "ipv6 cidr", rule: networkkit.SecurityGroupRule{Direction: "ingress", EtherType: "IPv6", RemoteCIDR: "2001:db8::/64"}, want: `inport == "1" && ip6 && ip6.src == 2001:db8::/64`},
		{name: "protocol range", rule: networkkit.SecurityGroupRule{Direction: "ingress", Protocol: "TCP", PortMin: 80, PortMax: 443}, want: `inport == "1" && ip4 && tcp && tcp.dst >= 80 && tcp.dst <= 443`},
		{name: "protocol single port", rule: networkkit.SecurityGroupRule{Direction: "ingress", Protocol: "UDP", PortMin: 53}, want: `inport == "1" && ip4 && udp && udp.dst == 53`},
	}
	for _, item := range cases {
		if got := securityRuleMatch("port_1", item.rule); got != item.want {
			t.Fatalf("%s: expected %q, got %q", item.name, item.want, got)
		}
	}
}

func TestACLAndCIDRHelpers(t *testing.T) {
	if got := aclDirection("egress"); got != "from-lport" {
		t.Fatalf("unexpected egress direction: %q", got)
	}
	if got := aclDirection("ingress"); got != "to-lport" {
		t.Fatalf("unexpected ingress direction: %q", got)
	}
	if got := cidrPrefix("10.0.0.0/24"); got != "24" {
		t.Fatalf("unexpected prefix: %q", got)
	}
	if got := cidrPrefix("invalid"); got != "32" {
		t.Fatalf("expected fallback prefix, got %q", got)
	}
}

func TestOptionAndExternalIDHelpers(t *testing.T) {
	network := networkkit.Network{ID: "net_1", ProjectID: "p1", Name: "private"}
	ids := networkExternalIDs(network)
	if ids["orion-network-id"] != "net_1" || ids["orion-project-id"] != "p1" || ids["orion-name"] != "private" {
		t.Fatalf("unexpected network external ids: %+v", ids)
	}

	router := networkkit.Router{ID: "r1", ProjectID: "p1", ExternalNetworkID: "ext", SNATExternalIP: "203.0.113.10"}
	routerIDs := routerExternalIDs(router)
	if routerIDs["orion-router-id"] != "r1" || routerIDs["orion-snat-external-ip"] != "203.0.113.10" {
		t.Fatalf("unexpected router external ids: %+v", routerIDs)
	}
	if got := routerPortName("r1", "port_1"); got != "orion-lrp-r1-port_1" {
		t.Fatalf("unexpected router port name: %q", got)
	}

	subnet := networkkit.Subnet{ID: "sub_1", NetworkID: "net_1", CIDR: "10.0.0.0/24", GatewayIP: "10.0.0.1"}
	subnetIDs := subnetExternalIDs(subnet)
	if subnetIDs["subnet_id"] != "sub_1" || subnetIDs["network_id"] != "net_1" {
		t.Fatalf("unexpected subnet external ids: %+v", subnetIDs)
	}

	if options := subnetOptions(networkkit.Subnet{EnableDHCP: false}); options != nil {
		t.Fatalf("expected nil options without dhcp, got %+v", options)
	}
	options := subnetOptions(networkkit.Subnet{EnableDHCP: true, GatewayIP: "10.0.0.1"})
	if options["server_id"] != "10.0.0.1" || options["router"] != "10.0.0.1" || options["lease_time"] == "" {
		t.Fatalf("unexpected dhcp options: %+v", options)
	}
	if options := subnetOptions(networkkit.Subnet{EnableDHCP: true}); options["server_id"] != "" {
		t.Fatalf("expected no server id without gateway, got %+v", options)
	}

	portIDs := portExternalIDs(networkkit.Port{ID: "port_1", DeviceID: "vm-1", DeviceOwner: "compute:nova", BindingHostID: "host-a"})
	if portIDs["orion-device-id"] != "vm-1" || portIDs["orion-device-owner"] != "compute:nova" || portIDs["orion-binding-host-id"] != "host-a" {
		t.Fatalf("unexpected port external ids: %+v", portIDs)
	}
	if _, ok := portExternalIDs(networkkit.Port{ID: "port_1"})["orion-device-id"]; ok {
		t.Fatalf("expected no device id")
	}

	if got := namedUUID("ls", "net-1.id:2"); got != "ls_net_1_id_2" {
		t.Fatalf("unexpected named uuid: %q", got)
	}
	if got := ovnPortName("port_abc"); got != "abc" {
		t.Fatalf("unexpected port name: %q", got)
	}
	if got := ovnPortName("abc"); got != "abc" {
		t.Fatalf("unexpected port name: %q", got)
	}
}

func TestTransactAndWrapHelpers(t *testing.T) {
	ctx := context.Background()
	if err := transact(ctx, newFakeClient()); err != nil {
		t.Fatalf("empty transaction: %v", err)
	}

	client := newFakeClient()
	client.transactHook = func(ops []ovsdb.Operation) error {
		return nil
	}
	if err := transact(ctx, client, ovsdb.Operation{Op: ovsdb.OperationInsert}); err != nil {
		t.Fatalf("transaction: %v", err)
	}

	client = newFakeClient()
	client.transactErr = errBackend
	if err := transact(ctx, client, ovsdb.Operation{Op: ovsdb.OperationInsert}); !errors.Is(err, errBackend) {
		t.Fatalf("expected transact error, got %v", err)
	}

	for _, message := range []string{"connection refused", "no such file or directory", "permission denied", "not connected", "dial unix"} {
		if !isBackendUnavailable(errors.New(message)) {
			t.Fatalf("expected %q to be backend unavailable", message)
		}
	}
	if isBackendUnavailable(errBackend) {
		t.Fatalf("unexpected backend unavailable")
	}
	if err := fakeDriver(newFakeClient()).wrap(errBackend); !errors.Is(err, errBackend) {
		t.Fatalf("expected original error, got %v", err)
	}
	if err := fakeDriver(newFakeClient()).wrap(nil); err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if err := fakeDriver(newFakeClient()).wrap(errors.New("dial unix /run/ovn: connect")); !errors.Is(err, ports.ErrBackendUnavailable) {
		t.Fatalf("expected backend unavailable, got %v", err)
	}
}
