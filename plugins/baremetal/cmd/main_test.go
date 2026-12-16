package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/horizon/orion/plugins/baremetal/bmc"
	"github.com/horizon/orion/sdk/go/plugin"
)

type fakeDriver struct {
	powerState    bmc.PowerState
	powerStateErr error
	inventory     *bmc.Inventory
	inventoryErr  error

	powerOnErr  error
	powerOffErr error
	rebootErr   error
	bootErr     error
	closeErr    error

	lastBootDevice bmc.BootDevice
	lastPersistent bool
	closed         bool
	powerOnCalls   int
	powerOffCalls  int
	rebootCalls    int
}

func (f *fakeDriver) PowerOn(context.Context) error {
	f.powerOnCalls++
	return f.powerOnErr
}

func (f *fakeDriver) PowerOff(context.Context) error {
	f.powerOffCalls++
	return f.powerOffErr
}

func (f *fakeDriver) Reboot(context.Context) error {
	f.rebootCalls++
	return f.rebootErr
}

func (f *fakeDriver) GetPowerState(context.Context) (bmc.PowerState, error) {
	return f.powerState, f.powerStateErr
}

func (f *fakeDriver) SetBootDevice(_ context.Context, device bmc.BootDevice, persistent bool) error {
	f.lastBootDevice = device
	f.lastPersistent = persistent
	return f.bootErr
}

func (f *fakeDriver) GetInventory(context.Context) (*bmc.Inventory, error) {
	return f.inventory, f.inventoryErr
}

func (f *fakeDriver) Close(context.Context) error {
	f.closed = true
	return f.closeErr
}

func storeDriver(t *testing.T, name string, drv bmc.Driver) {
	t.Helper()
	_drivers.Store(name, drv)
	t.Cleanup(func() { _drivers.Delete(name) })
}

func requestPayload(t *testing.T, input map[string]interface{}) *plugin.ResourceRequest {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return &plugin.ResourceRequest{Payload: body}
}

func decodeResult(t *testing.T, resp *plugin.ResourceResponse) map[string]interface{} {
	t.Helper()
	if resp.Result == nil {
		t.Fatal("response has no result")
	}
	var out map[string]interface{}
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	return out
}

func requireFailure(t *testing.T, resp *plugin.ResourceResponse, substring string) {
	t.Helper()
	if resp.Success {
		t.Fatal("expected failure")
	}
	if resp.Error == nil {
		t.Fatal("failure without error")
	}
	if !strings.Contains(resp.Error.Message, substring) {
		t.Fatalf("error = %q, want substring %q", resp.Error.Message, substring)
	}
}

func newFakeRedfishServer(t *testing.T) (string, int) {
	t.Helper()
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, v interface{}) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/redfish/v1/", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redfish/v1/":
			write(w, map[string]interface{}{
				"@odata.id": "/redfish/v1/",
				"Systems":   map[string]string{"@odata.id": "/redfish/v1/Systems"},
			})
		case "/redfish/v1/Systems":
			write(w, map[string]interface{}{
				"Members":             []map[string]string{{"@odata.id": "/redfish/v1/Systems/1"}},
				"Members@odata.count": 1,
			})
		case "/redfish/v1/Systems/1":
			write(w, map[string]interface{}{
				"@odata.id":    "/redfish/v1/Systems/1",
				"Manufacturer": "Acme",
				"Model":        "Model-X",
				"SerialNumber": "SN-1",
				"PowerState":   "On",
			})
		default:
			http.NotFound(w, r)
		}
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse server url: %v", err)
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatalf("split host: %v", err)
	}
	var portNum int
	fmt.Sscanf(port, "%d", &portNum)
	return host, portNum
}

func TestAdapt(t *testing.T) {
	called := false
	handler := adapt(func(context.Context, *plugin.ResourceRequest) *plugin.ResourceResponse {
		called = true
		return &plugin.ResourceResponse{Success: true}
	})
	resp, err := handler(context.Background(), &plugin.ResourceRequest{})
	if err != nil {
		t.Fatalf("adapt handler error: %v", err)
	}
	if !called || !resp.Success {
		t.Fatalf("called = %v, resp = %+v", called, resp)
	}
}

