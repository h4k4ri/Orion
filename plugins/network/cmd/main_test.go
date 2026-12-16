package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/horizon/orion/sdk/go/plugin"
)

const fakeScript = `#!/bin/sh
{
  printf '%s' "${0##*/}"
  for a in "$@"; do printf '|%s' "$a"; done
  printf '\n'
} >> "$FAKE_LOG"
printf '%s' "$FAKE_OUT"
if [ "${FAKE_EXIT:-0}" -ne 0 ]; then
  printf 'boom' >&2
fi
exit "${FAKE_EXIT:-0}"
`

type fakeCLI struct {
	logPath string
}

func setupFakeCLI(t *testing.T) *fakeCLI {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"ovn-nbctl", "ovs-vsctl"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(fakeScript), 0o755); err != nil {
			t.Fatalf("write fake %s: %v", name, err)
		}
	}
	logPath := filepath.Join(dir, "calls.log")
	t.Setenv("PATH", dir)
	t.Setenv("FAKE_LOG", logPath)
	t.Setenv("FAKE_OUT", "")
	t.Setenv("FAKE_EXIT", "0")
	return &fakeCLI{logPath: logPath}
}

func (f *fakeCLI) calls(t *testing.T) [][]string {
	t.Helper()
	raw, err := os.ReadFile(f.logPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read calls: %v", err)
	}
	var out [][]string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		out = append(out, strings.Split(line, "|"))
	}
	return out
}

func (f *fakeCLI) requireSingleCall(t *testing.T, want ...string) {
	t.Helper()
	calls := f.calls(t)
	if len(calls) != 1 {
		t.Fatalf("calls = %v", calls)
	}
	if strings.Join(calls[0], " ") != strings.Join(want, " ") {
		t.Fatalf("call = %v, want %v", calls[0], want)
	}
}

func (f *fakeCLI) requireNoCalls(t *testing.T) {
	t.Helper()
	if calls := f.calls(t); len(calls) != 0 {
		t.Fatalf("unexpected calls: %v", calls)
	}
}

func requestPayload(t *testing.T, input map[string]interface{}) *plugin.ResourceRequest {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return &plugin.ResourceRequest{Payload: body}
}

func run(t *testing.T, fn func(context.Context, *plugin.ResourceRequest) (*plugin.ResourceResponse, error), req *plugin.ResourceRequest) *plugin.ResourceResponse {
	t.Helper()
	resp, err := fn(context.Background(), req)
	if err != nil {
		t.Fatalf("handler returned error: %v", err)
	}
	if resp == nil {
		t.Fatal("handler returned nil response")
	}
	return resp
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
	if resp.Success || resp.Error == nil {
		t.Fatalf("expected failure, got %+v", resp)
	}
	if !strings.Contains(resp.Error.Message, substring) {
		t.Fatalf("error = %q, want substring %q", resp.Error.Message, substring)
	}
}

func TestRunOVNSuccess(t *testing.T) {
	f := setupFakeCLI(t)
	t.Setenv("FAKE_OUT", "switch-1\n")

	out, err := runOVN("ls-list")
	if err != nil {
		t.Fatalf("runOVN: %v", err)
	}
	if out != "switch-1\n" {
		t.Fatalf("output = %q", out)
	}
	f.requireSingleCall(t, "ovn-nbctl", "ls-list")
}

func TestRunOVNError(t *testing.T) {
	f := setupFakeCLI(t)
	t.Setenv("FAKE_EXIT", "2")

	_, err := runOVN("ls-del", "missing")
	if err == nil || !strings.Contains(err.Error(), "ovn-nbctl") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	f.requireSingleCall(t, "ovn-nbctl", "ls-del", "missing")
}

func TestRunOVSError(t *testing.T) {
	f := setupFakeCLI(t)
	t.Setenv("FAKE_EXIT", "3")

	_, err := runOVS("show")
	if err == nil || !strings.Contains(err.Error(), "ovs-vsctl") {
		t.Fatalf("err = %v", err)
	}
	f.requireSingleCall(t, "ovs-vsctl", "show")
}

func TestRunOVSSuccess(t *testing.T) {
	f := setupFakeCLI(t)
	t.Setenv("FAKE_OUT", "bridge info")

	out, err := runOVS("list-br")
	if err != nil {
		t.Fatalf("runOVS: %v", err)
	}
	if out != "bridge info" {
		t.Fatalf("output = %q", out)
	}
	f.requireSingleCall(t, "ovs-vsctl", "list-br")
}

