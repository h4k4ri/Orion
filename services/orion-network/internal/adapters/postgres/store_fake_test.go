package postgres

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	networkkit "github.com/horizon/orion/libs/go/kit/network"
	"github.com/horizon/orion/services/orion-network/internal/ports"
)

var errFakeDriver = errors.New("fake driver failure")

type fakePool struct {
	execHook  func(sql string) error
	queryHook func(sql string) (pgx.Rows, error)
	rowHook   func(sql string) pgx.Row
}

func (p *fakePool) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	if p.execHook != nil {
		if err := p.execHook(sql); err != nil {
			return pgconn.CommandTag{}, err
		}
	}
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}

func (p *fakePool) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	if p.queryHook != nil {
		return p.queryHook(sql)
	}
	return &fakeRows{}, nil
}

func (p *fakePool) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	if p.rowHook != nil {
		return p.rowHook(sql)
	}
	return fakeRow{err: pgx.ErrNoRows}
}

type fakeRow struct {
	values []any
	err    error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	return scanValues(dest, r.values)
}

type fakeRows struct {
	pgx.Rows
	values  [][]any
	index   int
	err     error
	scanErr error
	closed  bool
}

func (r *fakeRows) Close() { r.closed = true }

func (r *fakeRows) Err() error { return r.err }

func (r *fakeRows) Next() bool {
	if r.index >= len(r.values) {
		return false
	}
	r.index++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	return scanValues(dest, r.values[r.index-1])
}

func scanValues(dest []any, values []any) error {
	if len(dest) != len(values) {
		return fmt.Errorf("scan: %d destinations for %d values", len(dest), len(values))
	}
	for index, target := range dest {
		switch pointer := target.(type) {
		case *string:
			value, ok := values[index].(string)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not string", index, values[index])
			}
			*pointer = value
		case *bool:
			value, ok := values[index].(bool)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not bool", index, values[index])
			}
			*pointer = value
		case *int:
			value, ok := values[index].(int)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not int", index, values[index])
			}
			*pointer = value
		case *time.Time:
			value, ok := values[index].(time.Time)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not time.Time", index, values[index])
			}
			*pointer = value
		case *[]byte:
			value, ok := values[index].([]byte)
			if !ok {
				return fmt.Errorf("scan: value %d is %T, not []byte", index, values[index])
			}
			*pointer = value
		default:
			return fmt.Errorf("scan: unsupported destination %T", target)
		}
	}
	return nil
}

func fakeStore(pool *fakePool) *Store {
	return &Store{pool: pool, schema: "orion_network"}
}

var fakeNow = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

func networkRow(id string) []any {
	return []any{id, "p1", "private", "active", fakeNow, fakeNow}
}

func subnetRow(id string) []any {
	return []any{id, "p1", "net_1", "sub", "10.0.0.0/24", "10.0.0.1", true, "dhcp-1", fakeNow, fakeNow}
}

func portRow(id string) []any {
	return []any{
		id, "p1", "net_1", "vm-1", "compute:nova", "host-a", "ready", "realized",
		"fa:16:3e:00:00:01",
		[]byte(`[{"subnet_id":"sub_1","ip_address":"10.0.0.2"}]`),
		[]byte(`["sg_1"]`),
		"active", "ovs", "normal", fakeNow, fakeNow,
	}
}

func groupRow(id string) []any {
	return []any{id, "p1", "default", "base", fakeNow, fakeNow}
}

func ruleRow(id string) []any {
	return []any{id, "sg_1", "ingress", "IPv4", "tcp", 22, 22, "10.0.0.0/24", "", "ssh", fakeNow}
}

func routerRow(id string) []any {
	return []any{id, "p1", "edge", "ext_net", true, "203.0.113.10", "active", fakeNow, fakeNow}
}

func interfaceRow(id string) []any {
	return []any{id, "r1", "sub_1", "port_1", fakeNow}
}

func floatingRow(id string) []any {
	return []any{id, "p1", "ext_net", "203.0.113.10", "port_1", "10.0.0.2", "r1", "active", fakeNow, fakeNow}
}