func TestHandleCreateInvalidPayload(t *testing.T) {
	resp := handleCreate(context.Background(), &plugin.ResourceRequest{Payload: []byte("not json")})
	requireFailure(t, resp, "invalid character")
}

func TestHandleCreateRequiresName(t *testing.T) {
	resp := handleCreate(context.Background(), requestPayload(t, map[string]interface{}{"protocol": "redfish"}))
	requireFailure(t, resp, "name is required")
}

func TestHandleCreateUnsupportedProtocol(t *testing.T) {
	resp := handleCreate(context.Background(), requestPayload(t, map[string]interface{}{
		"name":     "node-1",
		"protocol": "snmp",
	}))
	requireFailure(t, resp, "failed to create driver: unsupported protocol: snmp")
}

func TestHandleCreateRedfish(t *testing.T) {
	address, port := newFakeRedfishServer(t)
	resp := handleCreate(context.Background(), requestPayload(t, map[string]interface{}{
		"name":     "node-redfish",
		"address":  address,
		"port":     float64(port),
		"insecure": true,
	}))
	t.Cleanup(func() { _drivers.Delete("node-redfish") })
	if !resp.Success {
		t.Fatalf("create failed: %+v", resp.Error)
	}
	result := decodeResult(t, resp)
	if result["id"] != "node-redfish" || result["protocol"] != "redfish" {
		t.Fatalf("result = %+v", result)
	}
	if result["power_state"] != string(bmc.PowerStateOn) || result["status"] != "enrolling" {
		t.Fatalf("result = %+v", result)
	}
	if result["manufacturer"] != "Acme" {
		t.Fatalf("inventory not applied: %+v", result)
	}
	if _, ok := _drivers.Load("node-redfish"); !ok {
		t.Fatal("driver not registered")
	}
}

func TestHandleGetInvalidPayload(t *testing.T) {
	requireFailure(t, handleGet(context.Background(), &plugin.ResourceRequest{Payload: []byte("{")}), "unexpected end of JSON input")
}

func TestHandleGetRequiresIdentifier(t *testing.T) {
	requireFailure(t, handleGet(context.Background(), requestPayload(t, map[string]interface{}{})), "id or name required")
}

func TestHandleGetNotFound(t *testing.T) {
	requireFailure(t, handleGet(context.Background(), requestPayload(t, map[string]interface{}{"name": "missing"})), "node not found: missing")
}

func TestHandleGetSuccess(t *testing.T) {
	drv := &fakeDriver{
		powerState: bmc.PowerStateOn,
		inventory: &bmc.Inventory{
			Manufacturer: "Acme",
			Model:        "Model-X",
			SerialNumber: "SN-1",
			CPUCount:     8,
			MemoryBytes:  1024,
			NICCount:     2,
			StorageCount: 1,
		},
	}
	storeDriver(t, "node-1", drv)

	resp := handleGet(context.Background(), requestPayload(t, map[string]interface{}{"id": "node-1"}))
	if !resp.Success {
		t.Fatalf("get failed: %+v", resp.Error)
	}
	result := decodeResult(t, resp)
	if result["id"] != "node-1" || result["power_state"] != "on" {
		t.Fatalf("result = %+v", result)
	}
	if result["cpu_count"] != float64(8) || result["memory_bytes"] != float64(1024) {
		t.Fatalf("inventory = %+v", result)
	}
}

func TestHandleGetPowerStateError(t *testing.T) {
	storeDriver(t, "node-1", &fakeDriver{powerStateErr: errors.New("bmc offline")})
	requireFailure(t, handleGet(context.Background(), requestPayload(t, map[string]interface{}{"name": "node-1"})), "failed to get power state: bmc offline")
}

