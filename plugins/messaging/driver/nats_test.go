package driver

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"

	"github.com/horizon/orion/plugins/messaging/queue"
)

func startJetStream(t *testing.T) string {
	t.Helper()
	srv, err := server.NewServer(&server.Options{
		Host:      "127.0.0.1",
		Port:      -1,
		JetStream: true,
		StoreDir:  t.TempDir(),
		NoLog:     true,
		NoSigs:    true,
	})
	if err != nil {
		t.Fatalf("start embedded nats server: %v", err)
	}
	go srv.Start()
	if !srv.ReadyForConnections(10 * time.Second) {
		t.Fatal("embedded nats server not ready")
	}
	t.Cleanup(srv.Shutdown)
	return srv.ClientURL()
}

func newTestNATSDriver(t *testing.T) *NATSDriver {
	t.Helper()
	d, err := NewNATSDriver(Config{NATSURL: startJetStream(t)})
	if err != nil {
		t.Fatalf("NewNATSDriver: %v", err)
	}
	driver := d.(*NATSDriver)
	t.Cleanup(func() { _ = driver.Close() })
	return driver
}

func waitFor(t *testing.T, ch <-chan struct{}, message string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatal(message)
	}
}

func TestNewNATSDriverDefaultsAndErrors(t *testing.T) {
	t.Run("connection refused", func(t *testing.T) {
		if _, err := NewNATSDriver(Config{NATSURL: "nats://127.0.0.1:1"}); err == nil {
			t.Fatal("expected connection error")
		} else if !strings.Contains(err.Error(), "failed to connect to NATS") {
			t.Fatalf("unexpected error %v", err)
		}
	})

	t.Run("connects with default url when empty", func(t *testing.T) {
		url := startJetStream(t)
		d, err := NewNATSDriver(Config{NATSURL: url})
		if err != nil {
			t.Fatalf("NewNATSDriver: %v", err)
		}
		defer func() { _ = d.Close() }()
		natsDriver := d.(*NATSDriver)
		if natsDriver.conn == nil || natsDriver.js == nil {
			t.Fatal("driver not initialised")
		}
		if natsDriver.conn.ConnectedUrl() != url {
			t.Fatalf("connected to %q, want %q", natsDriver.conn.ConnectedUrl(), url)
		}
	})
}

