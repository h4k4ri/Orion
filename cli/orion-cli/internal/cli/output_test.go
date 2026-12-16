package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/horizon/orion/libs/go/kit/authn"
	"github.com/horizon/orion/libs/go/kit/compute"
	"github.com/horizon/orion/libs/go/kit/image"
	networkkit "github.com/horizon/orion/libs/go/kit/network"
	"github.com/horizon/orion/libs/go/kit/task"
	volumekit "github.com/horizon/orion/libs/go/kit/volume"
)

func testToken() authn.Token {
	return authn.Token{
		Value: "tok-1",
		Actor: authn.Actor{
			UserID:   "user-1",
			Username: "alice",
			Roles:    []authn.Role{authn.RoleAdmin, authn.RoleMember},
			Scope:    authn.Scope{Type: authn.ScopeTypeProject, ProjectID: "proj-1"},
		},
		ExpiresAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
}

func testHost() Host {
	return Host{
		HostID:  "host-1",
		CellID:  "cell-1",
		Group:   "default",
		Enabled: true,
		Traits:  []string{"general", "ssd"},
		Inventory: HostInventory{
			VCPUsTotal:        16,
			VCPUsAllocated:    4,
			MemoryMBTotal:     32768,
			MemoryAllocatedMB: 8192,
			DiskGBTotal:       1000,
			DiskAllocatedGB:   200,
			NUMA:              []HostNUMANode{{ID: 0, MemoryMBTotal: 16384, MemoryAllocatedMB: 4096}},
			GPUs:              []HostGPUDevice{{ID: "gpu-0", Vendor: "NVIDIA", Model: "A10", MemoryMB: 24576}},
		},
		Generation: 7,
	}
}

func testPort() networkkit.Port {
	return networkkit.Port{
		ID:            "port-1",
		ProjectID:     "proj-1",
		NetworkID:     "net-1",
		DeviceID:      "srv-1",
		DeviceOwner:   "compute:nova",
		BindingHostID: "host-1",
		MACAddress:    "aa:bb:cc:dd:ee:ff",
		FixedIPs:      []networkkit.FixedIP{{SubnetID: "sub-1", IPAddress: "10.0.0.5"}},
		Status:        "active",
		VIFType:       "ovs",
		VNICType:      "normal",
	}
}

func TestPrintJSON(t *testing.T) {
	out, err := captureStdout(t, func() error {
		return printJSON(map[string]any{"name": "value"})
	})
	if err != nil {
		t.Fatalf("printJSON: %v", err)
	}
	if out != "{\n  \"name\": \"value\"\n}\n" {
		t.Fatalf("unexpected JSON output: %q", out)
	}
}

func TestPrintField(t *testing.T) {
	tests := []struct {
		name    string
		value   any
		field   string
		want    string
		wantErr bool
	}{
		{name: "struct slice", value: compute.Server{ID: "srv-1", PortIDs: []string{"p1", "p2"}}, field: "port_ids", want: "p1,p2"},
		{name: "nested string", value: map[string]any{"a": map[string]any{"b": "c"}}, field: "a.b", want: "c"},
		{name: "boolean", value: map[string]any{"enabled": false}, field: "enabled", want: "false"},
		{name: "integral number", value: map[string]any{"count": 3.0}, field: "count", want: "3"},
		{name: "fractional number", value: map[string]any{"ratio": 2.5}, field: "ratio", want: "2.5"},
		{name: "null value", value: map[string]any{"missing": nil}, field: "missing", want: ""},
		{name: "array", value: map[string]any{"ips": []any{"10.0.0.1", "10.0.0.2"}}, field: "ips", want: "10.0.0.1,10.0.0.2"},
		{name: "object encoded", value: map[string]any{"scope": map[string]any{"type": "project"}}, field: "scope", want: "{\"type\":\"project\"}"},
		{name: "empty field", value: map[string]any{"a": "b"}, field: "  ", wantErr: true},
		{name: "unknown field", value: map[string]any{"a": "b"}, field: "nope", wantErr: true},
		{name: "traverse scalar", value: map[string]any{"a": "b"}, field: "a.b", wantErr: true},
		{name: "marshal error", value: make(chan int), field: "a", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.wantErr {
				if err := printField(tc.value, tc.field); err == nil {
					t.Fatal("expected printField to fail")
				}
				return
			}
			out, err := captureStdout(t, func() error {
				return printField(tc.value, tc.field)
			})
			if err != nil {
				t.Fatalf("printField: %v", err)
			}
			if out != tc.want+"\n" {
				t.Fatalf("printField output = %q, want %q", out, tc.want+"\n")
			}
		})
	}
}