func TestHandleGetInventoryError(t *testing.T) {
	storeDriver(t, "node-1", &fakeDriver{inventoryErr: errors.New("no inventory")})
	requireFailure(t, handleGet(context.Background(), requestPayload(t, map[string]interface{}{"name": "node-1"})), "failed to get inventory: no inventory")
}

func TestHandleDeleteInvalidPayload(t *testing.T) {
	requireFailure(t, handleDelete(context.Background(), &plugin.ResourceRequest{Payload: []byte("x")}), "invalid character")
}

func TestHandleDeleteNotFound(t *testing.T) {
	requireFailure(t, handleDelete(context.Background(), requestPayload(t, map[string]interface{}{"name": "missing"})), "node not found: missing")
}

func TestHandleDeleteSuccess(t *testing.T) {
	drv := &fakeDriver{}
	storeDriver(t, "node-1", drv)

	resp := handleDelete(context.Background(), requestPayload(t, map[string]interface{}{"name": "node-1"}))
	if !resp.Success {
		t.Fatalf("delete failed: %+v", resp.Error)
	}
	if !drv.closed {
		t.Fatal("driver not closed")
	}
	if _, ok := _drivers.Load("node-1"); ok {
		t.Fatal("driver still registered")
	}
	result := decodeResult(t, resp)
	if result["status"] != "deleted" {
		t.Fatalf("result = %+v", result)
	}
}

func TestHandlePowerActions(t *testing.T) {
	cases := []struct {
		name   string
		handle func(context.Context, *plugin.ResourceRequest) *plugin.ResourceResponse
		calls  func(*fakeDriver) int
	}{
		{"power on", handlePowerOn, func(d *fakeDriver) int { return d.powerOnCalls }},
		{"power off", handlePowerOff, func(d *fakeDriver) int { return d.powerOffCalls }},
		{"reboot", handleReboot, func(d *fakeDriver) int { return d.rebootCalls }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			drv := &fakeDriver{powerState: bmc.PowerStateOff}
			storeDriver(t, "node-1", drv)
			resp := tc.handle(context.Background(), requestPayload(t, map[string]interface{}{"id": "node-1"}))
			if !resp.Success {
				t.Fatalf("action failed: %+v", resp.Error)
			}
			if tc.calls(drv) != 1 {
				t.Fatalf("action calls = %d", tc.calls(drv))
			}
			result := decodeResult(t, resp)
			if result["status"] != "applied" || result["power_state"] != "off" {
				t.Fatalf("result = %+v", result)
			}
		})
	}
}

func TestHandlePowerActionErrors(t *testing.T) {
	cases := []struct {
		name   string
		handle func(context.Context, *plugin.ResourceRequest) *plugin.ResourceResponse
		drv    *fakeDriver
	}{
		{"on", handlePowerOn, &fakeDriver{powerOnErr: errors.New("denied")}},
		{"off", handlePowerOff, &fakeDriver{powerOffErr: errors.New("denied")}},
		{"reboot", handleReboot, &fakeDriver{rebootErr: errors.New("denied")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			storeDriver(t, "node-1", tc.drv)
			requireFailure(t, tc.handle(context.Background(), requestPayload(t, map[string]interface{}{"name": "node-1"})), "power action failed: denied")
		})
	}
}

func TestHandlePowerActionValidation(t *testing.T) {
	requireFailure(t, handlePowerOn(context.Background(), &plugin.ResourceRequest{Payload: []byte("bad")}), "invalid character")
	requireFailure(t, handlePowerOn(context.Background(), requestPayload(t, map[string]interface{}{})), "id or name required")
	requireFailure(t, handlePowerOn(context.Background(), requestPayload(t, map[string]interface{}{"name": "missing"})), "node not found: missing")
}