func TestFakeNetworkStore(t *testing.T) {
	ctx := context.Background()

	t.Run("save", func(t *testing.T) {
		if err := fakeStore(&fakePool{}).SaveNetwork(ctx, networkkit.Network{ID: "net_1"}); err != nil {
			t.Fatalf("save network: %v", err)
		}
		store := fakeStore(&fakePool{execHook: func(string) error { return errFakeDriver }})
		if err := store.SaveNetwork(ctx, networkkit.Network{ID: "net_1"}); !errors.Is(err, errFakeDriver) {
			t.Fatalf("expected exec error, got %v", err)
		}
	})

	t.Run("get", func(t *testing.T) {
		store := fakeStore(&fakePool{rowHook: func(string) pgx.Row { return fakeRow{values: networkRow("net_1")} }})
		item, err := store.GetNetwork(ctx, "net_1")
		if err != nil || item.ID != "net_1" || item.Name != "private" || !item.CreatedAt.Equal(fakeNow) {
			t.Fatalf("get network: %v %+v", err, item)
		}

		if _, err := fakeStore(&fakePool{}).GetNetwork(ctx, "missing"); !errors.Is(err, ports.ErrNetworkRecordNotFound) {
			t.Fatalf("expected ErrNetworkRecordNotFound, got %v", err)
		}

		scanFailure := fakeStore(&fakePool{rowHook: func(string) pgx.Row { return fakeRow{err: errFakeDriver} }})
		if _, err := scanFailure.GetNetwork(ctx, "net_1"); !errors.Is(err, errFakeDriver) {
			t.Fatalf("expected scan error, got %v", err)
		}
	})

	t.Run("list", func(t *testing.T) {
		store := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
			return &fakeRows{values: [][]any{networkRow("net_1"), networkRow("net_2")}}, nil
		}})
		items, err := store.ListNetworks(ctx)
		if err != nil || len(items) != 2 || items[1].ID != "net_2" {
			t.Fatalf("list networks: %v %+v", err, items)
		}

		queryFailure := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) { return nil, errFakeDriver }})
		if _, err := queryFailure.ListNetworks(ctx); !errors.Is(err, errFakeDriver) {
			t.Fatalf("expected query error, got %v", err)
		}

		scanFailure := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
			return &fakeRows{values: [][]any{networkRow("net_1")}, scanErr: errFakeDriver}, nil
		}})
		if _, err := scanFailure.ListNetworks(ctx); !errors.Is(err, errFakeDriver) {
			t.Fatalf("expected scan error, got %v", err)
		}

		rowsFailure := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
			return &fakeRows{err: errFakeDriver}, nil
		}})
		if _, err := rowsFailure.ListNetworks(ctx); !errors.Is(err, errFakeDriver) {
			t.Fatalf("expected rows error, got %v", err)
		}
	})

	t.Run("delete", func(t *testing.T) {
		if err := fakeStore(&fakePool{}).DeleteNetwork(ctx, "net_1"); err != nil {
			t.Fatalf("delete network: %v", err)
		}
		store := fakeStore(&fakePool{execHook: func(string) error { return errFakeDriver }})
		if err := store.DeleteNetwork(ctx, "net_1"); !errors.Is(err, errFakeDriver) {
			t.Fatalf("expected exec error, got %v", err)
		}
	})
}

