package cli

import (
	"encoding/json"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/horizon/orion/libs/go/kit/pluginmanager"
)

func TestMain(m *testing.M) {
	if os.Getenv("ORION_CLI_PLUGIN_HELPER") == "1" {
		runPluginHelper()
		return
	}
	os.Exit(m.Run())
}

func runPluginHelper() {
	manifest := os.Getenv("ORION_PLUGIN_MANIFEST")
	endpoint := os.Getenv("ORION_PLUGIN_ENDPOINT")
	if manifest == "" || endpoint == "" {
		os.Exit(2)
	}
	if err := os.WriteFile(manifest, []byte(`{"name":"helper"}`), 0o644); err != nil {
		os.Exit(1)
	}
	listener, err := net.Listen("tcp", endpoint)
	if err != nil {
		os.Exit(1)
	}
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	<-interrupt
	_ = listener.Close()
	os.Exit(0)
}

func pluginStatePath(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orion", "plugins.json")
	t.Setenv("ORION_PLUGIN_STATE", path)
	return path
}

func executablePlugin(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "demo-plugin")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write plugin binary: %v", err)
	}
	return path
}

func TestParsePluginEnv(t *testing.T) {
	env, err := parsePluginEnv([]string{"ORION_MODE=test", "EMPTY="})
	if err != nil {
		t.Fatalf("parsePluginEnv: %v", err)
	}
	if env["ORION_MODE"] != "test" || env["EMPTY"] != "" {
		t.Fatalf("unexpected environment: %#v", env)
	}

	if empty, err := parsePluginEnv(nil); err != nil || len(empty) != 0 {
		t.Fatalf("parsePluginEnv(nil) = %#v, %v", empty, err)
	}

	for _, invalid := range []string{"novalue", "=value"} {
		if _, err := parsePluginEnv([]string{invalid}); err == nil {
			t.Fatalf("expected %q to be rejected", invalid)
		}
	}
}

func TestPluginPackageAndInstallPackageCommands(t *testing.T) {
	statePath := pluginStatePath(t)
	binary := executablePlugin(t)
	output := filepath.Join(t.TempDir(), "demo.orion-plugin.tar.gz")

	pack := &pluginPackageCmd{ID: "demo", Name: "Demo", Version: "1.0.0", Vendor: "Orion", Binary: binary, Output: output, Env: []string{"ORION_MODE=test"}}
	stdout, err := captureStdout(t, pack.Run)
	if err != nil {
		t.Fatalf("package plugin: %v", err)
	}
	if !strings.Contains(stdout, "plugin package created: "+output) {
		t.Fatalf("unexpected package output: %s", stdout)
	}
	if _, err := os.Stat(output); err != nil {
		t.Fatalf("package file missing: %v", err)
	}

	install := &pluginInstallPackageCmd{Package: output}
	stdout, err = captureStdout(t, install.Run)
	if err != nil {
		t.Fatalf("install package: %v", err)
	}
	if !strings.Contains(stdout, "plugin demo installed from package") {
		t.Fatalf("unexpected install output: %s", stdout)
	}

	m, err := pluginmanager.New(statePath)
	if err != nil {
		t.Fatalf("open plugin manager: %v", err)
	}
	list := m.List()
	if len(list) != 1 || list[0].Spec.ID != "demo" {
		t.Fatalf("unexpected installed plugins: %#v", list)
	}
	if _, err := os.Stat(list[0].Spec.Binary); err != nil {
		t.Fatalf("installed binary missing: %v", err)
	}

	if err := (&pluginInstallPackageCmd{Package: filepath.Join(t.TempDir(), "missing.tar.gz")}).Run(); err == nil {
		t.Fatal("expected installing a missing package to fail")
	}

	invalid := &pluginPackageCmd{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: binary, Output: output, Env: []string{"broken"}}
	if err := invalid.Run(); err == nil || !strings.Contains(err.Error(), "invalid plugin environment") {
		t.Fatalf("unexpected error for invalid environment: %v", err)
	}

	missingBinary := &pluginPackageCmd{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: filepath.Join(t.TempDir(), "missing"), Output: output}
	if err := missingBinary.Run(); err == nil {
		t.Fatal("expected packaging a missing binary to fail")
	}
}