func TestHandleNetworkCreateInvalidPayload(t *testing.T) {
	setupFakeCLI(t)
	requireFailure(t, run(t, handleNetworkCreate, &plugin.ResourceRequest{Payload: []byte("x")}), "invalid character")
}

func TestHandleNetworkCreateRequiresName(t *testing.T) {
	f := setupFakeCLI(t)
	requireFailure(t, run(t, handleNetworkCreate, requestPayload(t, map[string]interface{}{"cidr": "10.0.0.0/24"})), "name is required")
	f.requireNoCalls(t)
}

func TestHandleNetworkCreateFull(t *testing.T) {
	f := setupFakeCLI(t)
	resp := run(t, handleNetworkCreate, requestPayload(t, map[string]interface{}{
		"name":     "web",
		"cidr":     "10.0.0.0/24",
		"external": true,
		"router":   "router-1",
	}))
	if !resp.Success {
		t.Fatalf("create failed: %+v", resp.Error)
	}
	want := [][]string{
		{"ovn-nbctl", "ls-add", "web"},
		{"ovn-nbctl", "set", "logical_switch", "web", "external_ids:gateway_ip=10.0.0.0"},
		{"ovn-nbctl", "lsd-address", "web", "10.0.0.0/24"},
		{"ovn-nbctl", "set", "logical_switch", "web", "external_ids:ovn-localnet-lb=true"},
		{"ovn-nbctl", "lsr-add", "router-1", "--logical_switch", "web"},
	}
	calls := f.calls(t)
	if len(calls) != len(want) {
		t.Fatalf("calls = %v", calls)
	}
	for i := range want {
		if strings.Join(calls[i], " ") != strings.Join(want[i], " ") {
			t.Fatalf("call %d = %v, want %v", i, calls[i], want[i])
		}
	}
	result := decodeResult(t, resp)
	if result["id"] != "web" || result["cidr"] != "10.0.0.0/24" || result["external"] != true {
		t.Fatalf("result = %+v", result)
	}
}

func TestHandleNetworkCreateMinimal(t *testing.T) {
	f := setupFakeCLI(t)
	resp := run(t, handleNetworkCreate, requestPayload(t, map[string]interface{}{"name": "web"}))
	if !resp.Success {
		t.Fatalf("create failed: %+v", resp.Error)
	}
	f.requireNoCalls(t)
}

func TestHandleNetworkDelete(t *testing.T) {
	f := setupFakeCLI(t)
	requireFailure(t, run(t, handleNetworkDelete, &plugin.ResourceRequest{Payload: []byte("x")}), "invalid character")
	requireFailure(t, run(t, handleNetworkDelete, requestPayload(t, map[string]interface{}{})), "name is required")

	resp := run(t, handleNetworkDelete, requestPayload(t, map[string]interface{}{"name": "web"}))
	if !resp.Success {
		t.Fatalf("delete failed: %+v", resp.Error)
	}
	f.requireSingleCall(t, "ovn-nbctl", "ls-del", "web")
}

func TestHandleNetworkGet(t *testing.T) {
	f := setupFakeCLI(t)
	t.Setenv("FAKE_OUT", "switch-details")
	requireFailure(t, run(t, handleNetworkGet, &plugin.ResourceRequest{Payload: []byte("x")}), "invalid character")
	requireFailure(t, run(t, handleNetworkGet, requestPayload(t, map[string]interface{}{})), "name is required")

	resp := run(t, handleNetworkGet, requestPayload(t, map[string]interface{}{"name": "web"}))
	if !resp.Success {
		t.Fatalf("get failed: %+v", resp.Error)
	}
	result := decodeResult(t, resp)
	if result["id"] != "web" || result["output"] != "switch-details" {
		t.Fatalf("result = %+v", result)
	}
	f.requireSingleCall(t, "ovn-nbctl", "ls-list", "web")
}

func TestHandleNetworkList(t *testing.T) {
	f := setupFakeCLI(t)
	t.Setenv("FAKE_OUT", "net-a\n\n  net-b  \n")

	resp := run(t, handleNetworkList, &plugin.ResourceRequest{})
	if !resp.Success {
		t.Fatalf("list failed: %+v", resp.Error)
	}
	result := decodeResult(t, resp)
	networks, ok := result["networks"].([]interface{})
	if !ok || len(networks) != 2 {
		t.Fatalf("result = %+v", result)
	}
	first := networks[0].(map[string]interface{})
	second := networks[1].(map[string]interface{})
	if first["name"] != "net-a" || second["name"] != "net-b" {
		t.Fatalf("networks = %+v", networks)
	}
	f.requireSingleCall(t, "ovn-nbctl", "ls-list")
}

