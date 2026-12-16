package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerateConfigRendersListeners(t *testing.T) {
	setupLoadBalancer(t)
	listeners["public"] = Listener{
		Name: "public", Address: "0.0.0.0", Port: 80, Mode: "http", Algorithm: "roundrobin",
		TLS: true, TLSCertificate: "/etc/orion/public.pem", RateLimitRPS: 100,
		Members: []Member{{Name: "api", IP: "10.0.0.10", Port: 8080, Weight: 2, HealthCheck: true}},
		L7Rules: []L7Rule{
			{Name: "api", Path: "/api", Host: "api.example.com", BackendName: "public-l7-api"},
			{Name: "admin", Path: "/admin", BackendMember: "api", BackendName: "public-l7-admin"},
			{Name: "ghost", Path: "/ghost", BackendMember: "absent", BackendName: "public-l7-ghost"},
		},
	}
	listeners["plain"] = Listener{
		Name: "plain", Address: "127.0.0.1", Port: 8443, Mode: "tcp", Algorithm: "leastconn",
		L7Rules: []L7Rule{{Name: "tcp", Path: "/tcp", BackendName: "plain-l7-tcp"}},
	}
	listeners["unbound"] = Listener{Name: "unbound", Mode: "http", Algorithm: "roundrobin"}

	config, err := generateConfig()
	if err != nil {
		t.Fatalf("generate config: %v", err)
	}
	for _, want := range []string{
		"maxconn 4096",
		"mode http",
		"timeout connect 5000ms",
		"timeout client 30000ms",
		"timeout server 30000ms",
		"frontend public",
		"bind 0.0.0.0:80",
		"ssl crt /etc/orion/public.pem",
		"stick-table type ip size 100k expire 10m store http_req_rate(10s)",
		"http-request deny deny_status 429 if { sc0_http_req_rate(0) gt 100 }",
		"acl api path_beg /api",
		"acl api_host hdr(host) -i api.example.com",
		"use_backend public-l7-api if api api_host",
		"use_backend public-l7-admin if admin",
		"default_backend public-default",
		"backend public-default",
		"server api 10.0.0.10:8080 weight 2 check",
		"backend public-l7-api",
		"backend public-l7-ghost",
		"frontend plain",
		"bind 127.0.0.1:8443",
		"use_backend plain-l7-tcp if tcp",
		"backend plain-default",
	} {
		if !strings.Contains(config, want) {
			t.Fatalf("config missing %q:\n%s", want, config)
		}
	}
	if strings.Contains(config, "frontend unbound") {
		t.Fatalf("listeners without a port must not be rendered:\n%s", config)
	}
	adminStart := strings.Index(config, "\nbackend public-l7-admin")
	ghostStart := strings.Index(config, "\nbackend public-l7-ghost")
	if adminStart < 0 || ghostStart < adminStart {
		t.Fatalf("backend sections missing:\n%s", config)
	}
	if !strings.Contains(config[adminStart:ghostStart], "server api 10.0.0.10:8080") {
		t.Fatalf("backend member rule must only route to its member:\n%s", config)
	}
}