func TestNATSPublishSubscribe(t *testing.T) {
	d := newTestNATSDriver(t)
	ctx := context.Background()

	if err := d.CreateQueue(ctx, &queue.Queue{Name: "orders", Kind: queue.QueueKindQueue}); err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	received := make(chan *queue.Message, 4)
	if err := d.Subscribe(ctx, "sub-1", "orders", "", func(msg *queue.Message) error {
		received <- msg
		return nil
	}); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	if err := d.Publish(ctx, "orders", &queue.Message{
		ID:      "msg-1",
		Subject: "orders",
		Data:    []byte("created"),
		Headers: map[string]string{"trace": "abc"},
	}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	var msg *queue.Message
	select {
	case msg = <-received:
	case <-time.After(10 * time.Second):
		t.Fatal("message was not delivered")
	}
	if msg.ID != "msg-1" {
		t.Fatalf("unexpected message id %q", msg.ID)
	}
	if msg.Subject != "orders" || string(msg.Data) != "created" {
		t.Fatalf("unexpected message payload %+v", msg)
	}
	if msg.Headers["trace"] != "abc" {
		t.Fatalf("headers lost: %v", msg.Headers)
	}
	if msg.Timestamp.IsZero() {
		t.Fatal("timestamp not set")
	}

	if err := d.Publish(ctx, "orders", &queue.Message{ID: "msg-2"}); err != nil {
		t.Fatalf("Publish nil data: %v", err)
	}

	info, err := d.GetQueue(ctx, "orders")
	if err != nil {
		t.Fatalf("GetQueue: %v", err)
	}
	if info.Name != "orders" || !info.Durable {
		t.Fatalf("unexpected queue info %+v", info)
	}
	if info.Messages != 2 {
		t.Fatalf("expected 2 stored messages, got %d", info.Messages)
	}
	if info.BytesUsed == 0 {
		t.Fatal("expected non-zero bytes used")
	}
}

func TestNATSSubscribeRedeliversOnHandlerError(t *testing.T) {
	d := newTestNATSDriver(t)
	ctx := context.Background()

	if err := d.CreateQueue(ctx, &queue.Queue{Name: "retries", Kind: queue.QueueKindQueue}); err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	attempts := make(chan struct{}, 8)
	if err := d.Subscribe(ctx, "sub-retry", "retries", "", func(msg *queue.Message) error {
		select {
		case attempts <- struct{}{}:
		default:
		}
		return context.Canceled
	}); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	if err := d.Publish(ctx, "retries", &queue.Message{ID: "msg-1", Data: []byte("retry")}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	waitFor(t, attempts, "handler was not called")
	waitFor(t, attempts, "failed message was not redelivered")

	if err := d.Unsubscribe(ctx, "sub-retry"); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}
}

func TestNATSSubscribeValidation(t *testing.T) {
	d := newTestNATSDriver(t)
	ctx := context.Background()

	if err := d.Subscribe(ctx, "", "orders", "", func(*queue.Message) error { return nil }); err == nil {
		t.Fatal("expected error for empty subscription id")
	} else if !strings.Contains(err.Error(), "subscription id is required") {
		t.Fatalf("unexpected error %v", err)
	}

	if err := d.Subscribe(ctx, "sub-missing", "no-stream", "", func(*queue.Message) error { return nil }); err == nil {
		t.Fatal("expected error for missing stream")
	} else if !strings.Contains(err.Error(), "failed to subscribe") {
		t.Fatalf("unexpected error %v", err)
	}
}

func TestNATSUnsubscribe(t *testing.T) {
	d := newTestNATSDriver(t)
	ctx := context.Background()

	if err := d.CreateQueue(ctx, &queue.Queue{Name: "events"}); err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}
	if err := d.Subscribe(ctx, "sub-1", "events", "worker", func(*queue.Message) error { return nil }); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	if err := d.Unsubscribe(ctx, "sub-1"); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}
	if _, ok := d.subs["sub-1"]; ok {
		t.Fatal("subscription still registered")
	}
	if _, ok := d.handlers["sub-1"]; ok {
		t.Fatal("handler still registered")
	}
	if _, ok := d.cancels["sub-1"]; ok {
		t.Fatal("cancel still registered")
	}

	if err := d.Unsubscribe(ctx, "sub-1"); err == nil {
		t.Fatal("expected error for unknown subscription")
	} else if !strings.Contains(err.Error(), "subscription not found") {
		t.Fatalf("unexpected error %v", err)
	}
}

func TestNATSStreamPolicies(t *testing.T) {
	d := newTestNATSDriver(t)
	ctx := context.Background()

	if err := d.CreateQueue(ctx, &queue.Queue{Name: "stream-orders", Kind: queue.QueueKindStream}); err != nil {
		t.Fatalf("CreateQueue stream: %v", err)
	}
	si, err := d.js.StreamInfo("stream-orders")
	if err != nil {
		t.Fatalf("StreamInfo: %v", err)
	}
	if si.Config.Retention != nats.InterestPolicy {
		t.Fatalf("expected interest policy for stream kind, got %v", si.Config.Retention)
	}

	if err := d.CreateQueue(ctx, &queue.Queue{Name: "topic-events", Kind: queue.QueueKindTopic}); err != nil {
		t.Fatalf("CreateQueue topic: %v", err)
	}
	si, err = d.js.StreamInfo("topic-events")
	if err != nil {
		t.Fatalf("StreamInfo: %v", err)
	}
	if si.Config.Retention != nats.LimitsPolicy {
		t.Fatalf("expected limits policy for topic kind, got %v", si.Config.Retention)
	}

	if err := d.CreateQueue(ctx, &queue.Queue{Name: "invalid stream name"}); err == nil {
		t.Fatal("expected error for invalid stream name")
	} else if !strings.Contains(err.Error(), "failed to create stream") {
		t.Fatalf("unexpected error %v", err)
	}
}