func TestPluginInstallCommand(t *testing.T) {
	statePath := pluginStatePath(t)
	binary := executablePlugin(t)

	cmd := &pluginInstallCmd{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: binary, Env: []string{"ORION_MODE=test"}}
	stdout, err := captureStdout(t, cmd.Run)
	if err != nil {
		t.Fatalf("install plugin: %v", err)
	}
	if !strings.Contains(stdout, "plugin demo installed") {
		t.Fatalf("unexpected install output: %s", stdout)
	}

	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	if !strings.Contains(string(data), `"ORION_MODE": "test"`) {
		t.Fatalf("state missing plugin environment: %s", data)
	}

	invalid := &pluginInstallCmd{Name: "Demo", Version: "1.0.0", Binary: binary}
	if err := invalid.Run(); err == nil {
		t.Fatal("expected install without an id to fail")
	}

	invalidEnv := &pluginInstallCmd{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: binary, Env: []string{"broken"}}
	if err := invalidEnv.Run(); err == nil {
		t.Fatal("expected install with an invalid environment to fail")
	}
}

func TestPluginDiscoverCommand(t *testing.T) {
	pluginStatePath(t)
	dir := t.TempDir()
	descriptor, err := json.Marshal(pluginmanager.Spec{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: "demo-plugin"})
	if err != nil {
		t.Fatalf("encode descriptor: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "demo.plugin.json"), descriptor, 0o644); err != nil {
		t.Fatalf("write descriptor: %v", err)
	}

	stdout, err := captureStdout(t, (&pluginDiscoverCmd{Directory: dir}).Run)
	if err != nil {
		t.Fatalf("discover plugins: %v", err)
	}
	if !strings.Contains(stdout, "plugin demo installed") {
		t.Fatalf("unexpected discover output: %s", stdout)
	}

	empty := t.TempDir()
	stdout, err = captureStdout(t, (&pluginDiscoverCmd{Directory: empty}).Run)
	if err != nil {
		t.Fatalf("discover empty directory: %v", err)
	}
	if !strings.Contains(stdout, "no plugin descriptors found") {
		t.Fatalf("unexpected empty discover output: %s", stdout)
	}

	if err := (&pluginDiscoverCmd{Directory: filepath.Join(t.TempDir(), "missing")}).Run(); err == nil {
		t.Fatal("expected discovery of a missing directory to fail")
	}

	invalidDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(invalidDir, "broken.plugin.json"), []byte("not-json"), 0o644); err != nil {
		t.Fatalf("write invalid descriptor: %v", err)
	}
	if err := (&pluginDiscoverCmd{Directory: invalidDir}).Run(); err == nil {
		t.Fatal("expected discovery of an invalid descriptor to fail")
	}
}

func TestPluginListCommand(t *testing.T) {
	pluginStatePath(t)
	binary := executablePlugin(t)
	if err := (&pluginInstallCmd{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: binary}).Run(); err != nil {
		t.Fatalf("install plugin: %v", err)
	}

	stdout, err := captureStdout(t, (&pluginListCmd{}).Run)
	if err != nil {
		t.Fatalf("list plugins: %v", err)
	}
	var states []pluginmanager.State
	if err := json.Unmarshal([]byte(stdout), &states); err != nil {
		t.Fatalf("decode plugin list: %v", err)
	}
	if len(states) != 1 || states[0].Spec.ID != "demo" || states[0].Status != "stopped" {
		t.Fatalf("unexpected plugin list: %#v", states)
	}

	statePath := os.Getenv("ORION_PLUGIN_STATE")
	if err := os.WriteFile(statePath, []byte("not-json"), 0o644); err != nil {
		t.Fatalf("corrupt plugin state: %v", err)
	}
	if err := (&pluginListCmd{}).Run(); err == nil {
		t.Fatal("expected list to fail with corrupt state")
	}
}

