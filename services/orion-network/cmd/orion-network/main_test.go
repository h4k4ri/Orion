package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/horizon/orion/libs/go/kit/natsx"
	"github.com/horizon/orion/libs/go/kit/natsx/idempotency"
	networkkit "github.com/horizon/orion/libs/go/kit/network"
	pgstore "github.com/horizon/orion/services/orion-network/internal/adapters/postgres"
	"github.com/horizon/orion/services/orion-network/internal/application"
	"github.com/horizon/orion/services/orion-network/internal/ports"
)

type commandDriver struct {
	up bool
}

func (d commandDriver) CreateLogicalSwitch(networkkit.Network) error { return nil }
func (d commandDriver) DeleteLogicalSwitch(networkkit.Network) error { return nil }
func (d commandDriver) CreateSubnet(networkkit.Network, networkkit.Subnet) (string, error) {
	return "dhcp-1", nil
}
func (d commandDriver) CreateLogicalSwitchPort(networkkit.Network, networkkit.Subnet, networkkit.Port) error {
	return nil
}
func (d commandDriver) DeleteLogicalSwitchPort(string) error { return nil }
func (d commandDriver) GetLogicalSwitchPortUp(string) (bool, error) {
	return d.up, nil
}

type errorListStore struct {
	ports.NetworkStore
}

func (errorListStore) ListPorts(context.Context) ([]networkkit.Port, error) {
	return nil, errors.New("list ports failed")
}

type captureLogger struct {
	info chan string
	errs chan string
}

func newCaptureLogger() *captureLogger {
	return &captureLogger{info: make(chan string, 16), errs: make(chan string, 16)}
}

func (l *captureLogger) Info(message string, _ ...any) {
	select {
	case l.info <- message:
	default:
	}
}

func (l *captureLogger) Error(message string, _ ...any) {
	select {
	case l.errs <- message:
	default:
	}
}

func TestStartReconcileLoopDisabled(t *testing.T) {
	store := newMemoryNetworkStore()
	service := application.NewService(store, commandDriver{}, nil)
	startReconcileLoop(newCaptureLogger(), service, 0)
}

func TestStartReconcileLoopAppliesChanges(t *testing.T) {
	ctx := context.Background()
	store := newMemoryNetworkStore()
	if err := store.SavePort(ctx, networkkit.Port{ID: "port_1", ProjectID: "p1", Status: "down"}); err != nil {
		t.Fatalf("seed port: %v", err)
	}
	service := application.NewService(store, commandDriver{up: true}, nil)
	logger := newCaptureLogger()

	startReconcileLoop(logger, service, 5*time.Millisecond)

	select {
	case message := <-logger.info:
		if message != "network reconcile applied" {
			t.Fatalf("unexpected log message: %q", message)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("reconcile loop did not report changes")
	}
}

func TestStartReconcileLoopReportsErrors(t *testing.T) {
	service := application.NewService(errorListStore{NetworkStore: newMemoryNetworkStore()}, commandDriver{}, nil)
	logger := newCaptureLogger()

	startReconcileLoop(logger, service, 5*time.Millisecond)

	select {
	case message := <-logger.errs:
		if message != "network reconcile failed" {
			t.Fatalf("unexpected log message: %q", message)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("reconcile loop did not report the error")
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate free port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("release free port: %v", err)
	}
	return port
}

func waitForTCP(t *testing.T, address string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", address, 250*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", address)
}

func waitForHealth(t *testing.T, url string) {
	t.Helper()
	client := &http.Client{Timeout: 500 * time.Millisecond}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", url)
}

func TestMainWiresService(t *testing.T) {
	dsn := os.Getenv("ORION_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ORION_TEST_DATABASE_URL is not set")
	}
	natsBinary, err := exec.LookPath("nats-server")
	if err != nil {
		t.Skip("nats-server binary is not available")
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test database: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping test database: %v", err)
	}
	if _, err := pgstore.New(ctx, pool); err != nil {
		t.Fatalf("migrate test database: %v", err)
	}
	manager, err := idempotency.NewManagerForSchema(pool, "orion_network")
	if err != nil {
		t.Fatalf("idempotency manager: %v", err)
	}
	if err := manager.InitSchema(ctx); err != nil {
		t.Fatalf("idempotency schema: %v", err)
	}

	natsPort := freePort(t)
	natsAddress := "127.0.0.1:" + strconv.Itoa(natsPort)
	server := exec.Command(natsBinary, "-js", "-a", "127.0.0.1", "-p", strconv.Itoa(natsPort), "-sd", t.TempDir())
	server.Stdout = io.Discard
	server.Stderr = io.Discard
	if err := server.Start(); err != nil {
		t.Fatalf("start nats-server: %v", err)
	}
	t.Cleanup(func() {
		_ = server.Process.Kill()
		_, _ = server.Process.Wait()
	})
	waitForTCP(t, natsAddress)

	natsURL := "nats://" + natsAddress
	client, err := natsx.New(natsURL)
	if err != nil {
		t.Fatalf("connect nats: %v", err)
	}
	if err := client.EnsureDefaultStreams(ctx); err != nil {
		client.Close()
		t.Fatalf("ensure nats streams: %v", err)
	}
	client.Close()

	httpPort := freePort(t)
	httpAddress := "127.0.0.1:" + strconv.Itoa(httpPort)
	t.Setenv("ORION_DB_DSN", dsn)
	t.Setenv("ORION_NATS_URL", natsURL)
	t.Setenv("ORION_NETWORK_LISTEN_ADDR", httpAddress)
	t.Setenv("ORION_NETWORK_RECONCILE_INTERVAL", "0")
	t.Setenv("ORION_NETWORK_OVN_NB_DB", "unix:/tmp/opencode/orion-missing-ovn.sock")

	done := make(chan struct{})
	go func() {
		defer close(done)
		main()
	}()

	baseURL := "http://" + httpAddress
	waitForHealth(t, baseURL+"/healthz")

	resp, err := http.Get(baseURL + "/readyz")
	if err != nil {
		t.Fatalf("ready endpoint: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected ready status, got %d", resp.StatusCode)
	}

	resp, err = http.Get(baseURL + "/v1/networks/")
	if err != nil {
		t.Fatalf("list networks: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected networks list status, got %d", resp.StatusCode)
	}

	if err := syscall.Kill(syscall.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatalf("send shutdown signal: %v", err)
	}
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatalf("main did not shut down after SIGTERM")
	}
}
