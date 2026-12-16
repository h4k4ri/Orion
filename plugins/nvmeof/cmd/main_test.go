package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/horizon/orion/sdk/go/plugin"
)

const fakeCLIScript = `#!/bin/sh
name=$(basename "$0")
{
	printf '%s' "$name"
	for arg in "$@"; do printf ' %s' "$arg"; done
	printf '\n'
} >> "$FAKE_EXEC_LOG"
if [ -n "$FAKE_EXEC_STDIN" ]; then cat > "$FAKE_EXEC_STDIN"; else cat > /dev/null; fi
case "$name" in
truncate)
	eval "last=\${$#}"
	echo -n > "$last" 2>/dev/null
	;;
esac
if [ -n "$FAKE_EXEC_STDOUT" ]; then cat "$FAKE_EXEC_STDOUT"; fi
if [ -n "$FAKE_EXEC_STDERR" ]; then cat "$FAKE_EXEC_STDERR" >&2; fi
if [ -n "$FAKE_EXEC_FAIL_AT" ] && [ "$(wc -l < "$FAKE_EXEC_LOG")" -ge "$(cat "$FAKE_EXEC_FAIL_AT")" ]; then
	exit 1
fi
if [ -n "$FAKE_EXEC_EXIT" ]; then exit "$(cat "$FAKE_EXEC_EXIT")"; fi
exit 0
`

type fakeCLI struct {
	t       *testing.T
	logPath string
}

func newFakeCLI(t *testing.T, names ...string) *fakeCLI {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o750); err != nil {
		t.Fatalf("create fake bin dir: %v", err)
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(fakeCLIScript), 0o755); err != nil {
			t.Fatalf("write fake %s: %v", name, err)
		}
	}
	logPath := filepath.Join(dir, "calls.log")
	if err := os.WriteFile(logPath, nil, 0o600); err != nil {
		t.Fatalf("create call log: %v", err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_EXEC_LOG", logPath)
	return &fakeCLI{t: t, logPath: logPath}
}

func (f *fakeCLI) option(name, content string) *fakeCLI {
	f.t.Helper()
	path := filepath.Join(filepath.Dir(f.logPath), name+".txt")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		f.t.Fatalf("write fake option %s: %v", name, err)
	}
	f.t.Setenv("FAKE_EXEC_"+name, path)
	return f
}

func (f *fakeCLI) calls() []string {
	f.t.Helper()
	data, err := os.ReadFile(f.logPath)
	if err != nil {
		f.t.Fatalf("read call log: %v", err)
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func (f *fakeCLI) requireCall(t *testing.T, want string) {
	t.Helper()
	for _, call := range f.calls() {
		if call == want {
			return
		}
	}
	t.Fatalf("missing command %q in calls %v", want, f.calls())
}

func requireResourceSuccess(t *testing.T, resp *plugin.ResourceResponse) map[string]interface{} {
	t.Helper()
	if resp == nil {
		t.Fatal("nil response")
	}
	if !resp.Success || resp.Error != nil {
		t.Fatalf("expected success, got %#v", resp)
	}
	var result map[string]interface{}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode result: %v (%s)", err, resp.Result)
	}
	return result
}

func requireResourceError(t *testing.T, resp *plugin.ResourceResponse, code string) {
	t.Helper()
	if resp == nil {
		t.Fatal("nil response")
	}
	if resp.Success || resp.Error == nil {
		t.Fatalf("expected error %s, got %#v", code, resp)
	}
	if resp.Error.Code != code {
		t.Fatalf("expected error code %s, got %s", code, resp.Error.Code)
	}
	if resp.Error.Message == "" {
		t.Fatal("expected error message")
	}
}

func requireRelationshipSuccess(t *testing.T, resp *plugin.RelationshipResponse) map[string]interface{} {
	t.Helper()
	if resp == nil || !resp.Success || resp.Error != nil {
		t.Fatalf("expected relationship success, got %#v", resp)
	}
	var result map[string]interface{}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode relationship result: %v", err)
	}
	return result
}

func resourceRequest(payload string) *plugin.ResourceRequest {
	return &plugin.ResourceRequest{Operation: "test", Payload: []byte(payload)}
}

type nvmeFixture struct {
	root       string
	configFile string
}

