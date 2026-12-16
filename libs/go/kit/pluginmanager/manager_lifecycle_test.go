package pluginmanager

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const helperModeEnv = "ORION_TEST_PLUGIN_HELPER"

func TestPluginHelperProcess(t *testing.T) {
	if os.Getenv(helperModeEnv) != "1" {
		return
	}
	switch os.Getenv("ORION_TEST_PLUGIN_HELPER_MODE") {
	case "sleep":
		time.Sleep(10 * time.Second)
		os.Exit(0)
	}
	endpoint := os.Getenv("ORION_PLUGIN_ENDPOINT")
	manifest := os.Getenv("ORION_PLUGIN_MANIFEST")
	if endpoint == "" || manifest == "" {
		os.Exit(10)
	}
	if err := os.WriteFile(manifest, []byte(`{"id":"helper"}`), 0o644); err != nil {
		os.Exit(11)
	}
	listener, err := net.Listen("tcp", endpoint)
	if err != nil {
		os.Exit(12)
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	<-signals
	_ = listener.Close()
	os.Exit(0)
}

func helperSpec(t *testing.T, mode string) Spec {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{helperModeEnv: "1"}
	if mode != "" {
		env["ORION_TEST_PLUGIN_HELPER_MODE"] = mode
	}
	return Spec{
		ID:      "helper",
		Name:    "Helper",
		Version: "1.0.0",
		Binary:  executable,
		Args:    []string{"-test.run=^TestPluginHelperProcess$"},
		Env:     env,
	}
}

func newTestManager(t *testing.T) *Manager {
	t.Helper()
	manager, err := New(filepath.Join(t.TempDir(), "plugins.json"))
	if err != nil {
		t.Fatal(err)
	}
	return manager
}

func startSleepProcess(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("/bin/sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd
}

func waitForStatus(t *testing.T, manager *Manager, id, status string) State {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, state := range manager.List() {
			if state.Spec.ID == id && state.Status == status {
				return state
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("plugin %q did not reach status %q: %#v", id, status, manager.List())
	return State{}
}

func waitForProcessMatch(t *testing.T, pid int, binary string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if processMatches(pid, binary) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("process %d never matched %s", pid, binary)
}

func waitForSettled(t *testing.T, manager *Manager, id string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		manager.mu.RLock()
		state, exists := manager.states[id]
		busy := len(manager.processes) > 0
		manager.mu.RUnlock()
		if !busy && (!exists || state.PID == 0) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("plugin %q did not settle: %#v", id, manager.List())
}

func TestNewRejectsInvalidState(t *testing.T) {
	if _, err := New(""); err == nil {
		t.Fatal("expected state path error")
	}

	dir := t.TempDir()
	invalid := filepath.Join(dir, "plugins.json")
	if err := os.WriteFile(invalid, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(invalid); err == nil || !strings.Contains(err.Error(), "decode plugin manager state") {
		t.Fatalf("expected decode error, got %v", err)
	}

	if _, err := New(dir); err == nil || !strings.Contains(err.Error(), "read plugin manager state") {
		t.Fatalf("expected read error, got %v", err)
	}
}

func TestNewReconcilesPersistedProcesses(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "plugins.json")
	sleep := startSleepProcess(t)
	waitForProcessMatch(t, sleep.Process.Pid, "/bin/sleep")
	dead := startSleepProcess(t)
	if err := dead.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = dead.Wait()

	saved := persisted{
		Specs: map[string]Spec{
			"live":  {ID: "live", Name: "Live", Version: "1.0.0", Binary: "/bin/sleep"},
			"dead":  {ID: "dead", Name: "Dead", Version: "1.0.0", Binary: "/bin/sleep"},
			"stale": {ID: "stale", Name: "Stale", Version: "1.0.0", Binary: "/bin/sleep"},
		},
		States: map[string]State{
			"live":  {PID: sleep.Process.Pid, Endpoint: "127.0.0.1:1", Manifest: filepath.Join(dir, "live.json")},
			"dead":  {PID: dead.Process.Pid, Endpoint: "127.0.0.1:2", Manifest: filepath.Join(dir, "dead.json")},
			"stale": {PID: 0},
		},
	}
	data, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	manager, err := New(statePath)
	if err != nil {
		t.Fatal(err)
	}
	states := make(map[string]State, 3)
	for _, state := range manager.List() {
		states[state.Spec.ID] = state
	}
	if states["live"].Status != "running" || states["live"].Endpoint == "" {
		t.Fatalf("live process was not detected: %#v", states["live"])
	}
	for _, id := range []string{"dead", "stale"} {
		if states[id].Status != "stopped" || states[id].PID != 0 || states[id].Endpoint != "" {
			t.Fatalf("stale process %q was not cleared: %#v", id, states[id])
		}
	}
}

func TestInstallValidatesSpecs(t *testing.T) {
	manager := newTestManager(t)
	cases := []struct {
		name    string
		spec    Spec
		wantErr string
	}{
		{name: "missing id", spec: Spec{Name: "n", Version: "1", Binary: "/bin/true"}, wantErr: "plugin id is required"},
		{name: "missing name", spec: Spec{ID: "i", Version: "1", Binary: "/bin/true"}, wantErr: "plugin name is required"},
		{name: "missing version", spec: Spec{ID: "i", Name: "n", Binary: "/bin/true"}, wantErr: "plugin version is required"},
		{name: "missing binary", spec: Spec{ID: "i", Name: "n", Version: "1"}, wantErr: "plugin binary is required"},
		{name: "invalid binary", spec: Spec{ID: "i", Name: "n", Version: "1", Binary: "/"}, wantErr: "plugin binary is invalid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := manager.Install(tc.spec); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected %q error, got %v", tc.wantErr, err)
			}
		})
	}
	if len(manager.List()) != 0 {
		t.Fatalf("invalid specs must not be installed: %#v", manager.List())
	}
}

func TestInstallPersistsAbsolutePaths(t *testing.T) {
	manager := newTestManager(t)
	spec := Spec{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: "../../bin/true", Manifest: "demo/manifest.json"}
	if err := manager.Install(spec); err != nil {
		t.Fatal(err)
	}
	states := manager.List()
	if len(states) != 1 {
		t.Fatalf("expected one plugin, got %#v", states)
	}
	if !filepath.IsAbs(states[0].Spec.Binary) || !filepath.IsAbs(states[0].Spec.Manifest) {
		t.Fatalf("paths were not normalized: %#v", states[0].Spec)
	}
	if states[0].Manifest != states[0].Spec.Manifest {
		t.Fatalf("manifest was not tracked: %#v", states[0])
	}
}

func TestInstallFailsWhenStateCannotBePersisted(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "config", "plugins.json")
	manager, err := New(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config"), []byte("blocked"), 0o600); err != nil {
		t.Fatal(err)
	}
	err = manager.Install(Spec{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: "/bin/true"})
	if err == nil || !strings.Contains(err.Error(), "create plugin manager state directory") {
		t.Fatalf("expected persistence error, got %v", err)
	}
}