func TestHandleSetBootDevice(t *testing.T) {
	drv := &fakeDriver{}
	storeDriver(t, "node-1", drv)

	resp := handleSetBootDevice(context.Background(), requestPayload(t, map[string]interface{}{
		"name":        "node-1",
		"boot_device": "pxe",
		"persistent":  true,
	}))
	if !resp.Success {
		t.Fatalf("set boot device failed: %+v", resp.Error)
	}
	if drv.lastBootDevice != bmc.BootDevicePxe || !drv.lastPersistent {
		t.Fatalf("boot device = %q persistent=%v", drv.lastBootDevice, drv.lastPersistent)
	}
	result := decodeResult(t, resp)
	if result["boot_device"] != "pxe" || result["persistent"] != true {
		t.Fatalf("result = %+v", result)
	}
}

func TestHandleSetBootDeviceErrors(t *testing.T) {
	requireFailure(t, handleSetBootDevice(context.Background(), &plugin.ResourceRequest{Payload: []byte("bad")}), "invalid character")
	requireFailure(t, handleSetBootDevice(context.Background(), requestPayload(t, map[string]interface{}{})), "id or name required")
	requireFailure(t, handleSetBootDevice(context.Background(), requestPayload(t, map[string]interface{}{"name": "missing"})), "node not found: missing")

	storeDriver(t, "node-1", &fakeDriver{bootErr: errors.New("denied")})
	requireFailure(t, handleSetBootDevice(context.Background(), requestPayload(t, map[string]interface{}{"name": "node-1"})), "failed to set boot device: denied")
}

func TestHandleGetInventory(t *testing.T) {
	drv := &fakeDriver{inventory: &bmc.Inventory{
		Manufacturer:    "Acme",
		Model:           "Model-X",
		SerialNumber:    "SN-1",
		FirmwareVersion: "2.1.0",
		CPUCount:        4,
		MemoryBytes:     2048,
		NICCount:        2,
		StorageCount:    3,
	}}
	storeDriver(t, "node-1", drv)

	resp := handleGetInventory(context.Background(), requestPayload(t, map[string]interface{}{"name": "node-1"}))
	if !resp.Success {
		t.Fatalf("inventory failed: %+v", resp.Error)
	}
	result := decodeResult(t, resp)
	if result["serial_number"] != "SN-1" || result["firmware_version"] != "2.1.0" {
		t.Fatalf("result = %+v", result)
	}
	if result["cpu_count"] != float64(4) || result["storage_count"] != float64(3) {
		t.Fatalf("result = %+v", result)
	}
}

func TestHandleGetInventoryErrors(t *testing.T) {
	requireFailure(t, handleGetInventory(context.Background(), &plugin.ResourceRequest{Payload: []byte("bad")}), "invalid character")
	requireFailure(t, handleGetInventory(context.Background(), requestPayload(t, map[string]interface{}{})), "id or name required")
	requireFailure(t, handleGetInventory(context.Background(), requestPayload(t, map[string]interface{}{"name": "missing"})), "node not found: missing")

	storeDriver(t, "node-1", &fakeDriver{inventoryErr: errors.New("unavailable")})
	requireFailure(t, handleGetInventory(context.Background(), requestPayload(t, map[string]interface{}{"name": "node-1"})), "failed to get inventory: unavailable")
}

func TestHandleProvision(t *testing.T) {
	drv := &fakeDriver{}
	storeDriver(t, "node-1", drv)

	resp := handleProvision(context.Background(), requestPayload(t, map[string]interface{}{"name": "node-1"}))
	if !resp.Success {
		t.Fatalf("provision failed: %+v", resp.Error)
	}
	if drv.lastBootDevice != bmc.BootDevicePxe || drv.lastPersistent {
		t.Fatalf("boot device = %q persistent=%v", drv.lastBootDevice, drv.lastPersistent)
	}
	if drv.powerOnCalls != 1 {
		t.Fatalf("power on calls = %d", drv.powerOnCalls)
	}
	result := decodeResult(t, resp)
	if result["status"] != "provisioning" || result["boot_device"] != "pxe" {
		t.Fatalf("result = %+v", result)
	}
}