func setupNVMeOF(t *testing.T) nvmeFixture {
	t.Helper()
	dir := t.TempDir()
	fixture := nvmeFixture{root: filepath.Join(dir, "backing"), configFile: filepath.Join(dir, "nvmet", "config.json")}
	t.Setenv("ORION_NVMEOF_TRADDR", "10.0.0.20")
	t.Setenv("ORION_NVMEOF_TRSVCID", "4420")
	t.Setenv("ORION_NVMEOF_NQN_PREFIX", "nqn.2026-01.io.orion")
	t.Setenv("ORION_NVMEOF_BACKING_ROOT", fixture.root)
	t.Setenv("ORION_NVMEOF_CONFIG", fixture.configFile)
	return fixture
}

func readNVMeConfig(t *testing.T, path string) nvmetFile {
	t.Helper()
	file, err := readConfig(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	return file
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ORION_NVMEOF_TRADDR", "10.0.0.20")
	t.Setenv("ORION_NVMEOF_TRSVCID", "")
	t.Setenv("ORION_NVMEOF_NQN_PREFIX", "")
	t.Setenv("ORION_NVMEOF_BACKING_ROOT", filepath.Join(dir, "backing"))
	t.Setenv("ORION_NVMEOF_CONFIG", filepath.Join(dir, "config.json"))
	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.traddr != "10.0.0.20" || cfg.trsvcid != "4420" || cfg.nqnPrefix != "nqn.2026-01.io.orion" {
		t.Fatalf("unexpected config: %#v", cfg)
	}

	t.Setenv("ORION_NVMEOF_TRADDR", "")
	if _, err := loadConfig(); err == nil {
		t.Fatal("expected missing traddr error")
	}

	t.Setenv("ORION_NVMEOF_TRADDR", "10.0.0.20")
	t.Setenv("ORION_NVMEOF_BACKING_ROOT", "relative")
	if _, err := loadConfig(); err == nil {
		t.Fatal("expected relative backing root error")
	}

	t.Setenv("ORION_NVMEOF_BACKING_ROOT", filepath.Join(dir, "backing"))
	t.Setenv("ORION_NVMEOF_CONFIG", "relative.json")
	if _, err := loadConfig(); err == nil {
		t.Fatal("expected relative config path error")
	}
}

func TestReadConfig(t *testing.T) {
	dir := t.TempDir()
	file, err := readConfig(filepath.Join(dir, "absent.json"))
	if err != nil {
		t.Fatalf("missing config should be empty: %v", err)
	}
	if len(file.Subsystems) != 0 || len(file.Ports) != 0 {
		t.Fatalf("expected empty config: %#v", file)
	}

	invalid := filepath.Join(dir, "invalid.json")
	if err := os.WriteFile(invalid, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readConfig(invalid); err == nil {
		t.Fatal("expected decode error")
	}

	notDir := filepath.Join(dir, "file-as-dir")
	if err := os.WriteFile(notDir, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readConfig(filepath.Join(notDir, "config.json")); err == nil {
		t.Fatal("expected read error")
	}
}

func TestApplyConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nvmet", "config.json")
	fake := newFakeCLI(t, "nvmetcli")
	file := nvmetFile{
		Ports:      []nvmetPort{{PortID: 1, Addr: nvmetAddr{Trtype: "tcp", Traddr: "10.0.0.20", Trsvcid: "4420"}, Subsystems: []string{"nqn.test:vol1"}}},
		Subsystems: []nvmetSubsystem{{NQN: "nqn.test:vol1", AllowAnyHost: 1}},
	}
	if err := applyConfig(context.Background(), path, file); err != nil {
		t.Fatalf("applyConfig: %v", err)
	}
	stored := readNVMeConfig(t, path)
	if len(stored.Subsystems) != 1 || stored.Subsystems[0].NQN != "nqn.test:vol1" {
		t.Fatalf("unexpected stored config: %#v", stored)
	}
	if len(stored.Ports) != 1 || stored.Ports[0].Subsystems[0] != "nqn.test:vol1" {
		t.Fatalf("unexpected stored ports: %#v", stored.Ports)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat config: %v", err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("unexpected permissions: %v", info.Mode().Perm())
	}
	calls := fake.calls()
	if len(calls) != 1 || !strings.HasPrefix(calls[0], "nvmetcli restore ") || !strings.Contains(calls[0], ".orion-nvmet-") {
		t.Fatalf("unexpected calls: %v", calls)
	}
}

func TestApplyConfigFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	newFakeCLI(t, "nvmetcli").option("EXIT", "1")
	if err := applyConfig(context.Background(), path, nvmetFile{}); err == nil {
		t.Fatal("expected apply error")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("config must not be written on failure, stat err = %v", err)
	}
}

func TestApplyConfigDirectoryFailure(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	newFakeCLI(t, "nvmetcli")
	if err := applyConfig(context.Background(), filepath.Join(blocker, "config.json"), nvmetFile{}); err == nil {
		t.Fatal("expected directory creation error")
	}
}

func TestEnsurePort(t *testing.T) {
	cfg := nvmeConfig{traddr: "10.0.0.20", trsvcid: "4420"}
	file := nvmetFile{}
	port := ensurePort(&file, cfg)
	if port.PortID != 1 || port.Addr.Traddr != "10.0.0.20" || port.Addr.Trsvcid != "4420" || port.Addr.Trtype != "tcp" || port.Addr.Adrfam != "ipv4" {
		t.Fatalf("unexpected new port: %#v", port)
	}
	if len(file.Ports) != 1 {
		t.Fatalf("expected port appended: %#v", file.Ports)
	}

	file = nvmetFile{Ports: []nvmetPort{{PortID: 3, Addr: nvmetAddr{Traddr: "10.0.0.20", Trsvcid: "4420"}}, {PortID: 5, Addr: nvmetAddr{Traddr: "10.0.0.30", Trsvcid: "4420"}}}}
	port = ensurePort(&file, cfg)
	if port.PortID != 3 {
		t.Fatalf("expected reuse of matching port 3, got %#v", port)
	}
	if len(file.Ports) != 2 {
		t.Fatalf("expected no new port: %#v", file.Ports)
	}

	file = nvmetFile{Ports: []nvmetPort{{PortID: 5, Addr: nvmetAddr{Traddr: "10.0.0.30", Trsvcid: "4420"}}}}
	port = ensurePort(&file, cfg)
	if port.PortID != 6 {
		t.Fatalf("expected next port id 6, got %#v", port)
	}
	if len(file.Ports) != 2 {
		t.Fatalf("expected port appended: %#v", file.Ports)
	}
}

func TestContainsHelpers(t *testing.T) {
	file := nvmetFile{Subsystems: []nvmetSubsystem{{NQN: "nqn.test:vol1"}}}
	if !containsSubsystem(file, "nqn.test:vol1") {
		t.Fatal("expected subsystem to be found")
	}
	if containsSubsystem(file, "nqn.test:other") {
		t.Fatal("unexpected subsystem match")
	}
	if !containsString([]string{"a", "b"}, "b") || containsString([]string{"a"}, "b") {
		t.Fatal("containsString mismatch")
	}
	got := removeString([]string{"a", "b", "a"}, "a")
	if len(got) != 1 || got[0] != "b" {
		t.Fatalf("removeString = %v", got)
	}
}

func TestBytesForGB(t *testing.T) {
	if got := bytesForGB(2); got != "2147483648" {
		t.Fatalf("bytesForGB(2) = %q", got)
	}
	if got := bytesForGB(0.5); got != "536870912" {
		t.Fatalf("bytesForGB(0.5) = %q", got)
	}
}

func TestValidateNameAndFirstNonEmpty(t *testing.T) {
	if err := validateName("volume-1"); err != nil {
		t.Fatalf("expected valid name: %v", err)
	}
	for _, name := range []string{"", strings.Repeat("a", 129), "bad name"} {
		if err := validateName(name); err == nil {
			t.Fatalf("expected %q to be invalid", name)
		}
	}
	if got := firstNonEmpty("", "b"); got != "b" {
		t.Fatalf("firstNonEmpty = %q", got)
	}
	if got := firstNonEmpty("", ""); got != "" {
		t.Fatalf("firstNonEmpty = %q", got)
	}
}

func TestHandleCreateWritesConfig(t *testing.T) {
	fixture := setupNVMeOF(t)
	fake := newFakeCLI(t, "truncate", "nvmetcli")

	resp, err := handleCreate(context.Background(), resourceRequest(`{"name":"vol1","sizeGb":2}`))
	if err != nil {
		t.Fatalf("handleCreate: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["id"] != "vol1" || result["nqn"] != "nqn.2026-01.io.orion:vol1" || result["status"] != "available" {
		t.Fatalf("unexpected result: %#v", result)
	}
	if result["traddr"] != "10.0.0.20" || result["trsvcid"] != "4420" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "truncate -s 2147483648 "+filepath.Join(fixture.root, "vol1.img"))

	stored := readNVMeConfig(t, fixture.configFile)
	if len(stored.Subsystems) != 1 {
		t.Fatalf("expected one subsystem: %#v", stored)
	}
	subsystem := stored.Subsystems[0]
	if subsystem.NQN != "nqn.2026-01.io.orion:vol1" || subsystem.AllowAnyHost != 1 {
		t.Fatalf("unexpected subsystem: %#v", subsystem)
	}
	if len(subsystem.Namespaces) != 1 || subsystem.Namespaces[0].Device.Path != filepath.Join(fixture.root, "vol1.img") {
		t.Fatalf("unexpected namespaces: %#v", subsystem.Namespaces)
	}
	if len(stored.Ports) != 1 || stored.Ports[0].PortID != 1 || !containsString(stored.Ports[0].Subsystems, subsystem.NQN) {
		t.Fatalf("unexpected ports: %#v", stored.Ports)
	}
}

func TestHandleCreateReusesPort(t *testing.T) {
	fixture := setupNVMeOF(t)
	newFakeCLI(t, "truncate", "nvmetcli")
	existing := nvmetFile{Ports: []nvmetPort{{
		PortID:     9,
		Addr:       nvmetAddr{Trtype: "tcp", Adrfam: "ipv4", Traddr: "10.0.0.20", Trsvcid: "4420"},
		Subsystems: []string{"nqn.2026-01.io.orion:vol1"},
	}}}
	if err := applyConfig(context.Background(), fixture.configFile, existing); err != nil {
		t.Fatalf("seed config: %v", err)
	}

	for _, name := range []string{"vol1", "vol2"} {
		resp, err := handleCreate(context.Background(), resourceRequest(`{"name":"`+name+`","sizeGb":1}`))
		if err != nil {
			t.Fatalf("handleCreate %s: %v", name, err)
		}
		requireResourceSuccess(t, resp)
	}
	stored := readNVMeConfig(t, fixture.configFile)
	if len(stored.Ports) != 1 || stored.Ports[0].PortID != 9 {
		t.Fatalf("expected reused port 9: %#v", stored.Ports)
	}
	if len(stored.Ports[0].Subsystems) != 2 {
		t.Fatalf("expected both subsystems on port: %#v", stored.Ports[0].Subsystems)
	}
	if len(stored.Subsystems) != 2 {
		t.Fatalf("expected two subsystems: %#v", stored.Subsystems)
	}
}

func TestHandleCreateWithBackingPath(t *testing.T) {
	fixture := setupNVMeOF(t)
	backing := filepath.Join(t.TempDir(), "existing.img")
	fake := newFakeCLI(t, "truncate", "nvmetcli")

	resp, err := handleCreate(context.Background(), resourceRequest(`{"name":"vol1","backing_path":"`+backing+`"}`))
	if err != nil {
		t.Fatalf("handleCreate: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["backing_path"] != backing {
		t.Fatalf("unexpected backing path: %#v", result)
	}
	for _, call := range fake.calls() {
		if strings.HasPrefix(call, "truncate") {
			t.Fatalf("truncate must not run: %v", fake.calls())
		}
	}
	if stored := readNVMeConfig(t, fixture.configFile); stored.Subsystems[0].Namespaces[0].Device.Path != backing {
		t.Fatalf("unexpected namespace path: %#v", stored)
	}
}

func TestHandleCreateValidation(t *testing.T) {
	setupNVMeOF(t)
	newFakeCLI(t, "truncate", "nvmetcli")
	for _, payload := range []string{`{`, `{"sizeGb":1}`, `{"name":"bad name","sizeGb":1}`, `{"name":"vol1"}`, `{"name":"vol1","backing_path":"relative.img"}`} {
		resp, err := handleCreate(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleCreate: %v", err)
		}
		requireResourceError(t, resp, "INVALID_INPUT")
	}
}

func TestHandleCreateConfigErrors(t *testing.T) {
	newFakeCLI(t, "truncate", "nvmetcli")
	t.Setenv("ORION_NVMEOF_TRADDR", "")
	resp, err := handleCreate(context.Background(), resourceRequest(`{"name":"vol1","sizeGb":1}`))
	if err != nil {
		t.Fatalf("handleCreate: %v", err)
	}
	requireResourceError(t, resp, "NVMEOF_CONFIG_ERROR")

	setupNVMeOF(t)
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ORION_NVMEOF_CONFIG", filepath.Join(blocker, "config.json"))
	resp, err = handleCreate(context.Background(), resourceRequest(`{"name":"vol1","backing_path":"`+filepath.Join(t.TempDir(), "x.img")+`"}`))
	if err != nil {
		t.Fatalf("handleCreate: %v", err)
	}
	requireResourceError(t, resp, "NVMEOF_CONFIG_ERROR")
}

func TestHandleCreateExistingSubsystem(t *testing.T) {
	fixture := setupNVMeOF(t)
	newFakeCLI(t, "truncate", "nvmetcli")
	existing := nvmetFile{Subsystems: []nvmetSubsystem{{NQN: "nqn.2026-01.io.orion:vol1"}}}
	if err := applyConfig(context.Background(), fixture.configFile, existing); err != nil {
		t.Fatalf("seed config: %v", err)
	}
	resp, err := handleCreate(context.Background(), resourceRequest(`{"name":"vol1","backing_path":"`+filepath.Join(t.TempDir(), "x.img")+`"}`))
	if err != nil {
		t.Fatalf("handleCreate: %v", err)
	}
	requireResourceError(t, resp, "NVMEOF_CREATE_FAILED")
}

func TestHandleCreateCommandFailures(t *testing.T) {
	fixture := setupNVMeOF(t)
	newFakeCLI(t, "truncate", "nvmetcli").option("FAIL_AT", "1")
	resp, err := handleCreate(context.Background(), resourceRequest(`{"name":"vol1","sizeGb":1}`))
	if err != nil {
		t.Fatalf("handleCreate: %v", err)
	}
	requireResourceError(t, resp, "NVMEOF_CREATE_FAILED")

	newFakeCLI(t, "truncate", "nvmetcli").option("FAIL_AT", "1")
	backing := filepath.Join(fixture.root, "vol2.img")
	resp, err = handleCreate(context.Background(), resourceRequest(`{"name":"vol2","backing_path":"`+backing+`"}`))
	if err != nil {
		t.Fatalf("handleCreate: %v", err)
	}
	requireResourceError(t, resp, "NVMEOF_APPLY_FAILED")
	if stored := readNVMeConfig(t, fixture.configFile); len(stored.Subsystems) != 0 {
		t.Fatalf("config must not change on apply failure: %#v", stored)
	}
}

func TestHandleDeleteRemovesSubsystem(t *testing.T) {
	fixture := setupNVMeOF(t)
	newFakeCLI(t, "nvmetcli")
	backing := filepath.Join(fixture.root, "vol1.img")
	seed := nvmetFile{
		Ports: []nvmetPort{{PortID: 1, Addr: nvmetAddr{Traddr: "10.0.0.20", Trsvcid: "4420"}, Subsystems: []string{"nqn.2026-01.io.orion:vol1", "nqn.2026-01.io.orion:vol2"}}},
		Subsystems: []nvmetSubsystem{
			{NQN: "nqn.2026-01.io.orion:vol1", Namespaces: []nvmetNamespace{{Device: nvmetDevice{Path: backing}}}},
			{NQN: "nqn.2026-01.io.orion:vol2", Namespaces: []nvmetNamespace{{Device: nvmetDevice{Path: "/dev/sdb"}}}},
		},
	}
	if err := applyConfig(context.Background(), fixture.configFile, seed); err != nil {
		t.Fatalf("seed config: %v", err)
	}
	if err := os.MkdirAll(fixture.root, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backing, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := newFakeCLI(t, "nvmetcli")

	resp, err := handleDelete(context.Background(), resourceRequest(`{"id":"vol1"}`))
	if err != nil {
		t.Fatalf("handleDelete: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["id"] != "vol1" || result["status"] != "deleted" {
		t.Fatalf("unexpected result: %#v", result)
	}
	if len(fake.calls()) != 1 || !strings.HasPrefix(fake.calls()[0], "nvmetcli restore ") {
		t.Fatalf("expected a single nvmetcli restore call, got %v", fake.calls())
	}
	stored := readNVMeConfig(t, fixture.configFile)
	if len(stored.Subsystems) != 1 || stored.Subsystems[0].NQN != "nqn.2026-01.io.orion:vol2" {
		t.Fatalf("expected only vol2 subsystem: %#v", stored.Subsystems)
	}
	if len(stored.Ports) != 1 || len(stored.Ports[0].Subsystems) != 1 || stored.Ports[0].Subsystems[0] != "nqn.2026-01.io.orion:vol2" {
		t.Fatalf("expected port membership cleanup: %#v", stored.Ports)
	}
	if _, err := os.Stat(backing); !os.IsNotExist(err) {
		t.Fatalf("expected backing file removal, stat err = %v", err)
	}
}

func TestHandleDeleteValidationAndFailures(t *testing.T) {
	setupNVMeOF(t)
	newFakeCLI(t, "nvmetcli")
	for _, payload := range []string{`{`, `{}`, `{"id":"bad id"}`} {
		resp, err := handleDelete(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleDelete: %v", err)
		}
		requireResourceError(t, resp, "INVALID_INPUT")
	}

	newFakeCLI(t, "nvmetcli").option("EXIT", "1")
	resp, err := handleDelete(context.Background(), resourceRequest(`{"id":"vol1"}`))
	if err != nil {
		t.Fatalf("handleDelete: %v", err)
	}
	requireResourceError(t, resp, "NVMEOF_DELETE_FAILED")

	t.Setenv("ORION_NVMEOF_TRADDR", "")
	resp, err = handleDelete(context.Background(), resourceRequest(`{"id":"vol1"}`))
	if err != nil {
		t.Fatalf("handleDelete: %v", err)
	}
	requireResourceError(t, resp, "NVMEOF_CONFIG_ERROR")
}

func TestHandleDeletePreservesExternalNamespaces(t *testing.T) {
	fixture := setupNVMeOF(t)
	newFakeCLI(t, "nvmetcli")
	external := filepath.Join(t.TempDir(), "external.img")
	if err := os.WriteFile(external, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	seed := nvmetFile{Subsystems: []nvmetSubsystem{
		{NQN: "nqn.2026-01.io.orion:blockdev", Namespaces: []nvmetNamespace{{Device: nvmetDevice{Path: external}}}},
		{NQN: "nqn.2026-01.io.orion:empty"},
	}}
	if err := applyConfig(context.Background(), fixture.configFile, seed); err != nil {
		t.Fatalf("seed config: %v", err)
	}

	resp, err := handleDelete(context.Background(), resourceRequest(`{"id":"blockdev"}`))
	if err != nil {
		t.Fatalf("handleDelete: %v", err)
	}
	requireResourceSuccess(t, resp)
	if _, err := os.Stat(external); err != nil {
		t.Fatalf("external namespace must not be removed: %v", err)
	}
	stored := readNVMeConfig(t, fixture.configFile)
	if len(stored.Subsystems) != 1 || stored.Subsystems[0].NQN != "nqn.2026-01.io.orion:empty" {
		t.Fatalf("unexpected subsystems: %#v", stored.Subsystems)
	}

	resp, err = handleDelete(context.Background(), resourceRequest(`{"id":"empty"}`))
	if err != nil {
		t.Fatalf("handleDelete: %v", err)
	}
	requireResourceSuccess(t, resp)
	if stored := readNVMeConfig(t, fixture.configFile); len(stored.Subsystems) != 0 {
		t.Fatalf("expected empty config: %#v", stored)
	}
}

func TestHandleResize(t *testing.T) {
	fixture := setupNVMeOF(t)
	fake := newFakeCLI(t, "truncate", "nvmetcli")
	backing := filepath.Join(fixture.root, "vol1.img")
	seed := nvmetFile{Subsystems: []nvmetSubsystem{{NQN: "nqn.2026-01.io.orion:vol1", Namespaces: []nvmetNamespace{{Device: nvmetDevice{Path: backing}}}}}}
	if err := applyConfig(context.Background(), fixture.configFile, seed); err != nil {
		t.Fatalf("seed config: %v", err)
	}

	resp, err := handleResize(context.Background(), resourceRequest(`{"id":"vol1","sizeGb":4}`))
	if err != nil {
		t.Fatalf("handleResize: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["id"] != "vol1" || result["sizeGb"].(float64) != 4 || result["status"] != "available" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "truncate -s 4294967296 "+backing)
}

func TestHandleResizeErrors(t *testing.T) {
	fixture := setupNVMeOF(t)
	newFakeCLI(t, "truncate", "nvmetcli")
	for _, payload := range []string{`{`, `{"id":"vol1"}`, `{"id":"vol1","sizeGb":0}`} {
		resp, err := handleResize(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleResize: %v", err)
		}
		requireResourceError(t, resp, "INVALID_INPUT")
	}

	resp, err := handleResize(context.Background(), resourceRequest(`{"id":"absent","sizeGb":1}`))
	if err != nil {
		t.Fatalf("handleResize: %v", err)
	}
	requireResourceError(t, resp, "NVMEOF_NOT_FOUND")

	seed := nvmetFile{Subsystems: []nvmetSubsystem{{NQN: "nqn.2026-01.io.orion:blockdev", Namespaces: []nvmetNamespace{{Device: nvmetDevice{Path: "/dev/sdb"}}}}}}
	if err := applyConfig(context.Background(), fixture.configFile, seed); err != nil {
		t.Fatalf("seed config: %v", err)
	}
	resp, err = handleResize(context.Background(), resourceRequest(`{"id":"blockdev","sizeGb":1}`))
	if err != nil {
		t.Fatalf("handleResize: %v", err)
	}
	requireResourceError(t, resp, "NVMEOF_RESIZE_FAILED")

	t.Setenv("ORION_NVMEOF_TRADDR", "")
	resp, err = handleResize(context.Background(), resourceRequest(`{"id":"vol1","sizeGb":1}`))
	if err != nil {
		t.Fatalf("handleResize: %v", err)
	}
	requireResourceError(t, resp, "NVMEOF_CONFIG_ERROR")
}

func TestHandleResizeCommandFailure(t *testing.T) {
	fixture := setupNVMeOF(t)
	fake := newFakeCLI(t, "truncate", "nvmetcli")
	backing := filepath.Join(fixture.root, "vol1.img")
	seed := nvmetFile{Subsystems: []nvmetSubsystem{{NQN: "nqn.2026-01.io.orion:vol1", Namespaces: []nvmetNamespace{{Device: nvmetDevice{Path: backing}}}}}}
	if err := applyConfig(context.Background(), fixture.configFile, seed); err != nil {
		t.Fatalf("seed config: %v", err)
	}
	fake.option("EXIT", "1")
	resp, err := handleResize(context.Background(), resourceRequest(`{"id":"vol1","sizeGb":2}`))
	if err != nil {
		t.Fatalf("handleResize: %v", err)
	}
	requireResourceError(t, resp, "NVMEOF_RESIZE_FAILED")
}

func TestHandleAttach(t *testing.T) {
	setupNVMeOF(t)
	fake := newFakeCLI(t, "nvme")
	resp, err := handleAttach(context.Background(), resourceRequest(`{"volume_id":"vol1"}`))
	if err != nil {
		t.Fatalf("handleAttach: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["nqn"] != "nqn.2026-01.io.orion:vol1" || result["traddr"] != "10.0.0.20" || result["trsvcid"] != "4420" || result["status"] != "attached" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "nvme connect -t tcp -n nqn.2026-01.io.orion:vol1 -a 10.0.0.20 -s 4420")

	fake = newFakeCLI(t, "nvme")
	resp, err = handleAttach(context.Background(), resourceRequest(`{"nqn":"nqn.external:vol","traddr":"10.0.0.99","trsvcid":"4421"}`))
	if err != nil {
		t.Fatalf("handleAttach: %v", err)
	}
	requireResourceSuccess(t, resp)
	fake.requireCall(t, "nvme connect -t tcp -n nqn.external:vol -a 10.0.0.99 -s 4421")
}

func TestHandleAttachErrors(t *testing.T) {
	setupNVMeOF(t)
	newFakeCLI(t, "nvme")
	resp, err := handleAttach(context.Background(), resourceRequest(`{`))
	if err != nil {
		t.Fatalf("handleAttach: %v", err)
	}
	requireResourceError(t, resp, "INVALID_INPUT")

	newFakeCLI(t, "nvme").option("EXIT", "1")
	resp, err = handleAttach(context.Background(), resourceRequest(`{"volume_id":"vol1"}`))
	if err != nil {
		t.Fatalf("handleAttach: %v", err)
	}
	requireResourceError(t, resp, "NVMEOF_CONNECT_FAILED")

	t.Setenv("ORION_NVMEOF_TRADDR", "")
	resp, err = handleAttach(context.Background(), resourceRequest(`{"volume_id":"vol1"}`))
	if err != nil {
		t.Fatalf("handleAttach: %v", err)
	}
	requireResourceError(t, resp, "NVMEOF_CONFIG_ERROR")
}

func TestHandleDetach(t *testing.T) {
	fake := newFakeCLI(t, "nvme")
	resp, err := handleDetach(context.Background(), resourceRequest(`{"nqn":"nqn.test:vol1"}`))
	if err != nil {
		t.Fatalf("handleDetach: %v", err)
	}
	result := requireResourceSuccess(t, resp)
	if result["nqn"] != "nqn.test:vol1" || result["status"] != "detached" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "nvme disconnect -n nqn.test:vol1")

	newFakeCLI(t, "nvme")
	for _, payload := range []string{`{`, `{}`} {
		resp, err := handleDetach(context.Background(), resourceRequest(payload))
		if err != nil {
			t.Fatalf("handleDetach: %v", err)
		}
		requireResourceError(t, resp, "INVALID_INPUT")
	}

	newFakeCLI(t, "nvme").option("EXIT", "1")
	resp, err = handleDetach(context.Background(), resourceRequest(`{"nqn":"nqn.test:vol1"}`))
	if err != nil {
		t.Fatalf("handleDetach: %v", err)
	}
	requireResourceError(t, resp, "NVMEOF_DISCONNECT_FAILED")
}

func TestHandlePrepare(t *testing.T) {
	setupNVMeOF(t)
	resp, err := handlePrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: "vol1", TargetResourceID: "instance-1"})
	if err != nil {
		t.Fatalf("handlePrepare: %v", err)
	}
	result := requireRelationshipSuccess(t, resp)
	if result["protocol"] != "nvmeof" || result["transport"] != "tcp" || result["nqn"] != "nqn.2026-01.io.orion:vol1" {
		t.Fatalf("unexpected result: %#v", result)
	}
	if result["traddr"] != "10.0.0.20" || result["trsvcid"] != "4420" || result["instance_id"] != "instance-1" {
		t.Fatalf("unexpected result: %#v", result)
	}

	resp, err = handlePrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: ""})
	if err != nil {
		t.Fatalf("handlePrepare: %v", err)
	}
	if resp.Success || resp.Error == nil || resp.Error.Code != "INVALID_INPUT" {
		t.Fatalf("expected INVALID_INPUT, got %#v", resp)
	}

	t.Setenv("ORION_NVMEOF_TRADDR", "")
	resp, err = handlePrepare(context.Background(), &plugin.RelationshipRequest{SourceResourceID: "vol1"})
	if err != nil {
		t.Fatalf("handlePrepare: %v", err)
	}
	if resp.Success || resp.Error == nil || resp.Error.Code != "NVMEOF_CONFIG_ERROR" {
		t.Fatalf("expected NVMEOF_CONFIG_ERROR, got %#v", resp)
	}
}

func TestHandleRelease(t *testing.T) {
	fake := newFakeCLI(t, "nvme")
	resp, err := handleRelease(context.Background(), &plugin.RelationshipRequest{Payload: []byte(`{"nqn":"nqn.test:vol1"}`)})
	if err != nil {
		t.Fatalf("handleRelease: %v", err)
	}
	result := requireRelationshipSuccess(t, resp)
	if result["status"] != "released" {
		t.Fatalf("unexpected result: %#v", result)
	}
	fake.requireCall(t, "nvme disconnect -n nqn.test:vol1")

	fake = newFakeCLI(t, "nvme")
	if _, err := handleRelease(context.Background(), &plugin.RelationshipRequest{}); err != nil {
		t.Fatalf("handleRelease: %v", err)
	}
	if len(fake.calls()) != 0 {
		t.Fatalf("expected no disconnect calls: %v", fake.calls())
	}

	newFakeCLI(t, "nvme").option("EXIT", "1")
	resp, err = handleRelease(context.Background(), &plugin.RelationshipRequest{Payload: []byte(`{"nqn":"nqn.test:vol1"}`)})
	if err != nil {
		t.Fatalf("handleRelease: %v", err)
	}
	if resp.Success || resp.Error == nil || resp.Error.Code != "NVMEOF_DISCONNECT_FAILED" {
		t.Fatalf("expected NVMEOF_DISCONNECT_FAILED, got %#v", resp)
	}
}

func TestRunCommandAndEnvOr(t *testing.T) {
	fake := newFakeCLI(t, "echo-tool").option("STDOUT", "  hello  \n")
	output, err := runCommand(context.Background(), "echo-tool", "arg")
	if err != nil {
		t.Fatalf("runCommand: %v", err)
	}
	if output != "hello" {
		t.Fatalf("unexpected output %q", output)
	}
	fake.requireCall(t, "echo-tool arg")

	fake.option("STDERR", "boom").option("EXIT", "3")
	if _, err := runCommand(context.Background(), "echo-tool", "fail"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected failure with stderr, got %v", err)
	}

	t.Setenv("ORION_TEST_ENV_OR", "value")
	if got := envOr("ORION_TEST_ENV_OR", "fallback"); got != "value" {
		t.Fatalf("envOr = %q", got)
	}
	t.Setenv("ORION_TEST_ENV_OR", "")
	if got := envOr("ORION_TEST_ENV_OR", "fallback"); got != "fallback" {
		t.Fatalf("envOr = %q", got)
	}
}