func TestInstallRejectsRunningPlugin(t *testing.T) {
	manager := newTestManager(t)
	spec := helperSpec(t, "")
	if err := manager.Install(spec); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background(), spec.ID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = manager.Stop(context.Background(), spec.ID)
		waitForSettled(t, manager, spec.ID)
	})
	if err := manager.Install(spec); err == nil || !strings.Contains(err.Error(), "is running") {
		t.Fatalf("expected running plugin error, got %v", err)
	}
}

func TestUninstallLifecycle(t *testing.T) {
	manager := newTestManager(t)
	if err := manager.Uninstall("absent"); err == nil || !strings.Contains(err.Error(), "is not installed") {
		t.Fatalf("expected not installed error, got %v", err)
	}
	spec := helperSpec(t, "")
	if err := manager.Install(spec); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background(), spec.ID); err != nil {
		t.Fatal(err)
	}
	if err := manager.Uninstall(spec.ID); err == nil || !strings.Contains(err.Error(), "stop it first") {
		t.Fatalf("expected running plugin error, got %v", err)
	}
	if err := manager.Stop(context.Background(), spec.ID); err != nil {
		t.Fatal(err)
	}
	waitForStatus(t, manager, spec.ID, "stopped")
	waitForSettled(t, manager, spec.ID)
	if err := manager.Uninstall(spec.ID); err != nil {
		t.Fatal(err)
	}
	if len(manager.List()) != 0 {
		t.Fatalf("plugin was not removed: %#v", manager.List())
	}
}

func TestUninstallRejectsPersistedRunningProcess(t *testing.T) {
	manager := newTestManager(t)
	sleep := startSleepProcess(t)
	spec := Spec{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: "/bin/sleep"}
	if err := manager.Install(spec); err != nil {
		t.Fatal(err)
	}
	waitForProcessMatch(t, sleep.Process.Pid, "/bin/sleep")
	manager.mu.Lock()
	manager.states[spec.ID] = State{Spec: spec, Status: "running", PID: sleep.Process.Pid}
	manager.mu.Unlock()
	if err := manager.Uninstall(spec.ID); err == nil || !strings.Contains(err.Error(), "stop it first") {
		t.Fatalf("expected running plugin error, got %v", err)
	}
}