func TestFakeSubnetStore(t *testing.T) {
	ctx := context.Background()

	if err := fakeStore(&fakePool{}).SaveSubnet(ctx, networkkit.Subnet{ID: "sub_1"}); err != nil {
		t.Fatalf("save subnet: %v", err)
	}
	store := fakeStore(&fakePool{rowHook: func(string) pgx.Row { return fakeRow{values: subnetRow("sub_1")} }})
	item, err := store.GetSubnet(ctx, "sub_1")
	if err != nil || item.ID != "sub_1" || !item.EnableDHCP || item.DHCPOptionsUUID != "dhcp-1" {
		t.Fatalf("get subnet: %v %+v", err, item)
	}
	first, ok := store.FirstSubnetByNetwork(ctx, "net_1")
	if !ok || first.ID != "sub_1" {
		t.Fatalf("first subnet: %+v %v", first, ok)
	}

	if _, err := fakeStore(&fakePool{}).GetSubnet(ctx, "missing"); !errors.Is(err, ports.ErrSubnetRecordNotFound) {
		t.Fatalf("expected ErrSubnetRecordNotFound, got %v", err)
	}
	if _, err := fakeStore(&fakePool{rowHook: func(string) pgx.Row { return fakeRow{err: errFakeDriver} }}).GetSubnet(ctx, "sub_1"); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	if _, ok := fakeStore(&fakePool{}).FirstSubnetByNetwork(ctx, "net_1"); ok {
		t.Fatalf("expected no subnet")
	}

	listStore := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{values: [][]any{subnetRow("sub_1")}}, nil
	}})
	items, err := listStore.ListSubnets(ctx)
	if err != nil || len(items) != 1 || items[0].ID != "sub_1" {
		t.Fatalf("list subnets: %v %+v", err, items)
	}
	if _, err := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) { return nil, errFakeDriver }}).ListSubnets(ctx); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected query error, got %v", err)
	}
	scanFailure := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{values: [][]any{subnetRow("sub_1")}, scanErr: errFakeDriver}, nil
	}})
	if _, err := scanFailure.ListSubnets(ctx); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	rowsFailure := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{err: errFakeDriver}, nil
	}})
	if _, err := rowsFailure.ListSubnets(ctx); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected rows error, got %v", err)
	}

	if err := fakeStore(&fakePool{execHook: func(string) error { return errFakeDriver }}).SaveSubnet(ctx, networkkit.Subnet{ID: "sub_1"}); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}
}

func TestFakePortStore(t *testing.T) {
	ctx := context.Background()

	if err := fakeStore(&fakePool{}).SavePort(ctx, networkkit.Port{ID: "port_1"}); err != nil {
		t.Fatalf("save port: %v", err)
	}
	if err := fakeStore(&fakePool{execHook: func(string) error { return errFakeDriver }}).SavePort(ctx, networkkit.Port{ID: "port_1"}); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}

	store := fakeStore(&fakePool{rowHook: func(string) pgx.Row { return fakeRow{values: portRow("port_1")} }})
	port, err := store.GetPort(ctx, "port_1")
	if err != nil || port.ID != "port_1" || port.BindingStatus != "ready" {
		t.Fatalf("get port: %v %+v", err, port)
	}
	if len(port.FixedIPs) != 1 || port.FixedIPs[0].IPAddress != "10.0.0.2" || len(port.SecurityGroupIDs) != 1 {
		t.Fatalf("unexpected port json: %+v", port)
	}
	if _, err := fakeStore(&fakePool{}).GetPort(ctx, "missing"); !errors.Is(err, ports.ErrPortRecordNotFound) {
		t.Fatalf("expected ErrPortRecordNotFound, got %v", err)
	}
	if _, err := fakeStore(&fakePool{rowHook: func(string) pgx.Row { return fakeRow{err: errFakeDriver} }}).GetPort(ctx, "port_1"); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}

	listStore := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{values: [][]any{portRow("port_1")}}, nil
	}})
	ports, err := listStore.ListPorts(ctx)
	if err != nil || len(ports) != 1 || ports[0].ID != "port_1" {
		t.Fatalf("list ports: %v %+v", err, ports)
	}
	if _, err := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) { return nil, errFakeDriver }}).ListPorts(ctx); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected query error, got %v", err)
	}
	scanFailure := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{values: [][]any{portRow("port_1")}, scanErr: errFakeDriver}, nil
	}})
	if _, err := scanFailure.ListPorts(ctx); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	rowsFailure := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{err: errFakeDriver}, nil
	}})
	if _, err := rowsFailure.ListPorts(ctx); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected rows error, got %v", err)
	}

	usedStore := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{values: [][]any{
			{[]byte(`[{"subnet_id":"sub_1","ip_address":"10.0.0.2"},{"subnet_id":"sub_2","ip_address":"10.1.0.2"}]`)},
			{[]byte("invalid")},
		}}, nil
	}})
	used, err := usedStore.UsedIPsBySubnet(ctx, "sub_1")
	if err != nil || len(used) != 1 {
		t.Fatalf("used ips: %v %+v", err, used)
	}
	if _, ok := used["10.0.0.2"]; !ok {
		t.Fatalf("expected ip in used set: %+v", used)
	}
	if _, err := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) { return nil, errFakeDriver }}).UsedIPsBySubnet(ctx, "sub_1"); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected query error, got %v", err)
	}
	scanUsed := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{values: [][]any{{[]byte("[]")}}, scanErr: errFakeDriver}, nil
	}})
	if _, err := scanUsed.UsedIPsBySubnet(ctx, "sub_1"); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	rowsUsed := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{err: errFakeDriver}, nil
	}})
	if _, err := rowsUsed.UsedIPsBySubnet(ctx, "sub_1"); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected rows error, got %v", err)
	}

	if err := fakeStore(&fakePool{}).DeletePort(ctx, "port_1"); err != nil {
		t.Fatalf("delete port: %v", err)
	}
	if err := fakeStore(&fakePool{execHook: func(string) error { return errFakeDriver }}).DeletePort(ctx, "port_1"); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}
}

