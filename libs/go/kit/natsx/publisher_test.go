package natsx

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
)

func TestPublisherPublish(t *testing.T) {
	url := startNATS(t)
	client := newTestClient(t, url)
	ctx := context.Background()

	if err := client.EnsureStream(ctx, StreamConfig{Name: "TEST_PUBLISHER", Subjects: []string{"test.publisher.>"}}); err != nil {
		t.Fatalf("EnsureStream: %v", err)
	}

	conn, err := nats.Connect(url)
	if err != nil {
		t.Fatalf("connect subscriber: %v", err)
	}
	t.Cleanup(conn.Close)
	sub, err := conn.SubscribeSync("test.publisher.msg")
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if err := conn.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	publisher := NewPublisher(client)
	if err := publisher.Publish(ctx, "test.publisher.msg", []byte("body"), WithMsgID("pub-1"), WithTimeout(2*time.Second)); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	msg, err := sub.NextMsg(5 * time.Second)
	if err != nil {
		t.Fatalf("receive message: %v", err)
	}
	if string(msg.Data) != "body" {
		t.Fatalf("payload = %q", msg.Data)
	}

	if err := publisher.Publish(ctx, "test.publisher.msg", []byte("body"), WithMsgID("pub-1"), WithTimeout(0)); err != nil {
		t.Fatalf("Publish without timeout: %v", err)
	}

	stream, err := client.JS().Stream(ctx, "TEST_PUBLISHER")
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	info, err := stream.Info(ctx)
	if err != nil {
		t.Fatalf("stream info: %v", err)
	}
	if info.State.Msgs != 1 {
		t.Fatalf("messages = %d, want 1 after deduplication", info.State.Msgs)
	}
}

func TestPublisherPublishWithHeaders(t *testing.T) {
	url := startNATS(t)
	client := newTestClient(t, url)
	ctx := context.Background()

	if err := client.EnsureStream(ctx, StreamConfig{Name: "TEST_HEADERS", Subjects: []string{"test.headers.>"}}); err != nil {
		t.Fatalf("EnsureStream: %v", err)
	}

	conn, err := nats.Connect(url)
	if err != nil {
		t.Fatalf("connect subscriber: %v", err)
	}
	t.Cleanup(conn.Close)
	sub, err := conn.SubscribeSync("test.headers.msg")
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if err := conn.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	publisher := NewPublisher(client)
	headers := nats.Header{"X-Origin": []string{"test"}}
	if err := publisher.PublishWithHeaders(ctx, "test.headers.msg", []byte("body"), headers, WithMsgID("header-1"), WithTimeout(0)); err != nil {
		t.Fatalf("PublishWithHeaders: %v", err)
	}

	msg, err := sub.NextMsg(5 * time.Second)
	if err != nil {
		t.Fatalf("receive message: %v", err)
	}
	if got := msg.Header.Get("X-Origin"); got != "test" {
		t.Fatalf("X-Origin = %q", got)
	}
	if string(msg.Data) != "body" {
		t.Fatalf("payload = %q", msg.Data)
	}
}

func TestPublisherErrors(t *testing.T) {
	client := newTestClient(t, startNATS(t))
	publisher := NewPublisher(client)
	ctx := context.Background()

	err := publisher.Publish(ctx, "test.no.stream", []byte("orphan"))
	if err == nil {
		t.Fatal("expected error publishing without a matching stream")
	}
	if !strings.Contains(err.Error(), "jetstream publish") {
		t.Fatalf("error = %v, want jetstream publish context", err)
	}

	err = publisher.PublishWithHeaders(ctx, "test.no.stream", []byte("orphan"), nil)
	if err == nil {
		t.Fatal("expected error publishing with headers without a matching stream")
	}
	if !strings.Contains(err.Error(), "jetstream publish with headers") {
		t.Fatalf("error = %v, want jetstream publish with headers context", err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := publisher.Publish(cancelled, "test.no.stream", []byte("late")); err == nil {
		t.Fatal("expected error publishing with cancelled context")
	}
	if err := publisher.PublishWithHeaders(cancelled, "test.no.stream", []byte("late"), nil); err == nil {
		t.Fatal("expected error publishing with headers with cancelled context")
	}
}