func TestStartAndStopHelperPlugin(t *testing.T) {
	manager := newTestManager(t)
	spec := helperSpec(t, "")
	if err := manager.Install(spec); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := manager.Start(ctx, spec.ID); err != nil {
		t.Fatal(err)
	}
	running := waitForStatus(t, manager, spec.ID, "running")
	if running.PID <= 0 || running.Endpoint == "" || running.StartedAt.IsZero() {
		t.Fatalf("unexpected running state: %#v", running)
	}
	if running.Manifest == "" {
		t.Fatalf("manifest path was not recorded: %#v", running)
	}
	if _, err := os.Stat(running.Manifest); err != nil {
		t.Fatalf("manifest was not written by the plugin: %v", err)
	}
	if err := manager.Start(ctx, spec.ID); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("expected already running error, got %v", err)
	}
	if err := manager.Stop(ctx, spec.ID); err != nil {
		t.Fatal(err)
	}
	stopped := waitForStatus(t, manager, spec.ID, "stopped")
	waitForSettled(t, manager, spec.ID)
	if stopped.PID != 0 {
		t.Fatalf("stopped plugin kept its pid: %#v", stopped)
	}
	if err := manager.Stop(ctx, spec.ID); err == nil || !strings.Contains(err.Error(), "is not running") {
		t.Fatalf("expected not running error, got %v", err)
	}
}

func TestStartUsesConfiguredEndpoint(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	manager := newTestManager(t)
	spec := helperSpec(t, "")
	spec.Endpoint = endpoint
	if err := manager.Install(spec); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := manager.Start(ctx, spec.ID); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = manager.Stop(ctx, spec.ID)
		waitForSettled(t, manager, spec.ID)
	}()
	if state := waitForStatus(t, manager, spec.ID, "running"); state.Endpoint != endpoint {
		t.Fatalf("configured endpoint was not used: %#v", state)
	}
}

func TestStartErrors(t *testing.T) {
	manager := newTestManager(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := manager.Start(ctx, "absent"); err == nil || !strings.Contains(err.Error(), "is not installed") {
		t.Fatalf("expected not installed error, got %v", err)
	}

	missing := Spec{ID: "missing", Name: "Missing", Version: "1.0.0", Binary: filepath.Join(t.TempDir(), "missing-binary")}
	if err := manager.Install(missing); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(ctx, missing.ID); err == nil || !strings.Contains(err.Error(), "start plugin") {
		t.Fatalf("expected start error, got %v", err)
	}
}

func TestWaitReadyDetectsProcessExit(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "manifest.json")

	done := make(chan error, 1)
	done <- nil
	err := waitReady(context.Background(), "127.0.0.1:1", absent, done)
	if err == nil || !strings.Contains(err.Error(), "process exited before readiness") {
		t.Fatalf("expected early exit error, got %v", err)
	}

	done = make(chan error, 1)
	done <- errors.New("exit status 3")
	err = waitReady(context.Background(), "127.0.0.1:1", absent, done)
	if err == nil || !strings.Contains(err.Error(), "process exited: exit status 3") {
		t.Fatalf("expected process error, got %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	err = waitReady(ctx, "127.0.0.1:1", absent, make(chan error))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline error, got %v", err)
	}
}

func TestWaitReadyAcceptsListeningPlugin(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan struct{}, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			_ = conn.Close()
		}
		accepted <- struct{}{}
	}()
	manifest := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(manifest, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := waitReady(ctx, listener.Addr().String(), manifest, make(chan error)); err != nil {
		t.Fatal(err)
	}
	<-accepted
}

func TestWaitProcessRecordsOutcome(t *testing.T) {
	cases := []struct {
		name       string
		script     string
		wantStatus string
		wantError  bool
	}{
		{name: "failure", script: "exit 3", wantStatus: "failed", wantError: true},
		{name: "clean exit", script: "exit 0", wantStatus: "stopped"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manager := newTestManager(t)
			spec := Spec{ID: "helper", Name: "Helper", Version: "1.0.0", Binary: "/bin/sh"}
			if err := manager.Install(spec); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("/bin/sh", "-c", tc.script)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			handle := &processHandle{cmd: cmd, done: make(chan error, 1)}
			manager.mu.Lock()
			manager.processes[spec.ID] = handle
			manager.mu.Unlock()
			manager.waitProcess(spec.ID, handle)
			if err := <-handle.done; (err != nil) != tc.wantError {
				t.Fatalf("unexpected process error: %v", err)
			}
			state := manager.List()[0]
			if state.Status != tc.wantStatus || state.PID != 0 {
				t.Fatalf("unexpected state: %#v", state)
			}
			if tc.wantError && state.LastError == "" {
				t.Fatalf("failure was not recorded: %#v", state)
			}
			if !tc.wantError && state.LastError != "" {
				t.Fatalf("clean exit kept an error: %#v", state)
			}
		})
	}
}