func TestHandleNetworkSetExternal(t *testing.T) {
	f := setupFakeCLI(t)
	requireFailure(t, run(t, handleNetworkSetExternal, &plugin.ResourceRequest{Payload: []byte("x")}), "invalid character")
	requireFailure(t, run(t, handleNetworkSetExternal, requestPayload(t, map[string]interface{}{"external": true})), "name is required")

	resp := run(t, handleNetworkSetExternal, requestPayload(t, map[string]interface{}{"name": "web", "external": true}))
	if !resp.Success {
		t.Fatalf("set external failed: %+v", resp.Error)
	}
	f.requireSingleCall(t, "ovn-nbctl", "set", "logical_switch", "web", "external_ids:ovn-localnet-lb=true")

	resp = run(t, handleNetworkSetExternal, requestPayload(t, map[string]interface{}{"name": "web", "external": false}))
	if !resp.Success {
		t.Fatalf("set external failed: %+v", resp.Error)
	}
	result := decodeResult(t, resp)
	if result["external"] != false {
		t.Fatalf("result = %+v", result)
	}
}

func TestHandleSubnetCreate(t *testing.T) {
	f := setupFakeCLI(t)
	requireFailure(t, run(t, handleSubnetCreate, &plugin.ResourceRequest{Payload: []byte("x")}), "invalid character")
	requireFailure(t, run(t, handleSubnetCreate, requestPayload(t, map[string]interface{}{"network": "web"})), "network and cidr are required")

	resp := run(t, handleSubnetCreate, requestPayload(t, map[string]interface{}{
		"network":     "web",
		"cidr":        "10.0.0.0/24",
		"gateway":     "10.0.0.1",
		"enable_dhcp": true,
	}))
	if !resp.Success {
		t.Fatalf("subnet create failed: %+v", resp.Error)
	}
	calls := f.calls(t)
	if len(calls) != 3 {
		t.Fatalf("calls = %v", calls)
	}
	if strings.Join(calls[0], " ") != "ovn-nbctl lsp-add web 10.0.0.0/24" {
		t.Fatalf("call 0 = %v", calls[0])
	}
	if strings.Join(calls[1], " ") != "ovn-nbctl lsp-set-gateway-chassis 10.0.0.0/24 10.0.0.1" {
		t.Fatalf("call 1 = %v", calls[1])
	}
	if calls[2][1] != "lsp-set-dhcpv4-options" || !strings.Contains(calls[2][3], `"server_id":"10.0.0.1"`) {
		t.Fatalf("call 2 = %v", calls[2])
	}
	result := decodeResult(t, resp)
	if result["id"] != "10.0.0.0/24" || result["dhcp"] != true || result["gateway"] != "10.0.0.1" {
		t.Fatalf("result = %+v", result)
	}
}

func TestHandleSubnetCreateMinimal(t *testing.T) {
	f := setupFakeCLI(t)
	resp := run(t, handleSubnetCreate, requestPayload(t, map[string]interface{}{
		"network": "web",
		"cidr":    "10.1.0.0/24",
	}))
	if !resp.Success {
		t.Fatalf("subnet create failed: %+v", resp.Error)
	}
	f.requireSingleCall(t, "ovn-nbctl", "lsp-add", "web", "10.1.0.0/24")
}

func TestHandleSubnetDelete(t *testing.T) {
	f := setupFakeCLI(t)
	requireFailure(t, run(t, handleSubnetDelete, &plugin.ResourceRequest{Payload: []byte("x")}), "invalid character")
	requireFailure(t, run(t, handleSubnetDelete, requestPayload(t, map[string]interface{}{"network": "web"})), "network and cidr are required")

	resp := run(t, handleSubnetDelete, requestPayload(t, map[string]interface{}{"network": "web", "cidr": "10.0.0.0/24"}))
	if !resp.Success {
		t.Fatalf("subnet delete failed: %+v", resp.Error)
	}
	f.requireSingleCall(t, "ovn-nbctl", "lsp-del", "10.0.0.0/24")
}

func TestHandleSubnetGet(t *testing.T) {
	setupFakeCLI(t)
	requireFailure(t, run(t, handleSubnetGet, &plugin.ResourceRequest{Payload: []byte("x")}), "invalid character")

	resp := run(t, handleSubnetGet, requestPayload(t, map[string]interface{}{"cidr": "10.0.0.0/24"}))
	if !resp.Success {
		t.Fatalf("subnet get failed: %+v", resp.Error)
	}
	result := decodeResult(t, resp)
	if result["id"] != "10.0.0.0/24" {
		t.Fatalf("result = %+v", result)
	}
}

