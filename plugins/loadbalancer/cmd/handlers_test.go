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

const haproxyStub = `#!/bin/sh
if [ -n "$FAKE_HAPROXY_LOG" ]; then printf '%s\n' "$*" >> "$FAKE_HAPROXY_LOG"; fi
if [ -n "$FAKE_HAPROXY_FAIL" ]; then echo "config invalid" >&2; exit 1; fi
exit 0
`

const alwaysOKStub = `#!/bin/sh
if [ -n "$FAKE_COMMAND_LOG" ]; then printf '%s %s\n' "$(basename "$0")" "$*" >> "$FAKE_COMMAND_LOG"; fi
exit 0
`

func setupLoadBalancer(t *testing.T) (string, string, string) {
	t.Helper()
	oldListeners, oldStateFile, oldConfigFile := listeners, stateFile, configFile
	listeners = make(map[string]Listener)
	stateFile = filepath.Join(t.TempDir(), "loadbalancer.json")
	configFile = filepath.Join(t.TempDir(), "haproxy.cfg")
	binDir := t.TempDir()
	for name, body := range map[string]string{
		"haproxy":   haproxyStub,
		"systemctl": alwaysOKStub,
		"docker":    alwaysOKStub,
	} {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(body), 0o755); err != nil {
			t.Fatalf("write fake %s: %v", name, err)
		}
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	logPath := filepath.Join(t.TempDir(), "commands.log")
	t.Setenv("FAKE_HAPROXY_LOG", logPath)
	t.Setenv("FAKE_COMMAND_LOG", logPath)
	t.Cleanup(func() {
		listeners = oldListeners
		stateFile = oldStateFile
		configFile = oldConfigFile
	})
	return stateFile, configFile, logPath
}

func lbRequest(payload string) *plugin.ResourceRequest {
	return &plugin.ResourceRequest{Payload: []byte(payload)}
}

func lbResult(t *testing.T, resp *plugin.ResourceResponse) map[string]interface{} {
	t.Helper()
	var result map[string]interface{}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode result: %v (%s)", err, resp.Result)
	}
	return result
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(payload)
}

func TestHandleLBCreate(t *testing.T) {
	statePath, configPath, logPath := setupLoadBalancer(t)

	resp, err := handleLBCreate(context.Background(), lbRequest(`{"name":"web","rate_limit_rps":25,"tls":true,"tls_certificate":"/etc/orion/web.pem"}`))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !resp.Success {
		t.Fatalf("create failed: %#v", resp.Error)
	}
	result := lbResult(t, resp)
	if result["mode"] != "http" || result["algorithm"] != "roundrobin" || result["status"] != "active" {
		t.Fatalf("unexpected result: %#v", result)
	}
	listener, ok := listeners["web"]
	if !ok {
		t.Fatal("listener not stored")
	}
	if !listener.TLS || listener.TLSCertificate != "/etc/orion/web.pem" || listener.RateLimitRPS != 25 {
		t.Fatalf("unexpected listener: %#v", listener)
	}
	if listener.Members == nil || len(listener.Members) != 0 {
		t.Fatalf("new listener must start without members: %#v", listener.Members)
	}
	if !strings.Contains(readFileString(t, statePath), `"web"`) {
		t.Fatal("listener state was not persisted")
	}
	if !strings.Contains(readFileString(t, configPath), "maxconn 4096") {
		t.Fatal("haproxy config was not written")
	}
	if !strings.Contains(readFileString(t, logPath), "-c") {
		t.Fatal("haproxy config check was not executed")
	}

	cases := []struct{ payload, want string }{
		{"{", "unexpected"},
		{`{}`, "name is required"},
		{`{"name":"bad name"}`, "invalid HAProxy characters"},
		{`{"name":"web","tls":true}`, "tls_certificate is required"},
	}
	for _, tc := range cases {
		resp, _ := handleLBCreate(context.Background(), lbRequest(tc.payload))
		if resp.Success || !strings.Contains(resp.Error.Message, tc.want) {
			t.Fatalf("payload %s: unexpected response %#v", tc.payload, resp.Error)
		}
	}
}