func TestPrintFieldList(t *testing.T) {
	items := []compute.Server{{ID: "srv-1"}, {ID: "srv-2"}}
	out, err := captureStdout(t, func() error {
		return printFieldList(items, "id")
	})
	if err != nil {
		t.Fatalf("printFieldList: %v", err)
	}
	if out != "srv-1\nsrv-2\n" {
		t.Fatalf("unexpected field list output: %q", out)
	}

	if err := printFieldList(items, "unknown"); err == nil {
		t.Fatal("expected an error for an unknown field")
	}
	if err := printFieldList(map[string]any{"id": "x"}, "id"); err == nil {
		t.Fatal("expected an error for a non-list payload")
	}
}

func TestPrintHealthTable(t *testing.T) {
	out, err := captureStdout(t, func() error {
		printHealthTable([]HealthResult{
			{Name: "api", URL: "http://api/healthz", Status: "ok"},
			{Name: "volume", URL: "http://volume/healthz", Status: "down", Error: "connection refused"},
		})
		return nil
	})
	if err != nil {
		t.Fatalf("printHealthTable: %v", err)
	}
	for _, want := range []string{"[HEALTH]", "SERVICE", "STATUS", "api", "ok", "volume", "down", "connection refused"} {
		if !strings.Contains(out, want) {
			t.Fatalf("health table missing %q:\n%s", want, out)
		}
	}
}