func TestHandleSubnetList(t *testing.T) {
	f := setupFakeCLI(t)
	t.Setenv("FAKE_OUT", "port-1 port-2")
	requireFailure(t, run(t, handleSubnetList, &plugin.ResourceRequest{Payload: []byte("x")}), "invalid character")
	requireFailure(t, run(t, handleSubnetList, requestPayload(t, map[string]interface{}{})), "network is required")

	resp := run(t, handleSubnetList, requestPayload(t, map[string]interface{}{"network": "web"}))
	if !resp.Success {
		t.Fatalf("subnet list failed: %+v", resp.Error)
	}
	result := decodeResult(t, resp)
	if result["network"] != "web" || result["output"] != "port-1 port-2" {
		t.Fatalf("result = %+v", result)
	}
	f.requireSingleCall(t, "ovn-nbctl", "lsp-list", "web")
}

func TestHandleSubnetAddDHCP(t *testing.T) {
	f := setupFakeCLI(t)
	requireFailure(t, run(t, handleSubnetAddDHCP, &plugin.ResourceRequest{Payload: []byte("x")}), "invalid character")
	requireFailure(t, run(t, handleSubnetAddDHCP, requestPayload(t, map[string]interface{}{"port": "p1"})), "port and cidr are required")

	resp := run(t, handleSubnetAddDHCP, requestPayload(t, map[string]interface{}{
		"port":        "p1",
		"cidr":        "10.0.0.0/24",
		"server_ip":   "10.0.0.2",
		"range_start": "10.0.0.10",
		"range_end":   "10.0.0.20",
	}))
	if !resp.Success {
		t.Fatalf("add dhcp failed: %+v", resp.Error)
	}
	calls := f.calls(t)
	if len(calls) != 1 || calls[0][1] != "lsp-set-dhcpv4-options" {
		t.Fatalf("calls = %v", calls)
	}
	options := calls[0][3]
	if !strings.Contains(options, `"dynamic_start":"10.0.0.10"`) || !strings.Contains(options, `"dynamic_end":"10.0.0.20"`) {
		t.Fatalf("options = %q", options)
	}
	result := decodeResult(t, resp)
	if result["port"] != "p1" || result["server_ip"] != "10.0.0.2" {
		t.Fatalf("result = %+v", result)
	}
}

func TestHandleSubnetAddDHCPWithoutRange(t *testing.T) {
	f := setupFakeCLI(t)
	resp := run(t, handleSubnetAddDHCP, requestPayload(t, map[string]interface{}{
		"port":      "p1",
		"cidr":      "10.0.0.0/24",
		"server_ip": "10.0.0.2",
	}))
	if !resp.Success {
		t.Fatalf("add dhcp failed: %+v", resp.Error)
	}
	calls := f.calls(t)
	if strings.Contains(calls[0][3], "dynamic_start") {
		t.Fatalf("unexpected dynamic range: %q", calls[0][3])
	}
}

func TestHandlePortCreate(t *testing.T) {
	f := setupFakeCLI(t)
	requireFailure(t, run(t, handlePortCreate, &plugin.ResourceRequest{Payload: []byte("x")}), "invalid character")
	requireFailure(t, run(t, handlePortCreate, requestPayload(t, map[string]interface{}{"network": "web"})), "network and name are required")

	resp := run(t, handlePortCreate, requestPayload(t, map[string]interface{}{
		"network":     "web",
		"name":        "port-1",
		"mac_address": "aa:bb:cc:dd:ee:ff",
		"ip_address":  "10.0.0.5",
	}))
	if !resp.Success {
		t.Fatalf("port create failed: %+v", resp.Error)
	}
	calls := f.calls(t)
	if len(calls) != 3 {
		t.Fatalf("calls = %v", calls)
	}
	if strings.Join(calls[1], " ") != "ovn-nbctl lsp-set-addresses port-1 aa:bb:cc:dd:ee:ff" {
		t.Fatalf("call 1 = %v", calls[1])
	}
	if strings.Join(calls[2], " ") != "ovn-nbctl lsp-set-port-security port-1 aa:bb:cc:dd:ee:ff 10.0.0.5" {
		t.Fatalf("call 2 = %v", calls[2])
	}
	result := decodeResult(t, resp)
	if result["mac_address"] != "aa:bb:cc:dd:ee:ff" || result["status"] != "created" {
		t.Fatalf("result = %+v", result)
	}
}