func TestHandleLBCreateReloadFailure(t *testing.T) {
	setupLoadBalancer(t)
	t.Setenv("FAKE_HAPROXY_FAIL", "1")
	resp, _ := handleLBCreate(context.Background(), lbRequest(`{"name":"web"}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "failed to reload haproxy") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
}

func TestHandleLBDelete(t *testing.T) {
	setupLoadBalancer(t)
	listeners["web"] = Listener{Name: "web"}

	resp, _ := handleLBDelete(context.Background(), lbRequest(`{"name":"web"}`))
	if !resp.Success {
		t.Fatalf("delete failed: %#v", resp.Error)
	}
	if _, ok := listeners["web"]; ok {
		t.Fatal("listener must be removed")
	}
	resp, _ = handleLBDelete(context.Background(), lbRequest(`{"name":"absent"}`))
	if !resp.Success {
		t.Fatalf("delete of unknown listener should succeed: %#v", resp.Error)
	}

	for _, tc := range []struct{ payload, want string }{
		{"{", "unexpected"},
		{`{}`, "name is required"},
	} {
		resp, _ := handleLBDelete(context.Background(), lbRequest(tc.payload))
		if resp.Success || !strings.Contains(resp.Error.Message, tc.want) {
			t.Fatalf("payload %s: unexpected response %#v", tc.payload, resp.Error)
		}
	}

	t.Setenv("FAKE_HAPROXY_FAIL", "1")
	resp, _ = handleLBDelete(context.Background(), lbRequest(`{"name":"web"}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "failed to reload haproxy") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
}

func TestHandleLBGet(t *testing.T) {
	setupLoadBalancer(t)
	listeners["web"] = Listener{Name: "web", Mode: "http", Port: 80}

	resp, _ := handleLBGet(context.Background(), lbRequest(`{"name":"web"}`))
	if !resp.Success {
		t.Fatalf("get failed: %#v", resp.Error)
	}
	if lbResult(t, resp)["Name"] != "web" {
		t.Fatalf("unexpected result: %s", resp.Result)
	}

	for _, tc := range []struct{ payload, want string }{
		{"{", "unexpected"},
		{`{}`, "name is required"},
		{`{"name":"absent"}`, "not found"},
	} {
		resp, _ := handleLBGet(context.Background(), lbRequest(tc.payload))
		if resp.Success || !strings.Contains(resp.Error.Message, tc.want) {
			t.Fatalf("payload %s: unexpected response %#v", tc.payload, resp.Error)
		}
	}
}

func TestHandleLBList(t *testing.T) {
	setupLoadBalancer(t)
	resp, _ := handleLBList(context.Background(), lbRequest(`{}`))
	if !resp.Success {
		t.Fatalf("list failed: %#v", resp.Error)
	}
	if items := lbResult(t, resp)["loadbalancers"].([]interface{}); len(items) != 0 {
		t.Fatalf("expected empty list: %#v", items)
	}

	listeners["web"] = Listener{Name: "web", Mode: "http", Algorithm: "roundrobin", Members: []Member{{Name: "api"}}}
	listeners["api-tcp"] = Listener{Name: "api-tcp", Mode: "tcp", Algorithm: "leastconn"}
	resp, _ = handleLBList(context.Background(), lbRequest(`{}`))
	items := lbResult(t, resp)["loadbalancers"].([]interface{})
	if len(items) != 2 {
		t.Fatalf("unexpected list: %#v", items)
	}
	for _, item := range items {
		entry := item.(map[string]interface{})
		if entry["name"] == "web" && entry["members"] != float64(1) {
			t.Fatalf("unexpected member count: %#v", entry)
		}
	}
}

func TestHandleAddListener(t *testing.T) {
	setupLoadBalancer(t)

	resp, _ := handleAddListener(context.Background(), lbRequest(`{"name":"web","address":"0.0.0.0","port":80,"rate_limit_rps":10}`))
	if !resp.Success {
		t.Fatalf("add listener failed: %#v", resp.Error)
	}
	listener := listeners["web"]
	if listener.Address != "0.0.0.0" || listener.Port != 80 || listener.Mode != "http" || listener.Algorithm != "roundrobin" || listener.RateLimitRPS != 10 {
		t.Fatalf("unexpected listener: %#v", listener)
	}

	listeners["web"] = Listener{Name: "web", Members: []Member{{Name: "api", IP: "10.0.0.1", Port: 8080}}}
	resp, _ = handleAddListener(context.Background(), lbRequest(`{"name":"web","address":"127.0.0.1","port":8080,"mode":"tcp","algorithm":"leastconn","tls":true,"tls_certificate":"/cert.pem"}`))
	if !resp.Success {
		t.Fatalf("update listener failed: %#v", resp.Error)
	}
	listener = listeners["web"]
	if listener.Address != "127.0.0.1" || listener.Port != 8080 || listener.Mode != "tcp" || listener.Algorithm != "leastconn" || !listener.TLS {
		t.Fatalf("listener was not updated: %#v", listener)
	}
	if len(listener.Members) != 1 {
		t.Fatalf("existing members must be preserved: %#v", listener.Members)
	}

	cases := []struct{ payload, want string }{
		{"{", "unexpected"},
		{`{"address":"0.0.0.0"}`, "name and address are required"},
		{`{"name":"web"}`, "name and address are required"},
		{`{"name":"web","address":"0.0.0.0"}`, "port is required"},
		{`{"name":"web","address":"0.0.0.0","port":70000}`, "invalid listener port"},
		{`{"name":"bad name","address":"0.0.0.0","port":80}`, "invalid listener name"},
		{`{"name":"web","address":"0.0.0.0","port":80,"tls":true}`, "invalid listener name or TLS certificate"},
	}
	for _, tc := range cases {
		resp, _ := handleAddListener(context.Background(), lbRequest(tc.payload))
		if resp.Success || !strings.Contains(resp.Error.Message, tc.want) {
			t.Fatalf("payload %s: unexpected response %#v", tc.payload, resp.Error)
		}
	}

	t.Setenv("FAKE_HAPROXY_FAIL", "1")
	resp, _ = handleAddListener(context.Background(), lbRequest(`{"name":"web","address":"0.0.0.0","port":80}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "failed to reload haproxy") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
}

func TestHandleRemoveListener(t *testing.T) {
	setupLoadBalancer(t)
	listeners["web"] = Listener{Name: "web", Address: "0.0.0.0", Port: 80}

	resp, _ := handleRemoveListener(context.Background(), lbRequest(`{"name":"web"}`))
	if !resp.Success {
		t.Fatalf("remove listener failed: %#v", resp.Error)
	}
	listener := listeners["web"]
	if listener.Address != "" || listener.Port != 0 {
		t.Fatalf("listener endpoint not cleared: %#v", listener)
	}

	for _, tc := range []struct{ payload, want string }{
		{"{", "unexpected"},
		{`{}`, "name is required"},
		{`{"name":"absent"}`, "not found"},
	} {
		resp, _ := handleRemoveListener(context.Background(), lbRequest(tc.payload))
		if resp.Success || !strings.Contains(resp.Error.Message, tc.want) {
			t.Fatalf("payload %s: unexpected response %#v", tc.payload, resp.Error)
		}
	}

	t.Setenv("FAKE_HAPROXY_FAIL", "1")
	resp, _ = handleRemoveListener(context.Background(), lbRequest(`{"name":"web"}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "failed to reload haproxy") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
}

func TestHandleAddMember(t *testing.T) {
	setupLoadBalancer(t)
	listeners["web"] = Listener{Name: "web", Members: []Member{}}

	resp, _ := handleAddMember(context.Background(), lbRequest(`{"lb_name":"web","member_name":"api","ip":"10.0.0.10","port":8080}`))
	if !resp.Success {
		t.Fatalf("add member failed: %#v", resp.Error)
	}
	member := listeners["web"].Members[0]
	if member.Name != "api" || member.IP != "10.0.0.10" || member.Port != 8080 || member.Weight != 1 || !member.HealthCheck {
		t.Fatalf("unexpected member: %#v", member)
	}
	if lbResult(t, resp)["member_name"] != "api" {
		t.Fatalf("unexpected result: %s", resp.Result)
	}

	resp, _ = handleAddMember(context.Background(), lbRequest(`{"lb_name":"web","member_name":"api2","ip":"10.0.0.11","port":8081,"weight":5}`))
	if !resp.Success {
		t.Fatalf("add weighted member failed: %#v", resp.Error)
	}
	if listeners["web"].Members[1].Weight != 5 {
		t.Fatalf("weight not applied: %#v", listeners["web"].Members[1])
	}

	cases := []struct{ payload, want string }{
		{"{", "unexpected"},
		{`{"lb_name":"web","ip":"10.0.0.1","port":80}`, "lb_name, member_name, and ip are required"},
		{`{"lb_name":"web","member_name":"api"}`, "lb_name, member_name, and ip are required"},
		{`{"lb_name":"web","member_name":"api","ip":"10.0.0.1"}`, "port is required"},
		{`{"lb_name":"web","member_name":"api","ip":"not-an-ip","port":80}`, "invalid member name, ip or port"},
		{`{"lb_name":"web","member_name":"api","ip":"10.0.0.1","port":70000}`, "invalid member name, ip or port"},
		{`{"lb_name":"web","member_name":"bad name","ip":"10.0.0.1","port":80}`, "invalid member name, ip or port"},
		{`{"lb_name":"web","member_name":"api","ip":"10.0.0.1","port":80,"weight":-1}`, "weight must be positive"},
		{`{"lb_name":"absent","member_name":"api","ip":"10.0.0.1","port":80}`, "not found"},
	}
	for _, tc := range cases {
		resp, _ := handleAddMember(context.Background(), lbRequest(tc.payload))
		if resp.Success || !strings.Contains(resp.Error.Message, tc.want) {
			t.Fatalf("payload %s: unexpected response %#v", tc.payload, resp.Error)
		}
	}

	t.Setenv("FAKE_HAPROXY_FAIL", "1")
	resp, _ = handleAddMember(context.Background(), lbRequest(`{"lb_name":"web","member_name":"api","ip":"10.0.0.10","port":8080}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "failed to reload haproxy") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
}

func TestHandleRemoveMember(t *testing.T) {
	setupLoadBalancer(t)
	listeners["web"] = Listener{Name: "web", Members: []Member{{Name: "api"}, {Name: "worker"}}}

	resp, _ := handleRemoveMember(context.Background(), lbRequest(`{"lb_name":"web","member_name":"api"}`))
	if !resp.Success {
		t.Fatalf("remove member failed: %#v", resp.Error)
	}
	members := listeners["web"].Members
	if len(members) != 1 || members[0].Name != "worker" {
		t.Fatalf("unexpected members: %#v", members)
	}
	resp, _ = handleRemoveMember(context.Background(), lbRequest(`{"lb_name":"web","member_name":"unknown"}`))
	if !resp.Success || len(listeners["web"].Members) != 1 {
		t.Fatalf("removing an unknown member must be a no-op: %#v", listeners["web"].Members)
	}

	for _, tc := range []struct{ payload, want string }{
		{"{", "unexpected"},
		{`{"lb_name":"web"}`, "lb_name and member_name are required"},
		{`{"lb_name":"absent","member_name":"api"}`, "not found"},
	} {
		resp, _ := handleRemoveMember(context.Background(), lbRequest(tc.payload))
		if resp.Success || !strings.Contains(resp.Error.Message, tc.want) {
			t.Fatalf("payload %s: unexpected response %#v", tc.payload, resp.Error)
		}
	}

	t.Setenv("FAKE_HAPROXY_FAIL", "1")
	resp, _ = handleRemoveMember(context.Background(), lbRequest(`{"lb_name":"web","member_name":"worker"}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "failed to reload haproxy") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
}

func TestHandleSetAlgorithm(t *testing.T) {
	setupLoadBalancer(t)
	listeners["web"] = Listener{Name: "web", Algorithm: "roundrobin"}

	resp, _ := handleSetAlgorithm(context.Background(), lbRequest(`{"name":"web","algorithm":"leastconn"}`))
	if !resp.Success {
		t.Fatalf("set algorithm failed: %#v", resp.Error)
	}
	if listeners["web"].Algorithm != "leastconn" {
		t.Fatalf("algorithm not applied: %#v", listeners["web"])
	}

	for _, tc := range []struct{ payload, want string }{
		{"{", "unexpected"},
		{`{"name":"web"}`, "name and algorithm are required"},
		{`{"name":"absent","algorithm":"leastconn"}`, "not found"},
	} {
		resp, _ := handleSetAlgorithm(context.Background(), lbRequest(tc.payload))
		if resp.Success || !strings.Contains(resp.Error.Message, tc.want) {
			t.Fatalf("payload %s: unexpected response %#v", tc.payload, resp.Error)
		}
	}

	t.Setenv("FAKE_HAPROXY_FAIL", "1")
	resp, _ = handleSetAlgorithm(context.Background(), lbRequest(`{"name":"web","algorithm":"source"}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "failed to reload haproxy") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
}

func TestHandleSetTLS(t *testing.T) {
	setupLoadBalancer(t)
	listeners["web"] = Listener{Name: "web"}

	resp, _ := handleSetTLS(context.Background(), lbRequest(`{"name":"web","enabled":true,"certificate":"/cert.pem"}`))
	if !resp.Success {
		t.Fatalf("set tls failed: %#v", resp.Error)
	}
	if listener := listeners["web"]; !listener.TLS || listener.TLSCertificate != "/cert.pem" {
		t.Fatalf("tls not applied: %#v", listener)
	}
	resp, _ = handleSetTLS(context.Background(), lbRequest(`{"name":"web","enabled":false}`))
	if !resp.Success || listeners["web"].TLS {
		t.Fatalf("tls not disabled: %#v", listeners["web"])
	}

	for _, tc := range []struct{ payload, want string }{
		{"{", "unexpected"},
		{`{"enabled":true}`, "name is required"},
		{`{"name":"absent","enabled":true,"certificate":"/cert.pem"}`, "not found"},
		{`{"name":"web","enabled":true}`, "certificate is required"},
	} {
		resp, _ := handleSetTLS(context.Background(), lbRequest(tc.payload))
		if resp.Success || !strings.Contains(resp.Error.Message, tc.want) {
			t.Fatalf("payload %s: unexpected response %#v", tc.payload, resp.Error)
		}
	}

	t.Setenv("FAKE_HAPROXY_FAIL", "1")
	resp, _ = handleSetTLS(context.Background(), lbRequest(`{"name":"web","enabled":true,"certificate":"/cert.pem"}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "config check failed") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
}

func TestHandleAddL7Rule(t *testing.T) {
	setupLoadBalancer(t)
	listeners["web"] = Listener{Name: "web", Members: []Member{{Name: "api"}}}

	resp, _ := handleAddL7Rule(context.Background(), lbRequest(`{"lb_name":"web","name":"api","path":"/api"}`))
	if !resp.Success {
		t.Fatalf("add rule failed: %#v", resp.Error)
	}
	rules := listeners["web"].L7Rules
	if len(rules) != 1 || rules[0].BackendName != "web-l7-api" || rules[0].Path != "/api" {
		t.Fatalf("unexpected rules: %#v", rules)
	}
	resp, _ = handleAddL7Rule(context.Background(), lbRequest(`{"lb_name":"web","name":"api-host","path":"/api","host":"api.example.com","backend_member":"api"}`))
	if !resp.Success {
		t.Fatalf("add host rule failed: %#v", resp.Error)
	}
	if listeners["web"].L7Rules[1].BackendMember != "api" {
		t.Fatalf("backend member not recorded: %#v", listeners["web"].L7Rules[1])
	}

	cases := []struct{ payload, want string }{
		{"{", "unexpected"},
		{`{"lb_name":"web","path":"/api"}`, "lb_name, name and path are required"},
		{`{"lb_name":"web","name":"api"}`, "lb_name, name and path are required"},
		{`{"lb_name":"web","name":"bad name","path":"/api"}`, "invalid L7 rule name, path or host"},
		{`{"lb_name":"web","name":"api","path":"api"}`, "invalid L7 rule name, path or host"},
		{`{"lb_name":"web","name":"api","path":"/api\n"}`, "invalid L7 rule name, path or host"},
		{`{"lb_name":"web","name":"api","path":"/api","host":"bad\rhost"}`, "invalid L7 rule name, path or host"},
		{`{"lb_name":"absent","name":"api","path":"/api"}`, "not found"},
		{`{"lb_name":"web","name":"api","path":"/other"}`, "already exists"},
		{`{"lb_name":"web","name":"other","path":"/other","backend_member":"missing"}`, "backend member not found"},
	}
	for _, tc := range cases {
		resp, _ := handleAddL7Rule(context.Background(), lbRequest(tc.payload))
		if resp.Success || !strings.Contains(resp.Error.Message, tc.want) {
			t.Fatalf("payload %s: unexpected response %#v", tc.payload, resp.Error)
		}
	}

	t.Setenv("FAKE_HAPROXY_FAIL", "1")
	resp, _ = handleAddL7Rule(context.Background(), lbRequest(`{"lb_name":"web","name":"other","path":"/other"}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "config check failed") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
}

func TestHandleRemoveL7Rule(t *testing.T) {
	setupLoadBalancer(t)
	listeners["web"] = Listener{Name: "web", L7Rules: []L7Rule{{Name: "api", Path: "/api"}, {Name: "admin", Path: "/admin"}}}

	resp, _ := handleRemoveL7Rule(context.Background(), lbRequest(`{"lb_name":"web","name":"api"}`))
	if !resp.Success {
		t.Fatalf("remove rule failed: %#v", resp.Error)
	}
	rules := listeners["web"].L7Rules
	if len(rules) != 1 || rules[0].Name != "admin" {
		t.Fatalf("unexpected rules: %#v", rules)
	}
	resp, _ = handleRemoveL7Rule(context.Background(), lbRequest(`{"lb_name":"web","name":"absent"}`))
	if !resp.Success || len(listeners["web"].L7Rules) != 1 {
		t.Fatalf("removing unknown rule must be a no-op: %#v", listeners["web"].L7Rules)
	}

	for _, tc := range []struct{ payload, want string }{
		{"{", "unexpected"},
		{`{"lb_name":"web"}`, "lb_name and name are required"},
		{`{"lb_name":"absent","name":"api"}`, "not found"},
	} {
		resp, _ := handleRemoveL7Rule(context.Background(), lbRequest(tc.payload))
		if resp.Success || !strings.Contains(resp.Error.Message, tc.want) {
			t.Fatalf("payload %s: unexpected response %#v", tc.payload, resp.Error)
		}
	}

	t.Setenv("FAKE_HAPROXY_FAIL", "1")
	resp, _ = handleRemoveL7Rule(context.Background(), lbRequest(`{"lb_name":"web","name":"admin"}`))
	if resp.Success || !strings.Contains(resp.Error.Message, "config check failed") {
		t.Fatalf("unexpected response: %#v", resp.Error)
	}
}

func TestHandleEnableDisableMember(t *testing.T) {
	_, _, logPath := setupLoadBalancer(t)

	resp, _ := handleEnableMember(context.Background(), lbRequest(`{"lb_name":"web","member_name":"api"}`))
	if !resp.Success {
		t.Fatalf("enable member failed: %#v", resp.Error)
	}
	if lbResult(t, resp)["status"] != "enabled" {
		t.Fatalf("unexpected result: %s", resp.Result)
	}
	resp, _ = handleDisableMember(context.Background(), lbRequest(`{"lb_name":"web","member_name":"api"}`))
	if !resp.Success {
		t.Fatalf("disable member failed: %#v", resp.Error)
	}
	if lbResult(t, resp)["status"] != "disabled" {
		t.Fatalf("unexpected result: %s", resp.Result)
	}
	log := readFileString(t, logPath)
	if !strings.Contains(log, "set server web/api state ready") || !strings.Contains(log, "set server web/api state maint") {
		t.Fatalf("unexpected haproxy socket commands:\n%s", log)
	}

	for _, handler := range []struct {
		name string
		fn   func(context.Context, *plugin.ResourceRequest) (*plugin.ResourceResponse, error)
	}{{"enable", handleEnableMember}, {"disable", handleDisableMember}} {
		if resp, _ := handler.fn(context.Background(), lbRequest("{")); resp.Success {
			t.Fatalf("%s: expected failure for invalid payload", handler.name)
		}
		if resp, _ := handler.fn(context.Background(), lbRequest(`{"lb_name":"web"}`)); resp.Success || !strings.Contains(resp.Error.Message, "lb_name and member_name are required") {
			t.Fatalf("%s: unexpected response %#v", handler.name, resp.Error)
		}
	}
}

func TestValidHAProxyToken(t *testing.T) {
	cases := map[string]bool{
		"":            false,
		"web":         true,
		"web-1_a.b":   true,
		"Web123":      true,
		"bad name":    false,
		"bad/name":    false,
		"bad:name":    false,
		"bad\nname":   false,
		"açaí":        false,
		"name_with_1": true,
	}
	for value, want := range cases {
		if got := validHAProxyToken(value); got != want {
			t.Fatalf("validHAProxyToken(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestErrorResponseAndMarshal(t *testing.T) {
	resp := errorResponse(fmt.Errorf("boom"))
	if resp.Success || resp.Error.Code != "LB_ERROR" || resp.Error.Message != "boom" {
		t.Fatalf("unexpected error response: %#v", resp)
	}
	payload := marshal(map[string]string{"name": "web"})
	if string(payload) != `{"name":"web"}` {
		t.Fatalf("unexpected marshalled payload: %s", payload)
	}
}