func TestFakeSecurityGroupStore(t *testing.T) {
	ctx := context.Background()

	if err := fakeStore(&fakePool{}).SaveSecurityGroup(ctx, networkkit.SecurityGroup{ID: "sg_1"}); err != nil {
		t.Fatalf("save group: %v", err)
	}
	if err := fakeStore(&fakePool{execHook: func(string) error { return errFakeDriver }}).SaveSecurityGroup(ctx, networkkit.SecurityGroup{ID: "sg_1"}); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}
	groupStore := fakeStore(&fakePool{rowHook: func(string) pgx.Row { return fakeRow{values: groupRow("sg_1")} }})
	group, err := groupStore.GetSecurityGroup(ctx, "sg_1")
	if err != nil || group.ID != "sg_1" || group.Description != "base" {
		t.Fatalf("get group: %v %+v", err, group)
	}
	if _, err := fakeStore(&fakePool{}).GetSecurityGroup(ctx, "missing"); !errors.Is(err, ports.ErrSecurityGroupRecordNotFound) {
		t.Fatalf("expected ErrSecurityGroupRecordNotFound, got %v", err)
	}
	if _, err := fakeStore(&fakePool{rowHook: func(string) pgx.Row { return fakeRow{err: errFakeDriver} }}).GetSecurityGroup(ctx, "sg_1"); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}

	listStore := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{values: [][]any{groupRow("sg_1")}}, nil
	}})
	groups, err := listStore.ListSecurityGroups(ctx, "p1")
	if err != nil || len(groups) != 1 || groups[0].ID != "sg_1" {
		t.Fatalf("list groups: %v %+v", err, groups)
	}
	if _, err := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) { return nil, errFakeDriver }}).ListSecurityGroups(ctx, ""); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected query error, got %v", err)
	}
	groupScanFailure := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{values: [][]any{groupRow("sg_1")}, scanErr: errFakeDriver}, nil
	}})
	if _, err := groupScanFailure.ListSecurityGroups(ctx, ""); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	groupRowsFailure := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{err: errFakeDriver}, nil
	}})
	if _, err := groupRowsFailure.ListSecurityGroups(ctx, ""); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected rows error, got %v", err)
	}
	if err := fakeStore(&fakePool{}).DeleteSecurityGroup(ctx, "sg_1"); err != nil {
		t.Fatalf("delete group: %v", err)
	}
	if err := fakeStore(&fakePool{execHook: func(string) error { return errFakeDriver }}).DeleteSecurityGroup(ctx, "sg_1"); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}

	if err := fakeStore(&fakePool{}).SaveSecurityGroupRule(ctx, networkkit.SecurityGroupRule{ID: "sgr_1"}); err != nil {
		t.Fatalf("save rule: %v", err)
	}
	if err := fakeStore(&fakePool{execHook: func(string) error { return errFakeDriver }}).SaveSecurityGroupRule(ctx, networkkit.SecurityGroupRule{ID: "sgr_1"}); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}
	ruleStore := fakeStore(&fakePool{rowHook: func(string) pgx.Row { return fakeRow{values: ruleRow("sgr_1")} }})
	rule, err := ruleStore.GetSecurityGroupRule(ctx, "sgr_1")
	if err != nil || rule.ID != "sgr_1" || rule.PortMin != 22 || rule.RemoteCIDR != "10.0.0.0/24" {
		t.Fatalf("get rule: %v %+v", err, rule)
	}
	if _, err := fakeStore(&fakePool{}).GetSecurityGroupRule(ctx, "missing"); !errors.Is(err, ports.ErrSecurityGroupRuleRecordNotFound) {
		t.Fatalf("expected ErrSecurityGroupRuleRecordNotFound, got %v", err)
	}
	if _, err := fakeStore(&fakePool{rowHook: func(string) pgx.Row { return fakeRow{err: errFakeDriver} }}).GetSecurityGroupRule(ctx, "sgr_1"); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}

	ruleListStore := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{values: [][]any{ruleRow("sgr_1")}}, nil
	}})
	rules, err := ruleListStore.ListSecurityGroupRules(ctx, "sg_1")
	if err != nil || len(rules) != 1 || rules[0].ID != "sgr_1" {
		t.Fatalf("list rules: %v %+v", err, rules)
	}
	if _, err := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) { return nil, errFakeDriver }}).ListSecurityGroupRules(ctx, ""); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected query error, got %v", err)
	}
	ruleScanFailure := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{values: [][]any{ruleRow("sgr_1")}, scanErr: errFakeDriver}, nil
	}})
	if _, err := ruleScanFailure.ListSecurityGroupRules(ctx, ""); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	ruleRowsFailure := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{err: errFakeDriver}, nil
	}})
	if _, err := ruleRowsFailure.ListSecurityGroupRules(ctx, ""); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected rows error, got %v", err)
	}
	if err := fakeStore(&fakePool{}).DeleteSecurityGroupRule(ctx, "sgr_1"); err != nil {
		t.Fatalf("delete rule: %v", err)
	}
	if err := fakeStore(&fakePool{execHook: func(string) error { return errFakeDriver }}).DeleteSecurityGroupRule(ctx, "sgr_1"); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}
}