func TestHandleProvisionErrors(t *testing.T) {
	requireFailure(t, handleProvision(context.Background(), &plugin.ResourceRequest{Payload: []byte("bad")}), "invalid character")
	requireFailure(t, handleProvision(context.Background(), requestPayload(t, map[string]interface{}{})), "id or name required")
	requireFailure(t, handleProvision(context.Background(), requestPayload(t, map[string]interface{}{"name": "missing"})), "node not found: missing")

	storeDriver(t, "boot-fails", &fakeDriver{bootErr: errors.New("pxe denied")})
	requireFailure(t, handleProvision(context.Background(), requestPayload(t, map[string]interface{}{"name": "boot-fails"})), "failed to prepare PXE boot: pxe denied")

	storeDriver(t, "power-fails", &fakeDriver{powerOnErr: errors.New("no power")})
	requireFailure(t, handleProvision(context.Background(), requestPayload(t, map[string]interface{}{"name": "power-fails"})), "failed to power on for provisioning: no power")
}

func TestHandleDeprovision(t *testing.T) {
	drv := &fakeDriver{}
	storeDriver(t, "node-1", drv)

	resp := handleDeprovision(context.Background(), requestPayload(t, map[string]interface{}{"id": "node-1"}))
	if !resp.Success {
		t.Fatalf("deprovision failed: %+v", resp.Error)
	}
	if drv.powerOffCalls != 1 {
		t.Fatalf("power off calls = %d", drv.powerOffCalls)
	}
	result := decodeResult(t, resp)
	if result["status"] != "deprovisioned" {
		t.Fatalf("result = %+v", result)
	}
}

func TestHandleDeprovisionErrors(t *testing.T) {
	requireFailure(t, handleDeprovision(context.Background(), requestPayload(t, map[string]interface{}{"name": "missing"})), "node not found: missing")

	storeDriver(t, "node-1", &fakeDriver{powerOffErr: errors.New("stuck")})
	requireFailure(t, handleDeprovision(context.Background(), requestPayload(t, map[string]interface{}{"name": "node-1"})), "failed to power off during deprovisioning: stuck")
}

func TestDriverForRequestInvalidDriver(t *testing.T) {
	_drivers.Store("bogus", "not-a-driver")
	t.Cleanup(func() { _drivers.Delete("bogus") })

	_, _, err := driverForRequest(requestPayload(t, map[string]interface{}{"name": "bogus"}))
	if err == nil || !strings.Contains(err.Error(), "invalid driver for node: bogus") {
		t.Fatalf("err = %v", err)
	}
}

func TestExtractDriverConfig(t *testing.T) {
	cfg := extractDriverConfig(map[string]interface{}{
		"address":   "bmc.example.com",
		"username":  "admin",
		"password":  "secret",
		"interface": "lanplus",
		"port":      623.0,
		"insecure":  true,
		"ignored":   []string{"x"},
	})
	if cfg["address"] != "bmc.example.com" || cfg["username"] != "admin" {
		t.Fatalf("cfg = %+v", cfg)
	}
	if cfg["password"] != "secret" || cfg["interface"] != "lanplus" {
		t.Fatalf("cfg = %+v", cfg)
	}
	if cfg["port"] != 623 || cfg["insecure"] != true {
		t.Fatalf("cfg = %+v", cfg)
	}
	if _, ok := cfg["ignored"]; ok {
		t.Fatalf("unexpected key: %+v", cfg)
	}

	empty := extractDriverConfig(map[string]interface{}{"address": 42, "port": "623", "interface": nil})
	if len(empty) != 0 {
		t.Fatalf("empty cfg = %+v", empty)
	}
}