func TestPluginLifecycleCommands(t *testing.T) {
	statePath := pluginStatePath(t)
	binary, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatalf("resolve test binary: %v", err)
	}
	if err := (&pluginInstallCmd{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: binary, Env: []string{"ORION_CLI_PLUGIN_HELPER=1"}}).Run(); err != nil {
		t.Fatalf("install helper plugin: %v", err)
	}

	stdout, err := captureStdout(t, (&pluginStartCmd{ID: "demo"}).Run)
	if err != nil {
		t.Fatalf("start plugin: %v", err)
	}
	if !strings.Contains(stdout, "plugin demo running at 127.0.0.1:") {
		t.Fatalf("unexpected start output: %s", stdout)
	}

	stdout, err = captureStdout(t, (&pluginDoctorCmd{ID: "demo"}).Run)
	if err != nil {
		t.Fatalf("doctor plugin: %v", err)
	}
	var diagnostic pluginmanager.Diagnostic
	if err := json.Unmarshal([]byte(stdout), &diagnostic); err != nil {
		t.Fatalf("decode diagnostic: %v", err)
	}
	if !diagnostic.Installed || !diagnostic.BinaryExists || !diagnostic.Reachable || diagnostic.Status != "running" {
		t.Fatalf("unexpected diagnostic: %#v", diagnostic)
	}
	if diagnostic.Endpoint == "" || diagnostic.Manifest == "" {
		t.Fatalf("diagnostic missing endpoint or manifest: %#v", diagnostic)
	}
	if diagnostic.ManifestExists != true {
		t.Fatalf("expected manifest to exist: %#v", diagnostic)
	}

	stdout, err = captureStdout(t, (&pluginStopCmd{ID: "demo"}).Run)
	if err != nil {
		t.Fatalf("stop plugin: %v", err)
	}
	if !strings.Contains(stdout, "plugin demo stopped") {
		t.Fatalf("unexpected stop output: %s", stdout)
	}
	waitForPluginStatus(t, statePath, "demo", "stopped")

	stdout, err = captureStdout(t, (&pluginUninstallCmd{ID: "demo"}).Run)
	if err != nil {
		t.Fatalf("uninstall plugin: %v", err)
	}
	if !strings.Contains(stdout, "plugin demo uninstalled") {
		t.Fatalf("unexpected uninstall output: %s", stdout)
	}

	if err := (&pluginStartCmd{ID: "missing"}).Run(); err == nil {
		t.Fatal("expected start of an unknown plugin to fail")
	}
	if err := (&pluginStopCmd{ID: "missing"}).Run(); err == nil {
		t.Fatal("expected stop of an unknown plugin to fail")
	}
	if err := (&pluginUninstallCmd{ID: "missing"}).Run(); err == nil {
		t.Fatal("expected uninstall of an unknown plugin to fail")
	}
	if err := (&pluginDoctorCmd{ID: "missing"}).Run(); err == nil {
		t.Fatal("expected doctor of an unknown plugin to fail")
	}
}

func TestPluginDoctorMissingBinary(t *testing.T) {
	pluginStatePath(t)
	missing := filepath.Join(t.TempDir(), "missing")
	if err := (&pluginInstallCmd{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: missing}).Run(); err != nil {
		t.Fatalf("install plugin: %v", err)
	}

	stdout, err := captureStdout(t, (&pluginDoctorCmd{ID: "demo"}).Run)
	if err != nil {
		t.Fatalf("doctor plugin: %v", err)
	}
	var diagnostic pluginmanager.Diagnostic
	if err := json.Unmarshal([]byte(stdout), &diagnostic); err != nil {
		t.Fatalf("decode diagnostic: %v", err)
	}
	if diagnostic.BinaryExists || diagnostic.Error != "plugin binary does not exist" {
		t.Fatalf("unexpected diagnostic: %#v", diagnostic)
	}

	if err := (&pluginStartCmd{ID: "demo"}).Run(); err == nil {
		t.Fatal("expected start with a missing binary to fail")
	}
}

func TestPluginManagerConfigurationErrors(t *testing.T) {
	t.Setenv("ORION_PLUGIN_STATE", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")

	if _, err := newPluginManager(); err == nil {
		t.Fatal("expected plugin manager creation to fail without a config directory")
	}
	if err := (&pluginListCmd{}).Run(); err == nil {
		t.Fatal("expected plugin list to fail without a config directory")
	}
	if err := printPluginJSON(make(chan int)); err == nil {
		t.Fatal("expected printPluginJSON to fail for an unmarshalable value")
	}
}

func waitForPluginStatus(t *testing.T, statePath, id, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		m, err := pluginmanager.New(statePath)
		if err != nil {
			t.Fatalf("open plugin manager: %v", err)
		}
		status := ""
		for _, state := range m.List() {
			if state.Spec.ID == id {
				status = state.Status
			}
		}
		if status == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("plugin %s status = %q, want %q", id, status, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
