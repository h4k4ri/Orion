package natsx

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestNewConnects(t *testing.T) {
	client := newTestClient(t, startNATS(t), WithRetry(0, 100*time.Millisecond))

	if client.Conn() == nil || !client.Conn().IsConnected() {
		t.Fatal("connection is not established")
	}
	if client.JS() == nil {
		t.Fatal("jetstream context is nil")
	}

	client.Close()
	client.Close()
}

func TestNewPropagatesInvalidURL(t *testing.T) {
	_, err := New("nats://[::1")
	if err == nil {
		t.Fatal("expected error for malformed URL")
	}
	if !strings.Contains(err.Error(), "nats connect") {
		t.Fatalf("error = %v, want nats connect context", err)
	}
}

func TestNewWithAuth(t *testing.T) {
	url := startNATS(t, "--user", "orion", "--pass", "s3cret")
	client := newTestClient(t, url, WithAuth("orion", "s3cret"))

	if !client.Conn().IsConnected() {
		t.Fatal("authenticated connection is not established")
	}
}

func TestClientPublish(t *testing.T) {
	url := startNATS(t)
	client := newTestClient(t, url)
	ctx := context.Background()

	if err := client.EnsureStream(ctx, StreamConfig{Name: "TEST_PUBLISH", Subjects: []string{"test.publish.>"}}); err != nil {
		t.Fatalf("EnsureStream: %v", err)
	}
	if err := client.Publish(ctx, "test.publish.a", []byte("hello"), "publish-1"); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	stream, err := client.JS().Stream(ctx, "TEST_PUBLISH")
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	info, err := stream.Info(ctx)
	if err != nil {
		t.Fatalf("stream info: %v", err)
	}
	if info.State.Msgs != 1 {
		t.Fatalf("messages = %d, want 1", info.State.Msgs)
	}
	raw, err := stream.GetLastMsgForSubject(ctx, "test.publish.a")
	if err != nil {
		t.Fatalf("get last message: %v", err)
	}
	if string(raw.Data) != "hello" {
		t.Fatalf("payload = %q", raw.Data)
	}

	if err := client.Publish(ctx, "test.publish.a", []byte("hello"), "publish-1"); err != nil {
		t.Fatalf("duplicate Publish: %v", err)
	}
	info, err = stream.Info(ctx)
	if err != nil {
		t.Fatalf("stream info after duplicate: %v", err)
	}
	if info.State.Msgs != 1 {
		t.Fatalf("messages after duplicate = %d, want 1", info.State.Msgs)
	}

	if err := client.Publish(ctx, "test.unknown.subject", []byte("orphan"), "publish-2"); err == nil {
		t.Fatal("expected error publishing without a matching stream")
	} else if !strings.Contains(err.Error(), "jetstream publish") {
		t.Fatalf("error = %v, want jetstream publish context", err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := client.Publish(cancelled, "test.publish.b", []byte("late"), "publish-3"); err == nil {
		t.Fatal("expected error publishing with cancelled context")
	}
}