func TestFakeRouterStore(t *testing.T) {
	ctx := context.Background()

	if err := fakeStore(&fakePool{}).SaveRouter(ctx, networkkit.Router{ID: "r1"}); err != nil {
		t.Fatalf("save router: %v", err)
	}
	if err := fakeStore(&fakePool{execHook: func(string) error { return errFakeDriver }}).SaveRouter(ctx, networkkit.Router{ID: "r1"}); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}
	routerStore := fakeStore(&fakePool{rowHook: func(string) pgx.Row { return fakeRow{values: routerRow("r1")} }})
	router, err := routerStore.GetRouter(ctx, "r1")
	if err != nil || router.ID != "r1" || !router.EnableSNAT || router.SNATExternalIP != "203.0.113.10" {
		t.Fatalf("get router: %v %+v", err, router)
	}
	if _, err := fakeStore(&fakePool{}).GetRouter(ctx, "missing"); !errors.Is(err, ports.ErrRouterRecordNotFound) {
		t.Fatalf("expected ErrRouterRecordNotFound, got %v", err)
	}
	if _, err := fakeStore(&fakePool{rowHook: func(string) pgx.Row { return fakeRow{err: errFakeDriver} }}).GetRouter(ctx, "r1"); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}

	routerListStore := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{values: [][]any{routerRow("r1")}}, nil
	}})
	routers, err := routerListStore.ListRouters(ctx, "p1")
	if err != nil || len(routers) != 1 || routers[0].ID != "r1" {
		t.Fatalf("list routers: %v %+v", err, routers)
	}
	if _, err := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) { return nil, errFakeDriver }}).ListRouters(ctx, ""); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected query error, got %v", err)
	}
	routerScanFailure := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{values: [][]any{routerRow("r1")}, scanErr: errFakeDriver}, nil
	}})
	if _, err := routerScanFailure.ListRouters(ctx, ""); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	routerRowsFailure := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{err: errFakeDriver}, nil
	}})
	if _, err := routerRowsFailure.ListRouters(ctx, ""); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected rows error, got %v", err)
	}
	if err := fakeStore(&fakePool{}).DeleteRouter(ctx, "r1"); err != nil {
		t.Fatalf("delete router: %v", err)
	}
	if err := fakeStore(&fakePool{execHook: func(string) error { return errFakeDriver }}).DeleteRouter(ctx, "r1"); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}

	if err := fakeStore(&fakePool{}).SaveRouterInterface(ctx, networkkit.RouterInterface{ID: "i1"}); err != nil {
		t.Fatalf("save interface: %v", err)
	}
	if err := fakeStore(&fakePool{execHook: func(string) error { return errFakeDriver }}).SaveRouterInterface(ctx, networkkit.RouterInterface{ID: "i1"}); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}
	ifaceStore := fakeStore(&fakePool{rowHook: func(string) pgx.Row { return fakeRow{values: interfaceRow("i1")} }})
	iface, err := ifaceStore.GetRouterInterface(ctx, "i1")
	if err != nil || iface.ID != "i1" || iface.PortID != "port_1" {
		t.Fatalf("get interface: %v %+v", err, iface)
	}
	if _, err := fakeStore(&fakePool{}).GetRouterInterface(ctx, "missing"); !errors.Is(err, ports.ErrRouterInterfaceRecordNotFound) {
		t.Fatalf("expected ErrRouterInterfaceRecordNotFound, got %v", err)
	}
	if _, err := fakeStore(&fakePool{rowHook: func(string) pgx.Row { return fakeRow{err: errFakeDriver} }}).GetRouterInterface(ctx, "i1"); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}

	ifaceListStore := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{values: [][]any{interfaceRow("i1")}}, nil
	}})
	ifaces, err := ifaceListStore.ListRouterInterfaces(ctx, "r1")
	if err != nil || len(ifaces) != 1 || ifaces[0].ID != "i1" {
		t.Fatalf("list interfaces: %v %+v", err, ifaces)
	}
	if _, err := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) { return nil, errFakeDriver }}).ListRouterInterfaces(ctx, ""); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected query error, got %v", err)
	}
	ifaceScanFailure := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{values: [][]any{interfaceRow("i1")}, scanErr: errFakeDriver}, nil
	}})
	if _, err := ifaceScanFailure.ListRouterInterfaces(ctx, ""); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	ifaceRowsFailure := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{err: errFakeDriver}, nil
	}})
	if _, err := ifaceRowsFailure.ListRouterInterfaces(ctx, ""); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected rows error, got %v", err)
	}
	if err := fakeStore(&fakePool{}).DeleteRouterInterface(ctx, "i1"); err != nil {
		t.Fatalf("delete interface: %v", err)
	}
	if err := fakeStore(&fakePool{execHook: func(string) error { return errFakeDriver }}).DeleteRouterInterface(ctx, "i1"); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}

	if err := fakeStore(&fakePool{}).SaveFloatingIP(ctx, networkkit.FloatingIP{ID: "f1"}); err != nil {
		t.Fatalf("save floating ip: %v", err)
	}
	if err := fakeStore(&fakePool{execHook: func(string) error { return errFakeDriver }}).SaveFloatingIP(ctx, networkkit.FloatingIP{ID: "f1"}); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}
	floatingStore := fakeStore(&fakePool{rowHook: func(string) pgx.Row { return fakeRow{values: floatingRow("f1")} }})
	floating, err := floatingStore.GetFloatingIP(ctx, "f1")
	if err != nil || floating.ID != "f1" || floating.FixedIP != "10.0.0.2" || floating.RouterID != "r1" {
		t.Fatalf("get floating ip: %v %+v", err, floating)
	}
	if _, err := fakeStore(&fakePool{}).GetFloatingIP(ctx, "missing"); !errors.Is(err, ports.ErrFloatingIPRecordNotFound) {
		t.Fatalf("expected ErrFloatingIPRecordNotFound, got %v", err)
	}
	if _, err := fakeStore(&fakePool{rowHook: func(string) pgx.Row { return fakeRow{err: errFakeDriver} }}).GetFloatingIP(ctx, "f1"); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}

	floatingListStore := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{values: [][]any{floatingRow("f1")}}, nil
	}})
	floatingIPs, err := floatingListStore.ListFloatingIPs(ctx, "p1")
	if err != nil || len(floatingIPs) != 1 || floatingIPs[0].ID != "f1" {
		t.Fatalf("list floating ips: %v %+v", err, floatingIPs)
	}
	if _, err := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) { return nil, errFakeDriver }}).ListFloatingIPs(ctx, ""); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected query error, got %v", err)
	}
	floatingScanFailure := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{values: [][]any{floatingRow("f1")}, scanErr: errFakeDriver}, nil
	}})
	if _, err := floatingScanFailure.ListFloatingIPs(ctx, ""); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	floatingRowsFailure := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{err: errFakeDriver}, nil
	}})
	if _, err := floatingRowsFailure.ListFloatingIPs(ctx, ""); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected rows error, got %v", err)
	}
	if err := fakeStore(&fakePool{}).DeleteFloatingIP(ctx, "f1"); err != nil {
		t.Fatalf("delete floating ip: %v", err)
	}
	if err := fakeStore(&fakePool{execHook: func(string) error { return errFakeDriver }}).DeleteFloatingIP(ctx, "f1"); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}
}