func TestHandlePortCreateDynamic(t *testing.T) {
	f := setupFakeCLI(t)
	resp := run(t, handlePortCreate, requestPayload(t, map[string]interface{}{
		"network": "web",
		"name":    "port-2",
	}))
	if !resp.Success {
		t.Fatalf("port create failed: %+v", resp.Error)
	}
	calls := f.calls(t)
	if len(calls) != 2 {
		t.Fatalf("calls = %v", calls)
	}
	if strings.Join(calls[1], " ") != "ovn-nbctl lsp-set-addresses port-2 dynamic" {
		t.Fatalf("call 1 = %v", calls[1])
	}
}

func TestHandlePortDelete(t *testing.T) {
	f := setupFakeCLI(t)
	requireFailure(t, run(t, handlePortDelete, &plugin.ResourceRequest{Payload: []byte("x")}), "invalid character")
	requireFailure(t, run(t, handlePortDelete, requestPayload(t, map[string]interface{}{})), "name is required")

	resp := run(t, handlePortDelete, requestPayload(t, map[string]interface{}{"name": "port-1"}))
	if !resp.Success {
		t.Fatalf("port delete failed: %+v", resp.Error)
	}
	f.requireSingleCall(t, "ovn-nbctl", "lsp-del", "port-1")
}

func TestHandlePortGet(t *testing.T) {
	f := setupFakeCLI(t)
	t.Setenv("FAKE_OUT", "port-details")
	requireFailure(t, run(t, handlePortGet, &plugin.ResourceRequest{Payload: []byte("x")}), "invalid character")

	resp := run(t, handlePortGet, requestPayload(t, map[string]interface{}{"name": "port-1"}))
	if !resp.Success {
		t.Fatalf("port get failed: %+v", resp.Error)
	}
	result := decodeResult(t, resp)
	if result["output"] != "port-details" {
		t.Fatalf("result = %+v", result)
	}
	f.requireSingleCall(t, "ovn-nbctl", "lsp-get", "port-1")
}

func TestHandlePortList(t *testing.T) {
	f := setupFakeCLI(t)
	t.Setenv("FAKE_OUT", "port-1\nport-2")
	requireFailure(t, run(t, handlePortList, &plugin.ResourceRequest{Payload: []byte("x")}), "invalid character")
	requireFailure(t, run(t, handlePortList, requestPayload(t, map[string]interface{}{})), "network is required")

	resp := run(t, handlePortList, requestPayload(t, map[string]interface{}{"network": "web"}))
	if !resp.Success {
		t.Fatalf("port list failed: %+v", resp.Error)
	}
	result := decodeResult(t, resp)
	if result["output"] != "port-1\nport-2" {
		t.Fatalf("result = %+v", result)
	}
	f.requireSingleCall(t, "ovn-nbctl", "lsp-list", "web")
}

func TestHandlePortSetSecurity(t *testing.T) {
	f := setupFakeCLI(t)
	requireFailure(t, run(t, handlePortSetSecurity, &plugin.ResourceRequest{Payload: []byte("x")}), "invalid character")
	requireFailure(t, run(t, handlePortSetSecurity, requestPayload(t, map[string]interface{}{})), "name is required")

	resp := run(t, handlePortSetSecurity, requestPayload(t, map[string]interface{}{
		"name":        "port-1",
		"mac_address": "aa:bb:cc:dd:ee:ff",
		"ip_address":  "10.0.0.5",
	}))
	if !resp.Success {
		t.Fatalf("set security failed: %+v", resp.Error)
	}
	f.requireSingleCall(t, "ovn-nbctl", "lsp-set-port-security", "port-1", "aa:bb:cc:dd:ee:ff 10.0.0.5")
}

func TestHandlePortBind(t *testing.T) {
	f := setupFakeCLI(t)
	requireFailure(t, run(t, handlePortBind, &plugin.ResourceRequest{Payload: []byte("x")}), "invalid character")
	requireFailure(t, run(t, handlePortBind, requestPayload(t, map[string]interface{}{"chassis": "chassis-1"})), "port is required")

	resp := run(t, handlePortBind, requestPayload(t, map[string]interface{}{"port": "port-1", "chassis": "chassis-1"}))
	if !resp.Success {
		t.Fatalf("bind failed: %+v", resp.Error)
	}
	f.requireSingleCall(t, "ovn-nbctl", "lsp-set-bindings", "port-1", "chassis-1")
	result := decodeResult(t, resp)
	if result["chassis"] != "chassis-1" {
		t.Fatalf("result = %+v", result)
	}
}

func TestErrorResponse(t *testing.T) {
	resp := errorResponse(fmt.Errorf("boom"))
	if resp.Success || resp.Error == nil || resp.Error.Code != "NETWORK_ERROR" || resp.Error.Message != "boom" {
		t.Fatalf("resp = %+v", resp)
	}
}
