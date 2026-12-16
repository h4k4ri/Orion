package natsx

import (
	"bytes"
	"net"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

func startNATS(t *testing.T, extra ...string) string {
	t.Helper()

	binary, err := exec.LookPath("nats-server")
	if err != nil {
		t.Skip("nats-server binary not available")
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("release port: %v", err)
	}

	args := []string{"-a", "127.0.0.1", "-p", strconv.Itoa(port), "-js", "-sd", t.TempDir()}
	args = append(args, extra...)
	cmd := exec.Command(binary, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start nats-server: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		conn, dialErr := net.DialTimeout("tcp", address, 100*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			return "nats://" + address
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("nats-server did not become ready: %s", stderr.String())
	return ""
}

func newTestClient(t *testing.T, url string, opts ...ClientOption) *Client {
	t.Helper()

	client, err := New(url, opts...)
	if err != nil {
		t.Fatalf("New(%q): %v", url, err)
	}
	t.Cleanup(client.Close)
	return client
}