func TestFakeQuotaAndFinalizers(t *testing.T) {
	ctx := context.Background()

	quotaStore := &Store{pool: &fakePool{rowHook: func(string) pgx.Row { return fakeRow{values: []any{1}} }}}
	if err := quotaStore.AllocateProjectQuota(ctx, "p1", 1, 1); err != nil {
		t.Fatalf("allocate quota: %v", err)
	}
	if err := fakeStore(&fakePool{execHook: func(string) error { return errFakeDriver }}).AllocateProjectQuota(ctx, "p1", 1, 1); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}
	if err := fakeStore(&fakePool{}).AllocateProjectQuota(ctx, "p1", 1, 1); !errors.Is(err, ports.ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded, got %v", err)
	}
	scanQuota := &Store{pool: &fakePool{rowHook: func(string) pgx.Row { return fakeRow{err: errFakeDriver} }}}
	if err := scanQuota.AllocateProjectQuota(ctx, "p1", 1, 1); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	if err := fakeStore(&fakePool{}).ReleaseProjectQuota(ctx, "p1", 1, 1); err != nil {
		t.Fatalf("release quota: %v", err)
	}
	if err := fakeStore(&fakePool{execHook: func(string) error { return errFakeDriver }}).ReleaseProjectQuota(ctx, "p1", 1, 1); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}

	if err := fakeStore(&fakePool{}).EnsureFinalizers(ctx, "network", "net_1", []string{"a", "b"}); err != nil {
		t.Fatalf("ensure finalizers: %v", err)
	}
	if err := fakeStore(&fakePool{}).EnsureFinalizers(ctx, "network", "net_1", nil); err != nil {
		t.Fatalf("ensure no finalizers: %v", err)
	}
	if err := fakeStore(&fakePool{execHook: func(string) error { return errFakeDriver }}).EnsureFinalizers(ctx, "network", "net_1", []string{"a"}); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}
	if err := fakeStore(&fakePool{}).RemoveFinalizer(ctx, "network", "net_1", "a"); err != nil {
		t.Fatalf("remove finalizer: %v", err)
	}
	if err := fakeStore(&fakePool{execHook: func(string) error { return errFakeDriver }}).RemoveFinalizer(ctx, "network", "net_1", "a"); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected exec error, got %v", err)
	}

	listStore := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{values: [][]any{{"a"}, {"b"}}}, nil
	}})
	items, err := listStore.ListFinalizers(ctx, "network", "net_1")
	if err != nil || len(items) != 2 || items[1] != "b" {
		t.Fatalf("list finalizers: %v %+v", err, items)
	}
	if _, err := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) { return nil, errFakeDriver }}).ListFinalizers(ctx, "network", "net_1"); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected query error, got %v", err)
	}
	finalizerScanFailure := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{values: [][]any{{"a"}}, scanErr: errFakeDriver}, nil
	}})
	if _, err := finalizerScanFailure.ListFinalizers(ctx, "network", "net_1"); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected scan error, got %v", err)
	}
	finalizerRowsFailure := fakeStore(&fakePool{queryHook: func(string) (pgx.Rows, error) {
		return &fakeRows{err: errFakeDriver}, nil
	}})
	if _, err := finalizerRowsFailure.ListFinalizers(ctx, "network", "net_1"); !errors.Is(err, errFakeDriver) {
		t.Fatalf("expected rows error, got %v", err)
	}
}

func TestFakeStoreQueryHelper(t *testing.T) {
	store := &Store{schema: "orion_network"}
	if got := store.q("ports"); got != "orion_network.ports" {
		t.Fatalf("unexpected qualified table: %q", got)
	}
}