func TestReloadHAProxySuccess(t *testing.T) {
	statePath, configPath, logPath := setupLoadBalancer(t)
	listeners["web"] = Listener{Name: "web", Address: "0.0.0.0", Port: 80, Mode: "http", Algorithm: "roundrobin"}

	if err := reloadHAProxy(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if !strings.Contains(readFileString(t, configPath), "frontend web") {
		t.Fatal("config file not written")
	}
	if !strings.Contains(readFileString(t, statePath), `"web"`) {
		t.Fatal("state file not written")
	}
	log := readFileString(t, logPath)
	if !strings.Contains(log, "-c") {
		t.Fatalf("config check not executed:\n%s", log)
	}
	if !strings.Contains(log, "systemctl reload haproxy") {
		t.Fatalf("haproxy reload not triggered:\n%s", log)
	}
}

func TestReloadHAProxyErrors(t *testing.T) {
	t.Run("persist failure", func(t *testing.T) {
		setupLoadBalancer(t)
		file := filepath.Join(t.TempDir(), "state-file")
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatalf("write file: %v", err)
		}
		stateFile = filepath.Join(file, "state.json")
		if err := reloadHAProxy(); err == nil || !strings.Contains(err.Error(), "persist load-balancer state") {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	t.Run("config write failure", func(t *testing.T) {
		setupLoadBalancer(t)
		file := filepath.Join(t.TempDir(), "config-file")
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatalf("write file: %v", err)
		}
		configFile = filepath.Join(file, "haproxy.cfg")
		if err := reloadHAProxy(); err == nil || !strings.Contains(err.Error(), "failed to write config") {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	t.Run("config check failure", func(t *testing.T) {
		setupLoadBalancer(t)
		t.Setenv("FAKE_HAPROXY_FAIL", "1")
		if err := reloadHAProxy(); err == nil || !strings.Contains(err.Error(), "config check failed") {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestLoadListenersPaths(t *testing.T) {
	t.Run("no state file configured", func(t *testing.T) {
		setupLoadBalancer(t)
		stateFile = ""
		if err := loadListeners(); err != nil {
			t.Fatalf("load: %v", err)
		}
	})
	t.Run("missing state file", func(t *testing.T) {
		setupLoadBalancer(t)
		stateFile = filepath.Join(t.TempDir(), "absent.json")
		if err := loadListeners(); err != nil {
			t.Fatalf("load: %v", err)
		}
	})
	t.Run("invalid state", func(t *testing.T) {
		setupLoadBalancer(t)
		stateFile = filepath.Join(t.TempDir(), "state.json")
		if err := os.WriteFile(stateFile, []byte("not-json"), 0o600); err != nil {
			t.Fatalf("write state: %v", err)
		}
		if err := loadListeners(); err == nil || !strings.Contains(err.Error(), "decode listener state") {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	t.Run("state path is a directory", func(t *testing.T) {
		setupLoadBalancer(t)
		stateFile = t.TempDir()
		if err := loadListeners(); err == nil {
			t.Fatal("expected read error")
		}
	})
	t.Run("restores listeners", func(t *testing.T) {
		setupLoadBalancer(t)
		stateFile = filepath.Join(t.TempDir(), "state.json")
		payload := `{"web":{"Name":"web","Address":"0.0.0.0","Port":80,"Mode":"http","Algorithm":"roundrobin","Members":[{"Name":"api","IP":"10.0.0.1","Port":8080}],"TLS":true,"L7Rules":[{"Name":"api","Path":"/api"}]},"api":{"Name":"api","Members":[]}}`
		if err := os.WriteFile(stateFile, []byte(payload), 0o600); err != nil {
			t.Fatalf("write state: %v", err)
		}
		if err := loadListeners(); err != nil {
			t.Fatalf("load: %v", err)
		}
		web, ok := listeners["web"]
		if !ok || web.Port != 80 || !web.TLS || len(web.Members) != 1 || len(web.L7Rules) != 1 {
			t.Fatalf("listener not restored: %#v", web)
		}
		if _, ok := listeners["api"]; !ok {
			t.Fatal("second listener not restored")
		}
	})
}

func TestPersistListenersPaths(t *testing.T) {
	t.Run("without state file", func(t *testing.T) {
		setupLoadBalancer(t)
		stateFile = ""
		if err := persistListeners(); err != nil {
			t.Fatalf("persist: %v", err)
		}
	})
	t.Run("writes atomically", func(t *testing.T) {
		statePath, _, _ := setupLoadBalancer(t)
		stateFile = filepath.Join(filepath.Dir(statePath), "nested", "state.json")
		listeners["web"] = Listener{Name: "web", Members: []Member{{Name: "api"}}, L7Rules: []L7Rule{{Name: "api"}}}
		if err := persistListeners(); err != nil {
			t.Fatalf("persist: %v", err)
		}
		info, err := os.Stat(stateFile)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if info.Mode().Perm() != 0o640 {
			t.Fatalf("unexpected file mode: %v", info.Mode().Perm())
		}
		if !strings.Contains(readFileString(t, stateFile), `"web"`) {
			t.Fatal("listener not persisted")
		}
		entries, err := os.ReadDir(filepath.Dir(stateFile))
		if err != nil {
			t.Fatalf("read dir: %v", err)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".orion-lb-state-") {
				t.Fatalf("temporary state file left behind: %s", entry.Name())
			}
		}
	})
	t.Run("state directory failure", func(t *testing.T) {
		setupLoadBalancer(t)
		file := filepath.Join(t.TempDir(), "state-file")
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatalf("write file: %v", err)
		}
		stateFile = filepath.Join(file, "state.json")
		if err := persistListeners(); err == nil {
			t.Fatal("expected persist error")
		}
	})
}