func TestNATSListAndDeleteQueues(t *testing.T) {
	d := newTestNATSDriver(t)
	ctx := context.Background()

	for _, name := range []string{"orders", "tasks"} {
		if err := d.CreateQueue(ctx, &queue.Queue{Name: name}); err != nil {
			t.Fatalf("CreateQueue %s: %v", name, err)
		}
	}

	queues, err := d.ListQueues(ctx)
	if err != nil {
		t.Fatalf("ListQueues: %v", err)
	}
	names := make(map[string]bool, len(queues))
	for _, q := range queues {
		names[q.Name] = true
	}
	if !names["orders"] || !names["tasks"] {
		t.Fatalf("missing streams in %v", names)
	}

	if err := d.DeleteQueue(ctx, "orders"); err != nil {
		t.Fatalf("DeleteQueue: %v", err)
	}
	if _, err := d.GetQueue(ctx, "orders"); err == nil {
		t.Fatal("expected error after delete")
	} else if !strings.Contains(err.Error(), "stream not found") {
		t.Fatalf("unexpected error %v", err)
	}
	if err := d.DeleteQueue(ctx, "orders"); err == nil {
		t.Fatal("expected error deleting missing stream")
	}
}

func TestNATSConsumers(t *testing.T) {
	d := newTestNATSDriver(t)
	ctx := context.Background()

	if err := d.CreateQueue(ctx, &queue.Queue{Name: "orders"}); err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	consumer := &queue.Consumer{Name: "worker", QueueName: "orders"}
	if err := d.CreateConsumer(ctx, consumer); err != nil {
		t.Fatalf("CreateConsumer: %v", err)
	}
	if consumer.ID != "worker" {
		t.Fatalf("expected consumer id from name, got %q", consumer.ID)
	}
	if _, err := d.js.ConsumerInfo("orders", "worker"); err != nil {
		t.Fatalf("consumer not created on server: %v", err)
	}

	got, err := d.GetConsumer(ctx, "worker")
	if err != nil {
		t.Fatalf("GetConsumer: %v", err)
	}
	if got.ID != "worker" || got.QueueName != "orders" || got.Name != "worker" {
		t.Fatalf("unexpected consumer %+v", got)
	}

	d.consumerStreams["ghost"] = "orders"
	if _, err := d.GetConsumer(ctx, "ghost"); err == nil {
		t.Fatal("expected error for consumer missing on server")
	} else if !strings.Contains(err.Error(), "consumer not found: ghost") {
		t.Fatalf("unexpected error %v", err)
	}
	delete(d.consumerStreams, "ghost")

	if _, err := d.GetConsumer(ctx, "unknown"); err == nil {
		t.Fatal("expected error for unknown consumer")
	}

	if err := d.DeleteConsumer(ctx, "worker"); err != nil {
		t.Fatalf("DeleteConsumer: %v", err)
	}
	if _, err := d.GetConsumer(ctx, "worker"); err == nil {
		t.Fatal("expected error after delete")
	}
	if err := d.DeleteConsumer(ctx, "worker"); err == nil {
		t.Fatal("expected error deleting unknown consumer")
	}
}

func TestNATSClose(t *testing.T) {
	d := newTestNATSDriver(t)
	ctx := context.Background()

	if err := d.CreateQueue(ctx, &queue.Queue{Name: "orders"}); err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}
	if err := d.Subscribe(ctx, "sub-1", "orders", "", func(*queue.Message) error { return nil }); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	if err := d.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if d.subs != nil || d.handlers != nil || d.cancels != nil {
		t.Fatal("subscription state not cleared")
	}
	if d.conn.IsConnected() {
		t.Fatal("connection still open after Close")
	}
}

func TestNATSHelpers(t *testing.T) {
	if !qDurable(nats.LimitsPolicy) || !qDurable(nats.InterestPolicy) {
		t.Fatal("limits and interest policies must be durable")
	}
	if qDurable(nats.WorkQueuePolicy) {
		t.Fatal("work queue policy must not be durable")
	}

	if parseQueueKind("memory") != nats.MemoryStorage {
		t.Fatal("expected memory storage for memory kind")
	}
	if parseQueueKind("file") != nats.FileStorage {
		t.Fatal("expected file storage by default")
	}
	if parseQueueKind("") != nats.FileStorage {
		t.Fatal("expected file storage for empty kind")
	}

	headers := marshalHeader(nats.Header{"trace": {"abc", "ignored"}, "empty": {}})
	if headers["trace"] != "abc" {
		t.Fatalf("unexpected header value %q", headers["trace"])
	}
	if _, ok := headers["empty"]; ok {
		t.Fatalf("empty header value should be skipped: %v", headers)
	}
	if len(headers) != 1 {
		t.Fatalf("unexpected headers %v", headers)
	}
}