func TestParseBootDevice(t *testing.T) {
	cases := map[string]bmc.BootDevice{
		"pxe":     bmc.BootDevicePxe,
		"PXE":     bmc.BootDevicePxe,
		"network": bmc.BootDevicePxe,
		"Network": bmc.BootDevicePxe,
		"disk":    bmc.BootDeviceDisk,
		"Disk":    bmc.BootDeviceDisk,
		"hd":      bmc.BootDeviceDisk,
		"HDD":     bmc.BootDeviceDisk,
		"sda":     bmc.BootDeviceDisk,
		"cdrom":   bmc.BootDeviceCdrom,
		"CDROM":   bmc.BootDeviceCdrom,
		"cd":      bmc.BootDeviceCdrom,
		"dvd":     bmc.BootDeviceCdrom,
		"DVD":     bmc.BootDeviceCdrom,
		"usb":     bmc.BootDeviceUsb,
		"USB":     bmc.BootDeviceUsb,
		"bios":    bmc.BootDeviceBios,
		"BIOS":    bmc.BootDeviceBios,
		"setup":   bmc.BootDeviceBios,
		"none":    bmc.BootDeviceNone,
		"None":    bmc.BootDeviceNone,
		"floppy":  bmc.BootDevicePxe,
		"":        bmc.BootDevicePxe,
	}
	for input, want := range cases {
		if got := parseBootDevice(input); got != want {
			t.Fatalf("parseBootDevice(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestResponseErrorMessage(t *testing.T) {
	if got := responseErrorMessage(nil); got != "operation failed" {
		t.Fatalf("nil error message = %q", got)
	}
	if got := responseErrorMessage(&plugin.Error{Message: "boom"}); got != "boom" {
		t.Fatalf("message = %q", got)
	}
}

func TestErrorResponse(t *testing.T) {
	resp := errorResponse(errors.New("boom"))
	if resp.Success || resp.Error == nil || resp.Error.Code != "OPERATION_FAILED" || resp.Error.Message != "boom" {
		t.Fatalf("resp = %+v", resp)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

type apiEnvelope struct {
	Success bool      `json:"success"`
	Data    string    `json:"data"`
	Error   *apiError `json:"error"`
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func decodeAPI(t *testing.T, rec *httptest.ResponseRecorder) (apiEnvelope, map[string]interface{}) {
	t.Helper()
	var env apiEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode api body %q: %v", rec.Body.String(), err)
	}
	var data map[string]interface{}
	if env.Data != "" {
		raw, err := base64.StdEncoding.DecodeString(env.Data)
		if err != nil {
			t.Fatalf("decode api data: %v", err)
		}
		if err := json.Unmarshal(raw, &data); err != nil {
			t.Fatalf("decode api result %q: %v", string(raw), err)
		}
	}
	return env, data
}

func requireAPIError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	env, _ := decodeAPI(t, rec)
	if rec.Code != status {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if env.Success || env.Error == nil || env.Error.Code != code {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestHTTPAPICreate(t *testing.T) {
	address, port := newFakeRedfishServer(t)
	name := "http-node"
	t.Cleanup(func() { _drivers.Delete(name) })

	body := fmt.Sprintf(`{"name":%q,"address":%q,"port":%d,"insecure":true}`, name, address, port)
	rec := httptest.NewRecorder()
	httpAPIHandleCreate(rec, httptest.NewRequest(http.MethodPost, "/nodes", strings.NewReader(body)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	env, data := decodeAPI(t, rec)
	if !env.Success || data["status"] != "enrolling" {
		t.Fatalf("body = %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	httpAPIHandleCreate(rec, httptest.NewRequest(http.MethodPost, "/nodes", strings.NewReader(`{"name":"bad","protocol":"snmp"}`)))
	requireAPIError(t, rec, http.StatusInternalServerError, "CREATE_FAILED")

	req := httptest.NewRequest(http.MethodPost, "/nodes", nil)
	req.Body = io.NopCloser(failingReader{})
	rec = httptest.NewRecorder()
	httpAPIHandleCreate(rec, req)
	requireAPIError(t, rec, http.StatusBadRequest, "INVALID_BODY")
}

func TestHTTPAPIGet(t *testing.T) {
	router := chi.NewRouter()
	router.Get("/nodes/{name}", httpAPIHandleGet)

	storeDriver(t, "node-1", &fakeDriver{powerState: bmc.PowerStateOn, inventory: &bmc.Inventory{Manufacturer: "Acme"}})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/nodes/node-1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	env, data := decodeAPI(t, rec)
	if !env.Success || data["power_state"] != "on" || data["manufacturer"] != "Acme" {
		t.Fatalf("body = %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/nodes/missing", nil))
	requireAPIError(t, rec, http.StatusNotFound, "NOT_FOUND")

	rec = httptest.NewRecorder()
	httpAPIHandleGet(rec, httptest.NewRequest(http.MethodGet, "/nodes/", nil))
	requireAPIError(t, rec, http.StatusBadRequest, "MISSING_NAME")
}

func TestHTTPAPIDelete(t *testing.T) {
	router := chi.NewRouter()
	router.Delete("/nodes/{name}", httpAPIHandleDelete)

	storeDriver(t, "node-1", &fakeDriver{})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/nodes/node-1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	env, data := decodeAPI(t, rec)
	if !env.Success || data["status"] != "deleted" {
		t.Fatalf("body = %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/nodes/missing", nil))
	requireAPIError(t, rec, http.StatusInternalServerError, "DELETE_FAILED")

	rec = httptest.NewRecorder()
	httpAPIHandleDelete(rec, httptest.NewRequest(http.MethodDelete, "/nodes/", nil))
	requireAPIError(t, rec, http.StatusBadRequest, "MISSING_NAME")
}

func TestHTTPAPIPower(t *testing.T) {
	router := chi.NewRouter()
	router.Post("/nodes/{name}/power", httpAPIHandlePower)

	drv := &fakeDriver{powerState: bmc.PowerStateOn}
	storeDriver(t, "node-1", drv)

	for _, action := range []string{"on", "off", "reboot"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/nodes/node-1/power", strings.NewReader(fmt.Sprintf(`{"action":%q}`, action))))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d, body = %s", action, rec.Code, rec.Body.String())
		}
		env, data := decodeAPI(t, rec)
		if !env.Success || data["status"] != "applied" {
			t.Fatalf("%s body = %s", action, rec.Body.String())
		}
	}

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/nodes/node-1/power", strings.NewReader(`{"action":"cycle"}`)))
	requireAPIError(t, rec, http.StatusBadRequest, "INVALID_ACTION")

	rec = httptest.NewRecorder()
	httpAPIHandlePower(rec, httptest.NewRequest(http.MethodPost, "/nodes/", strings.NewReader(`{"action":"on"}`)))
	requireAPIError(t, rec, http.StatusBadRequest, "MISSING_NAME")

	storeDriver(t, "broken", &fakeDriver{powerOnErr: errors.New("denied")})
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/nodes/broken/power", strings.NewReader(`{"action":"on"}`)))
	requireAPIError(t, rec, http.StatusInternalServerError, "POWER_FAILED")
}

func TestHTTPAPIBootDevice(t *testing.T) {
	router := chi.NewRouter()
	router.Put("/nodes/{name}/boot", httpAPIHandleBootDevice)

	drv := &fakeDriver{}
	storeDriver(t, "node-1", drv)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/nodes/node-1/boot", strings.NewReader(`{"boot_device":"disk","persistent":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	env, data := decodeAPI(t, rec)
	if !env.Success || data["boot_device"] != "disk" {
		t.Fatalf("body = %s", rec.Body.String())
	}
	if drv.lastBootDevice != bmc.BootDeviceDisk || !drv.lastPersistent {
		t.Fatalf("driver boot = %q persistent=%v", drv.lastBootDevice, drv.lastPersistent)
	}

	rec = httptest.NewRecorder()
	httpAPIHandleBootDevice(rec, httptest.NewRequest(http.MethodPut, "/nodes/", strings.NewReader(`{}`)))
	requireAPIError(t, rec, http.StatusBadRequest, "MISSING_NAME")

	storeDriver(t, "broken", &fakeDriver{bootErr: errors.New("denied")})
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/nodes/broken/boot", strings.NewReader(`{"boot_device":"pxe"}`)))
	requireAPIError(t, rec, http.StatusInternalServerError, "BOOT_DEVICE_FAILED")
}
