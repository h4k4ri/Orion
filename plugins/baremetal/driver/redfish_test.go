package driver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stmcginnis/gofish/redfish"

	"github.com/horizon/orion/plugins/baremetal/bmc"
)

type recordedCall struct {
	method string
	path   string
	body   string
}

type fakeRedfish struct {
	server *httptest.Server

	mu             sync.Mutex
	calls          []recordedCall
	powerState     string
	resetTypes     []string
	systemCount    int
	memoryMiB      []int
	processorCount int
	nicCount       int
	storageCount   int
	failService    bool
	failReset      bool
	failPatch      bool
}

func newFakeRedfish(t *testing.T) *fakeRedfish {
	t.Helper()
	f := &fakeRedfish{
		powerState:     "On",
		resetTypes:     []string{"On", "ForceOff", "ForceRestart"},
		systemCount:    1,
		memoryMiB:      []int{1024, 2048},
		processorCount: 2,
		nicCount:       1,
		storageCount:   1,
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeRedfish) config() RedfishConfig {
	u, err := url.Parse(f.server.URL)
	if err != nil {
		panic(err)
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil {
		panic(err)
	}
	var portNum int
	fmt.Sscanf(port, "%d", &portNum)
	return RedfishConfig{Address: host, Port: portNum, Insecure: true}
}

func (f *fakeRedfish) setPowerState(state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.powerState = state
}

func (f *fakeRedfish) recorded() []recordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func (f *fakeRedfish) callsTo(method, suffix string) []recordedCall {
	var out []recordedCall
	for _, c := range f.recorded() {
		if c.method == method && strings.HasSuffix(c.path, suffix) {
			out = append(out, c)
		}
	}
	return out
}

func writeFakeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func collectionMembers(base string, count int) map[string]interface{} {
	members := make([]map[string]string, 0, count)
	for i := 1; i <= count; i++ {
		members = append(members, map[string]string{"@odata.id": fmt.Sprintf("%s/%d", base, i)})
	}
	return map[string]interface{}{"Members": members, "Members@odata.count": len(members)}
}

func (f *fakeRedfish) handle(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.calls = append(f.calls, recordedCall{method: r.Method, path: r.URL.Path, body: string(body)})
	powerState := f.powerState
	resetTypes := append([]string(nil), f.resetTypes...)
	systemCount := f.systemCount
	memoryMiB := append([]int(nil), f.memoryMiB...)
	processorCount := f.processorCount
	nicCount := f.nicCount
	storageCount := f.storageCount
	failService := f.failService
	failReset := f.failReset
	failPatch := f.failPatch
	f.mu.Unlock()

	path := r.URL.Path

	switch r.Method {
	case http.MethodPost:
		if strings.HasSuffix(path, "/Actions/ComputerSystem.Reset") {
			if failReset {
				http.Error(w, "reset failed", http.StatusInternalServerError)
				return
			}
			writeFakeJSON(w, http.StatusOK, map[string]interface{}{})
			return
		}
		http.NotFound(w, r)
		return
	case http.MethodPatch:
		if failPatch {
			http.Error(w, "patch failed", http.StatusInternalServerError)
			return
		}
		writeFakeJSON(w, http.StatusOK, map[string]interface{}{})
		return
	}

	switch path {
	case "/redfish/v1", "/redfish/v1/":
		if failService {
			http.Error(w, "service unavailable", http.StatusInternalServerError)
			return
		}
		writeFakeJSON(w, http.StatusOK, map[string]interface{}{
			"@odata.id": "/redfish/v1",
			"Systems":   map[string]string{"@odata.id": "/redfish/v1/Systems"},
		})
	case "/redfish/v1/Systems":
		writeFakeJSON(w, http.StatusOK, collectionMembers("/redfish/v1/Systems", systemCount))
	case "/redfish/v1/Systems/1":
		writeFakeJSON(w, http.StatusOK, map[string]interface{}{
			"@odata.id":          "/redfish/v1/Systems/1",
			"Id":                 "1",
			"Name":               "fake-system",
			"Manufacturer":       "Acme",
			"Model":              "Model-X",
			"SerialNumber":       "SN-1234",
			"BiosVersion":        "2.1.0",
			"PowerState":         powerState,
			"Processors":         map[string]string{"@odata.id": "/redfish/v1/Systems/1/Processors"},
			"Memory":             map[string]string{"@odata.id": "/redfish/v1/Systems/1/Memory"},
			"EthernetInterfaces": map[string]string{"@odata.id": "/redfish/v1/Systems/1/EthernetInterfaces"},
			"Storage":            map[string]string{"@odata.id": "/redfish/v1/Systems/1/Storage"},
			"Actions": map[string]interface{}{
				"#ComputerSystem.Reset": map[string]interface{}{
					"target":                            "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset",
					"ResetType@Redfish.AllowableValues": resetTypes,
				},
			},
		})
	case "/redfish/v1/Systems/1/Processors":
		writeFakeJSON(w, http.StatusOK, collectionMembers(path, processorCount))
	case "/redfish/v1/Systems/1/Memory":
		writeFakeJSON(w, http.StatusOK, collectionMembers(path, len(memoryMiB)))
	case "/redfish/v1/Systems/1/EthernetInterfaces":
		writeFakeJSON(w, http.StatusOK, collectionMembers(path, nicCount))
	case "/redfish/v1/Systems/1/Storage":
		writeFakeJSON(w, http.StatusOK, collectionMembers(path, storageCount))
	default:
		if strings.HasPrefix(path, "/redfish/v1/Systems/1/Memory/") {
			var idx int
			_, err := fmt.Sscanf(strings.TrimPrefix(path, "/redfish/v1/Systems/1/Memory/"), "%d", &idx)
			if err != nil || idx < 1 || idx > len(memoryMiB) {
				http.NotFound(w, r)
				return
			}
			writeFakeJSON(w, http.StatusOK, map[string]interface{}{
				"@odata.id":   path,
				"Id":          fmt.Sprintf("%d", idx),
				"CapacityMiB": memoryMiB[idx-1],
			})
			return
		}
		if strings.HasPrefix(path, "/redfish/v1/Systems/1/") {
			writeFakeJSON(w, http.StatusOK, map[string]interface{}{"@odata.id": path, "Id": path})
			return
		}
		http.NotFound(w, r)
	}
}

func TestNewRedfishDriverConnects(t *testing.T) {
	f := newFakeRedfish(t)
	d, err := NewRedfishDriver(f.config())
	if err != nil {
		t.Fatalf("NewRedfishDriver: %v", err)
	}
	rd, ok := d.(*redfishDriver)
	if !ok {
		t.Fatalf("driver type = %T", d)
	}
	if rd.system == nil || rd.system.Manufacturer != "Acme" {
		t.Fatalf("unexpected system: %+v", rd.system)
	}
}

func TestNewRedfishDriverServiceRootFailure(t *testing.T) {
	f := newFakeRedfish(t)
	f.failService = true
	if _, err := NewRedfishDriver(f.config()); err == nil || !strings.Contains(err.Error(), "failed to connect to redfish") {
		t.Fatalf("err = %v", err)
	}
}

func TestNewRedfishDriverNoSystems(t *testing.T) {
	f := newFakeRedfish(t)
	f.systemCount = 0
	if _, err := NewRedfishDriver(f.config()); err == nil || !strings.Contains(err.Error(), "no systems found") {
		t.Fatalf("err = %v", err)
	}
}

func TestRedfishGetPowerState(t *testing.T) {
	cases := []struct {
		state string
		want  bmc.PowerState
	}{
		{"On", bmc.PowerStateOn},
		{"Off", bmc.PowerStateOff},
		{"PoweringOn", bmc.PowerStateUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.state, func(t *testing.T) {
			f := newFakeRedfish(t)
			f.powerState = tc.state
			d, err := NewRedfishDriver(f.config())
			if err != nil {
				t.Fatalf("NewRedfishDriver: %v", err)
			}
			got, err := d.GetPowerState(context.Background())
			if err != nil {
				t.Fatalf("GetPowerState: %v", err)
			}
			if got != tc.want {
				t.Fatalf("state = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRedfishPowerOperations(t *testing.T) {
	f := newFakeRedfish(t)
	d, err := NewRedfishDriver(f.config())
	if err != nil {
		t.Fatalf("NewRedfishDriver: %v", err)
	}

	for _, tc := range []struct {
		name  string
		call  func() error
		reset string
	}{
		{"on", func() error { return d.PowerOn(context.Background()) }, "On"},
		{"off", func() error { return d.PowerOff(context.Background()) }, "ForceOff"},
		{"reboot", func() error { return d.Reboot(context.Background()) }, "ForceRestart"},
	} {
		if err := tc.call(); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		calls := f.callsTo(http.MethodPost, "/Actions/ComputerSystem.Reset")
		last := calls[len(calls)-1]
		if !strings.Contains(last.body, fmt.Sprintf(`"ResetType":%q`, tc.reset)) {
			t.Fatalf("%s body = %s", tc.name, last.body)
		}
	}
}

func TestRedfishPowerOperationUnsupportedReset(t *testing.T) {
	f := newFakeRedfish(t)
	f.resetTypes = []string{"ForceOff"}
	d, err := NewRedfishDriver(f.config())
	if err != nil {
		t.Fatalf("NewRedfishDriver: %v", err)
	}
	if err := d.PowerOn(context.Background()); err == nil {
		t.Fatal("expected unsupported reset error")
	}
}

func TestRedfishPowerOperationServerError(t *testing.T) {
	f := newFakeRedfish(t)
	d, err := NewRedfishDriver(f.config())
	if err != nil {
		t.Fatalf("NewRedfishDriver: %v", err)
	}
	f.failReset = true
	if err := d.PowerOff(context.Background()); err == nil {
		t.Fatal("expected reset error")
	}
}

func TestRedfishSetBootDevice(t *testing.T) {
	f := newFakeRedfish(t)
	d, err := NewRedfishDriver(f.config())
	if err != nil {
		t.Fatalf("NewRedfishDriver: %v", err)
	}

	if err := d.SetBootDevice(context.Background(), bmc.BootDeviceDisk, false); err != nil {
		t.Fatalf("SetBootDevice: %v", err)
	}
	patch := f.callsTo(http.MethodPatch, "/redfish/v1/Systems/1")
	if len(patch) != 1 {
		t.Fatalf("patch calls = %d", len(patch))
	}
	if !strings.Contains(patch[0].body, `"BootSourceOverrideTarget":"Hdd"`) ||
		!strings.Contains(patch[0].body, `"BootSourceOverrideEnabled":"Once"`) {
		t.Fatalf("body = %s", patch[0].body)
	}

	if err := d.SetBootDevice(context.Background(), bmc.BootDevicePxe, true); err != nil {
		t.Fatalf("SetBootDevice: %v", err)
	}
	patch = f.callsTo(http.MethodPatch, "/redfish/v1/Systems/1")
	if !strings.Contains(patch[1].body, `"BootSourceOverrideEnabled":"Continuous"`) {
		t.Fatalf("body = %s", patch[1].body)
	}
}

func TestRedfishSetBootDeviceServerError(t *testing.T) {
	f := newFakeRedfish(t)
	d, err := NewRedfishDriver(f.config())
	if err != nil {
		t.Fatalf("NewRedfishDriver: %v", err)
	}
	f.failPatch = true
	if err := d.SetBootDevice(context.Background(), bmc.BootDevicePxe, false); err == nil {
		t.Fatal("expected patch error")
	}
}

func TestRedfishGetInventory(t *testing.T) {
	f := newFakeRedfish(t)
	d, err := NewRedfishDriver(f.config())
	if err != nil {
		t.Fatalf("NewRedfishDriver: %v", err)
	}

	inv, err := d.GetInventory(context.Background())
	if err != nil {
		t.Fatalf("GetInventory: %v", err)
	}
	if inv.Manufacturer != "Acme" || inv.Model != "Model-X" || inv.SerialNumber != "SN-1234" {
		t.Fatalf("identity = %+v", inv)
	}
	if inv.FirmwareVersion != "2.1.0" {
		t.Fatalf("firmware = %q", inv.FirmwareVersion)
	}
	if inv.CPUCount != 2 {
		t.Fatalf("cpus = %d", inv.CPUCount)
	}
	if want := int64(3 * 1024 * 1024 * 1024); inv.MemoryBytes != want {
		t.Fatalf("memory = %d, want %d", inv.MemoryBytes, want)
	}
	if inv.NICCount != 1 || inv.StorageCount != 1 {
		t.Fatalf("nic/storage = %d/%d", inv.NICCount, inv.StorageCount)
	}
}

func TestRedfishGetInventorySkipsEmptyMemory(t *testing.T) {
	f := newFakeRedfish(t)
	f.memoryMiB = []int{0, 512}
	f.processorCount = 0
	f.nicCount = 0
	f.storageCount = 0
	d, err := NewRedfishDriver(f.config())
	if err != nil {
		t.Fatalf("NewRedfishDriver: %v", err)
	}
	inv, err := d.GetInventory(context.Background())
	if err != nil {
		t.Fatalf("GetInventory: %v", err)
	}
	if inv.MemoryBytes != 512*1024*1024 {
		t.Fatalf("memory = %d", inv.MemoryBytes)
	}
	if inv.CPUCount != 0 || inv.NICCount != 0 || inv.StorageCount != 0 {
		t.Fatalf("counts = %+v", inv)
	}
}

func TestRedfishClose(t *testing.T) {
	f := newFakeRedfish(t)
	d, err := NewRedfishDriver(f.config())
	if err != nil {
		t.Fatalf("NewRedfishDriver: %v", err)
	}
	if err := d.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestMapBootDevice(t *testing.T) {
	cases := map[bmc.BootDevice]redfish.BootSourceOverrideTarget{
		bmc.BootDevicePxe:   redfish.PxeBootSourceOverrideTarget,
		bmc.BootDeviceDisk:  redfish.HddBootSourceOverrideTarget,
		bmc.BootDeviceCdrom: redfish.CdBootSourceOverrideTarget,
		bmc.BootDeviceUsb:   redfish.UsbBootSourceOverrideTarget,
		bmc.BootDeviceBios:  redfish.BiosSetupBootSourceOverrideTarget,
		bmc.BootDeviceNone:  redfish.NoneBootSourceOverrideTarget,
		"floppy":            redfish.PxeBootSourceOverrideTarget,
	}
	for device, want := range cases {
		if got := mapBootDevice(device); got != want {
			t.Fatalf("mapBootDevice(%q) = %q, want %q", device, got, want)
		}
	}
}