func TestStartHonorsContextDeadline(t *testing.T) {
	manager := newTestManager(t)
	spec := helperSpec(t, "sleep")
	spec.ID = "slow"
	if err := manager.Install(spec); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	err := manager.Start(ctx, spec.ID)
	if err == nil || !strings.Contains(err.Error(), "did not become ready") {
		t.Fatalf("expected readiness timeout, got %v", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline error, got %v", err)
	}
	waitForSettled(t, manager, spec.ID)
}

func TestStartRejectsPersistedRunningProcess(t *testing.T) {
	manager := newTestManager(t)
	sleep := startSleepProcess(t)
	spec := Spec{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: "/bin/sleep"}
	if err := manager.Install(spec); err != nil {
		t.Fatal(err)
	}
	waitForProcessMatch(t, sleep.Process.Pid, "/bin/sleep")
	manager.mu.Lock()
	manager.states[spec.ID] = State{Spec: spec, Status: "running", PID: sleep.Process.Pid}
	manager.mu.Unlock()
	if err := manager.Start(context.Background(), spec.ID); err == nil || !strings.Contains(err.Error(), "already running with pid") {
		t.Fatalf("expected already running error, got %v", err)
	}
}

func TestStopSignalsPersistedProcess(t *testing.T) {
	manager := newTestManager(t)
	sleep := startSleepProcess(t)
	spec := Spec{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: "/bin/sleep"}
	if err := manager.Install(spec); err != nil {
		t.Fatal(err)
	}
	waitForProcessMatch(t, sleep.Process.Pid, "/bin/sleep")
	manager.mu.Lock()
	manager.states[spec.ID] = State{Spec: spec, Status: "running", PID: sleep.Process.Pid}
	manager.mu.Unlock()

	result := make(chan error, 1)
	go func() { result <- manager.Stop(context.Background(), spec.ID) }()
	_ = sleep.Wait()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	state := waitForStatus(t, manager, spec.ID, "stopped")
	if state.PID != 0 || state.Endpoint != "" {
		t.Fatalf("state was not cleared: %#v", state)
	}
}

func TestStopClearsStaleProcess(t *testing.T) {
	manager := newTestManager(t)
	finished := startSleepProcess(t)
	if err := finished.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = finished.Wait()
	spec := Spec{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: "/bin/sleep"}
	if err := manager.Install(spec); err != nil {
		t.Fatal(err)
	}
	manager.mu.Lock()
	manager.states[spec.ID] = State{Spec: spec, Status: "running", PID: finished.Process.Pid, Endpoint: "127.0.0.1:9"}
	manager.mu.Unlock()

	err := manager.Stop(context.Background(), spec.ID)
	if err == nil || !strings.Contains(err.Error(), "is not running") {
		t.Fatalf("expected not running error, got %v", err)
	}
	for _, state := range manager.List() {
		if state.Spec.ID == spec.ID && (state.PID != 0 || state.Status != "stopped") {
			t.Fatalf("stale state was not cleared: %#v", state)
		}
	}
}

func TestDoctorReportsPluginHealth(t *testing.T) {
	manager := newTestManager(t)
	if _, err := manager.Doctor(context.Background(), "absent"); err == nil || !strings.Contains(err.Error(), "is not installed") {
		t.Fatalf("expected not installed error, got %v", err)
	}

	installed := Spec{ID: "demo", Name: "Demo", Version: "1.0.0", Binary: "/bin/true"}
	if err := manager.Install(installed); err != nil {
		t.Fatal(err)
	}
	diagnostic, err := manager.Doctor(context.Background(), installed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !diagnostic.Installed || !diagnostic.BinaryExists || diagnostic.Reachable || diagnostic.Error != "" {
		t.Fatalf("unexpected diagnostic for stopped plugin: %#v", diagnostic)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	endpoint := listener.Addr().String()
	manifest := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(manifest, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	manager.mu.Lock()
	state := manager.states[installed.ID]
	state.Status = "running"
	state.Endpoint = endpoint
	state.Manifest = manifest
	manager.states[installed.ID] = state
	manager.mu.Unlock()
	diagnostic, err = manager.Doctor(context.Background(), installed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !diagnostic.Reachable || !diagnostic.ManifestExists || diagnostic.Error != "" {
		t.Fatalf("unexpected diagnostic for reachable plugin: %#v", diagnostic)
	}

	closedListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedEndpoint := closedListener.Addr().String()
	if err := closedListener.Close(); err != nil {
		t.Fatal(err)
	}
	manager.mu.Lock()
	state = manager.states[installed.ID]
	state.Endpoint = closedEndpoint
	manager.states[installed.ID] = state
	manager.mu.Unlock()
	diagnostic, err = manager.Doctor(context.Background(), installed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if diagnostic.Reachable || !strings.Contains(diagnostic.Error, "not reachable") {
		t.Fatalf("unexpected diagnostic for unreachable plugin: %#v", diagnostic)
	}

	missingBinary := Spec{ID: "gone", Name: "Gone", Version: "1.0.0", Binary: filepath.Join(t.TempDir(), "plugin")}
	if err := os.WriteFile(missingBinary.Binary, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := manager.Install(missingBinary); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(missingBinary.Binary); err != nil {
		t.Fatal(err)
	}
	diagnostic, err = manager.Doctor(context.Background(), missingBinary.ID)
	if err != nil {
		t.Fatal(err)
	}
	if diagnostic.BinaryExists || !strings.Contains(diagnostic.Error, "binary does not exist") {
		t.Fatalf("unexpected diagnostic for missing binary: %#v", diagnostic)
	}
}

func TestReserveEndpoint(t *testing.T) {
	endpoint, err := reserveEndpoint()
	if err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	if host != "127.0.0.1" || port == "" {
		t.Fatalf("unexpected endpoint: %s", endpoint)
	}
}

func TestProcessHelpers(t *testing.T) {
	if processAlive(0) || processAlive(-1) {
		t.Fatal("non-positive pids are not alive")
	}
	if !processAlive(os.Getpid()) {
		t.Fatal("current process should be alive")
	}
	if processMatches(0, "/bin/true") {
		t.Fatal("zero pid must not match")
	}
	if processMatches(os.Getpid(), filepath.Join(t.TempDir(), "absent")) {
		t.Fatal("unresolvable binary must not match")
	}
	if processMatches(os.Getpid(), "/bin/sleep") {
		t.Fatal("different binary must not match")
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !processMatches(os.Getpid(), executable) {
		t.Fatalf("current binary should match %s", executable)
	}
}

func TestDiscoverRejectsInvalidDescriptors(t *testing.T) {
	if _, err := Discover(filepath.Join(t.TempDir(), "absent")); err == nil || !strings.Contains(err.Error(), "read plugin directory") {
		t.Fatalf("expected read error, got %v", err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "broken.plugin.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Discover(dir); err == nil || !strings.Contains(err.Error(), "decode plugin descriptor") {
		t.Fatalf("expected decode error, got %v", err)
	}

	invalidDir := t.TempDir()
	descriptor := []byte(`{"name":"Demo","version":"1.0.0","binary":"bin/demo"}`)
	if err := os.WriteFile(filepath.Join(invalidDir, "invalid.plugin.json"), descriptor, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Discover(invalidDir); err == nil || !strings.Contains(err.Error(), "plugin id is required") {
		t.Fatalf("expected validation error, got %v", err)
	}
}

func TestDiscoverSkipsIrrelevantEntries(t *testing.T) {
	dir := t.TempDir()
	absolute := Spec{ID: "absolute", Name: "Absolute", Version: "1.0.0", Binary: "/bin/true"}
	data, err := json.Marshal(absolute)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "absolute.plugin.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("ignored"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "nested.plugin.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "templates"), 0o700); err != nil {
		t.Fatal(err)
	}
	specs, err := Discover(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(specs) != 1 || specs[0].ID != "absolute" || specs[0].Binary != "/bin/true" {
		t.Fatalf("unexpected discovery result: %#v", specs)
	}
}

func TestListIsSortedByID(t *testing.T) {
	manager := newTestManager(t)
	var wg sync.WaitGroup
	for _, id := range []string{"charlie", "alpha", "bravo"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			if err := manager.Install(Spec{ID: id, Name: id, Version: "1.0.0", Binary: "/bin/true"}); err != nil {
				t.Errorf("install %s: %v", id, err)
			}
		}(id)
	}
	wg.Wait()
	states := manager.List()
	if len(states) != 3 {
		t.Fatalf("unexpected plugin count: %#v", states)
	}
	for i := 1; i < len(states); i++ {
		if states[i-1].Spec.ID >= states[i].Spec.ID {
			t.Fatalf("plugins are not sorted: %#v", states)
		}
	}
}