func TestPrintResourceTables(t *testing.T) {
	t.Run("images", func(t *testing.T) {
		items := []image.Image{{ID: "img-1", Name: "cirros", Status: "active", DiskFormat: "qcow2", MinDiskGB: 1, Architecture: "x86_64", SizeBytes: 1024}}
		out := captureTable(t, func() { printImagesTable(items, false) })
		for _, want := range []string{"[IMAGES]", "MIN_DISK_GB", "img-1", "cirros", "qcow2"} {
			if !strings.Contains(out, want) {
				t.Fatalf("image table missing %q:\n%s", want, out)
			}
		}
		if strings.Contains(out, "ARCH") {
			t.Fatalf("narrow image table should not include ARCH:\n%s", out)
		}
		out = captureTable(t, func() { printImagesTable(items, true) })
		for _, want := range []string{"ARCH", "SIZE_BYTES", "x86_64", "1024"} {
			if !strings.Contains(out, want) {
				t.Fatalf("wide image table missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("hosts", func(t *testing.T) {
		out := captureTable(t, func() { printHostsTable([]Host{testHost()}, false) })
		for _, want := range []string{"[HOSTS]", "ENABLED", "host-1", "cell-1", "true", "4/16", "8192/32768"} {
			if !strings.Contains(out, want) {
				t.Fatalf("host table missing %q:\n%s", want, out)
			}
		}
		out = captureTable(t, func() { printHostsTable([]Host{testHost()}, true) })
		for _, want := range []string{"TRAITS", "NUMA", "GPUS", "GEN", "general,ssd"} {
			if !strings.Contains(out, want) {
				t.Fatalf("wide host table missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("networks", func(t *testing.T) {
		items := []networkkit.Network{{ID: "net-1", ProjectID: "proj-1", Name: "net", Status: "active", CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}}
		out := captureTable(t, func() { printNetworksTable(items, false) })
		for _, want := range []string{"[NETWORKS]", "PROJECT", "net-1", "proj-1"} {
			if !strings.Contains(out, want) {
				t.Fatalf("network table missing %q:\n%s", want, out)
			}
		}
		out = captureTable(t, func() { printNetworksTable(items, true) })
		if !strings.Contains(out, "CREATED_AT") || !strings.Contains(out, "2026-01-02T03:04:05Z") {
			t.Fatalf("wide network table missing created_at:\n%s", out)
		}
	})

	t.Run("subnets", func(t *testing.T) {
		items := []networkkit.Subnet{{ID: "sub-1", NetworkID: "net-1", Name: "sub", CIDR: "10.0.0.0/24", GatewayIP: "10.0.0.1", EnableDHCP: true, ProjectID: "proj-1", DHCPOptionsUUID: "dhcp-1"}}
		out := captureTable(t, func() { printSubnetsTable(items, false) })
		for _, want := range []string{"[SUBNETS]", "CIDR", "10.0.0.0/24", "10.0.0.1", "true"} {
			if !strings.Contains(out, want) {
				t.Fatalf("subnet table missing %q:\n%s", want, out)
			}
		}
		out = captureTable(t, func() { printSubnetsTable(items, true) })
		if !strings.Contains(out, "DHCP_OPTIONS_UUID") || !strings.Contains(out, "dhcp-1") {
			t.Fatalf("wide subnet table missing DHCP options:\n%s", out)
		}
	})

	t.Run("ports", func(t *testing.T) {
		out := captureTable(t, func() { printPortsTable([]networkkit.Port{testPort()}, false) })
		for _, want := range []string{"[PORTS]", "MAC", "port-1", "aa:bb:cc:dd:ee:ff", "10.0.0.5"} {
			if !strings.Contains(out, want) {
				t.Fatalf("port table missing %q:\n%s", want, out)
			}
		}
		out = captureTable(t, func() { printPortsTable([]networkkit.Port{testPort()}, true) })
		for _, want := range []string{"OWNER", "HOST", "VIF", "compute:nova", "ovs"} {
			if !strings.Contains(out, want) {
				t.Fatalf("wide port table missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("servers", func(t *testing.T) {
		items := []compute.Server{{ID: "srv-1", Name: "web", Flavor: "tiny", HostID: "host-1", Status: "active", CellID: "cell-1", PortIDs: []string{"port-1"}, VolumeIDs: []string{"vol-1"}}}
		out := captureTable(t, func() { printServersTable(items, false) })
		for _, want := range []string{"[SERVERS]", "FLAVOR", "srv-1", "web", "tiny"} {
			if !strings.Contains(out, want) {
				t.Fatalf("server table missing %q:\n%s", want, out)
			}
		}
		out = captureTable(t, func() { printServersTable(items, true) })
		for _, want := range []string{"CELL", "PORTS", "VOLUMES", "port-1", "vol-1"} {
			if !strings.Contains(out, want) {
				t.Fatalf("wide server table missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("volumes", func(t *testing.T) {
		items := []volumekit.Volume{{ID: "vol-1", Name: "data", SizeGB: 10, Status: "available", AttachedServerID: "srv-1", HostID: "host-1", CellID: "cell-1", BackendType: "lvm", DevicePath: "/dev/vg/data"}}
		out := captureTable(t, func() { printVolumesTable(items, false) })
		for _, want := range []string{"[VOLUMES]", "SIZE_GB", "vol-1", "data", "10", "srv-1"} {
			if !strings.Contains(out, want) {
				t.Fatalf("volume table missing %q:\n%s", want, out)
			}
		}
		out = captureTable(t, func() { printVolumesTable(items, true) })
		for _, want := range []string{"BACKEND", "DEVICE_PATH", "lvm", "/dev/vg/data"} {
			if !strings.Contains(out, want) {
				t.Fatalf("wide volume table missing %q:\n%s", want, out)
			}
		}
	})
}

func captureTable(t *testing.T, fn func()) string {
	t.Helper()
	out, err := captureStdout(t, func() error {
		fn()
		return nil
	})
	if err != nil {
		t.Fatalf("render table: %v", err)
	}
	return out
}

func TestPrintHumanBlocks(t *testing.T) {
	projectToken := testToken()
	systemToken := testToken()
	systemToken.Actor.Scope = authn.Scope{Type: authn.ScopeTypeSystem}

	tests := []struct {
		name string
		fn   func()
		want []string
	}{
		{
			name: "token project scope",
			fn:   func() { printTokenHuman(projectToken) },
			want: []string{"[TOKEN]", "tok-1", "alice (user-1)", "project project=proj-1", "admin,member", "2026-01-02T03:04:05Z"},
		},
		{
			name: "token system scope",
			fn:   func() { printTokenHuman(systemToken) },
			want: []string{"[TOKEN]", "system"},
		},
		{
			name: "task",
			fn: func() {
				printTaskHuman(task.Task{ID: "task-1", Kind: "server.create", Status: task.StatusFailed, TargetRef: "srv-1", CellID: "cell-1", HostID: "host-1", RequestedBy: "alice", RequestID: "req-1", ErrorCode: "boom", ErrorMessage: "exploded"})
			},
			want: []string{"[TASK]", "task-1", "server.create", "failed", "srv-1", "boom", "exploded"},
		},
		{
			name: "server",
			fn: func() {
				printServerHuman(compute.Server{ID: "srv-1", ProjectID: "proj-1", Name: "web", ImageID: "img-1", Flavor: "tiny", CellID: "cell-1", HostID: "host-1", Status: "active", TaskID: "task-1", PortIDs: []string{"p1", "p2"}, VolumeIDs: []string{"v1"}})
			},
			want: []string{"[SERVER]", "srv-1", "img-1", "p1,p2", "v1"},
		},
		{
			name: "image",
			fn: func() {
				printImageHuman(image.Image{ID: "img-1", Name: "cirros", Status: "active", DiskFormat: "qcow2", ContainerFormat: "bare", Visibility: "public", Architecture: "x86_64", MinDiskGB: 1, SizeBytes: 1024, ChecksumSHA256: "abc", Path: "/images/cirros"})
			},
			want: []string{"[IMAGE]", "img-1", "qcow2", "x86_64", "abc", "/images/cirros"},
		},
		{
			name: "host",
			fn:   func() { printHostHuman(testHost()) },
			want: []string{"[HOST]", "host-1", "true", "general,ssd", "0:4096/16384", "NVIDIA A10:24576MB"},
		},
		{
			name: "host without inventory",
			fn:   func() { printHostHuman(Host{HostID: "host-2"}) },
			want: []string{"[HOST]", "host-2", "false"},
		},
		{
			name: "network",
			fn: func() {
				printNetworkHuman(networkkit.Network{ID: "net-1", ProjectID: "proj-1", Name: "net", Status: "active"})
			},
			want: []string{"[NETWORK]", "net-1", "proj-1"},
		},
		{
			name: "subnet",
			fn: func() {
				printSubnetHuman(networkkit.Subnet{ID: "sub-1", ProjectID: "proj-1", NetworkID: "net-1", Name: "sub", CIDR: "10.0.0.0/24", GatewayIP: "10.0.0.1", EnableDHCP: true, DHCPOptionsUUID: "dhcp-1"})
			},
			want: []string{"[SUBNET]", "sub-1", "10.0.0.0/24", "10.0.0.1", "dhcp-1"},
		},
		{
			name: "port",
			fn:   func() { printPortHuman(testPort()) },
			want: []string{"[PORT]", "port-1", "aa:bb:cc:dd:ee:ff", "10.0.0.5", "compute:nova", "normal"},
		},
		{
			name: "volume",
			fn: func() {
				printVolumeHuman(volumekit.Volume{ID: "vol-1", ProjectID: "proj-1", Name: "data", Status: "available", SizeGB: 10, CellID: "cell-1", HostID: "host-1", BackendType: "lvm", DevicePath: "/dev/vg/data", AttachedServerID: "srv-1"})
			},
			want: []string{"[VOLUME]", "vol-1", "lvm", "/dev/vg/data", "srv-1"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out := captureTable(t, tc.fn)
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Fatalf("output missing %q:\n%s", want, out)
				}
			}
			if !strings.Contains(out, "FIELD") || !strings.Contains(out, "VALUE") {
				t.Fatalf("output missing block headers:\n%s", out)
			}
		})
	}
}

func TestRenderHostGPUsUsesIDAsFallback(t *testing.T) {
	got := renderHostGPUs([]HostGPUDevice{{ID: "gpu-1", MemoryMB: 1024}})
	if got != "gpu-1:1024MB" {
		t.Fatalf("renderHostGPUs = %q, want %q", got, "gpu-1:1024MB")
	}
	if got := renderHostGPUs(nil); got != "" {
		t.Fatalf("renderHostGPUs(nil) = %q, want empty", got)
	}
	if got := renderHostNUMA(nil); got != "" {
		t.Fatalf("renderHostNUMA(nil) = %q, want empty", got)
	}
}

func TestOrderedKeys(t *testing.T) {
	got := ordered([]string{"unknown_b", "status", "id", "value", "unknown_a"})
	want := []string{"value", "id", "status", "unknown_a", "unknown_b"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("ordered = %v, want %v", got, want)
	}

	onlyUnknown := ordered([]string{"beta", "alpha"})
	if strings.Join(onlyUnknown, ",") != "alpha,beta" {
		t.Fatalf("ordered unknown keys = %v", onlyUnknown)
	}
}

func TestRenderSingle(t *testing.T) {
	token := testToken()

	out, err := captureStdout(t, func() error {
		return renderSingle("json", "", "token", token, func() { printTokenHuman(token) })
	})
	if err != nil {
		t.Fatalf("renderSingle json: %v", err)
	}
	if !strings.Contains(out, "\"token\"") || !strings.Contains(out, "tok-1") {
		t.Fatalf("json output missing token envelope:\n%s", out)
	}

	out, err = captureStdout(t, func() error {
		return renderSingle("human", "value", "token", token, func() { printTokenHuman(token) })
	})
	if err != nil {
		t.Fatalf("renderSingle field: %v", err)
	}
	if out != "tok-1\n" {
		t.Fatalf("field output = %q", out)
	}

	out, err = captureStdout(t, func() error {
		return renderSingle("human", "", "token", token, func() { printTokenHuman(token) })
	})
	if err != nil {
		t.Fatalf("renderSingle human: %v", err)
	}
	if !strings.Contains(out, "[TOKEN]") {
		t.Fatalf("human output missing block:\n%s", out)
	}
}

func TestFixedIP(t *testing.T) {
	if got := fixedIP(testPort()); got != "10.0.0.5" {
		t.Fatalf("fixedIP = %q, want %q", got, "10.0.0.5")
	}
	if got := fixedIP(networkkit.Port{ID: "port-2"}); got != "" {
		t.Fatalf("fixedIP without addresses = %q, want empty", got)
	}
}

func TestJoinRoles(t *testing.T) {
	if got := joinRoles([]authn.Role{authn.RoleReader, authn.RoleAdmin}); got != "reader,admin" {
		t.Fatalf("joinRoles = %q", got)
	}
	if got := joinRoles(nil); got != "" {
		t.Fatalf("joinRoles(nil) = %q", got)
	}
}

func TestBoolString(t *testing.T) {
	if got := boolString(true); got != "true" {
		t.Fatalf("boolString(true) = %q", got)
	}
	if got := boolString(false); got != "false" {
		t.Fatalf("boolString(false) = %q", got)
	}
}
