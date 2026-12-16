package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func freeAddr(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}
	return addr
}

func TestRunFailsOnKernelInit(t *testing.T) {
	t.Setenv("ORION_DB_DSN", "://not-a-dsn")
	t.Setenv("ORION_CONTRACTS_DIR", t.TempDir())
	t.Setenv("ORION_API_LISTEN_ADDR", freeAddr(t))

	if err := run(context.Background(), testLogger()); err == nil {
		t.Fatal("got nil error for an invalid database DSN")
	}
}

func TestRunServesHealthAndShutsDown(t *testing.T) {
	addr := freeAddr(t)
	t.Setenv("ORION_DB_DSN", "")
	t.Setenv("ORION_CONTRACTS_DIR", t.TempDir())
	t.Setenv("ORION_API_LISTEN_ADDR", addr)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, testLogger()) }()

	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(10 * time.Second)
	healthy := false
	for time.Now().Before(deadline) {
		resp, err := client.Get("http://" + addr + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				healthy = true
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !healthy {
		cancel()
		<-done
		t.Fatal("run never served /healthz")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run returned %v after shutdown", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not return after context cancellation")
	}

	if resp, err := client.Get("http://" + addr + "/healthz"); err == nil {
		_ = resp.Body.Close()
		t.Fatal("server still accepting connections after shutdown")
	}
}

func TestMainReturnsWhenRunFails(t *testing.T) {
	t.Setenv("ORION_DB_DSN", "://not-a-dsn")
	t.Setenv("ORION_CONTRACTS_DIR", t.TempDir())
	t.Setenv("ORION_API_LISTEN_ADDR", freeAddr(t))

	main()
}
