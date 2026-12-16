package driver

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/segmentio/kafka-go"

	"github.com/horizon/orion/plugins/messaging/queue"
)

const deadBroker = "127.0.0.1:1"

type fakeKafkaConn struct {
	mu            sync.Mutex
	createErr     error
	readErr       error
	deleteErr     error
	controllerErr error
	broker        kafka.Broker
	closed        bool
	createTopics  []kafka.TopicConfig
	readTopics    []string
	deletedTopics []string
	partitions    []kafka.Partition
}

func (f *fakeKafkaConn) CreateTopics(topics ...kafka.TopicConfig) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.createErr != nil {
		return f.createErr
	}
	f.createTopics = append(f.createTopics, topics...)
	return nil
}

func (f *fakeKafkaConn) ReadPartitions(topics ...string) ([]kafka.Partition, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readErr != nil {
		return nil, f.readErr
	}
	f.readTopics = append(f.readTopics, topics...)
	return f.partitions, nil
}

func (f *fakeKafkaConn) DeleteTopics(topics ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deleteErr != nil {
		return f.deleteErr
	}
	f.deletedTopics = append(f.deletedTopics, topics...)
	return nil
}

func (f *fakeKafkaConn) Controller() (kafka.Broker, error) {
	if f.controllerErr != nil {
		return kafka.Broker{}, f.controllerErr
	}
	return f.broker, nil
}

func (f *fakeKafkaConn) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func newTestKafkaDriver(conn kafkaConn) *KafkaDriver {
	return &KafkaDriver{
		brokers:   []string{deadBroker},
		conn:      conn,
		writers:   make(map[string]*kafka.Writer),
		readers:   make(map[string]*kafka.Reader),
		consumers: make(map[string]queue.Consumer),
		cancels:   make(map[string]context.CancelFunc),
	}
}

func TestNewKafkaDriver(t *testing.T) {
	t.Run("requires brokers", func(t *testing.T) {
		if _, err := NewKafkaDriver(Config{}); err == nil {
			t.Fatal("expected error without brokers")
		} else if !strings.Contains(err.Error(), "Kafka brokers required") {
			t.Fatalf("unexpected error %v", err)
		}
	})

	t.Run("reports dial failure", func(t *testing.T) {
		if _, err := NewKafkaDriver(Config{KafkaBrokers: []string{deadBroker}}); err == nil {
			t.Fatal("expected dial error")
		} else if !strings.Contains(err.Error(), "failed to connect to Kafka") {
			t.Fatalf("unexpected error %v", err)
		}
	})
}

func TestKafkaPublish(t *testing.T) {
	d := newTestKafkaDriver(&fakeKafkaConn{})
	err := d.Publish(context.Background(), "orders", &queue.Message{
		ID:      "msg-1",
		Subject: "orders",
		Data:    []byte("created"),
		Headers: map[string]string{"trace": "abc"},
	})
	if err == nil {
		t.Fatal("expected publish error against unreachable broker")
	}
	if !strings.Contains(err.Error(), "failed to publish") {
		t.Fatalf("unexpected error %v", err)
	}
	if d.writers["orders"] == nil {
		t.Fatal("writer not cached for topic")
	}

	if err := d.Publish(context.Background(), "events", &queue.Message{Data: []byte("no id")}); err == nil {
		t.Fatal("expected publish error for message without id")
	}
	if d.writers["events"] == nil {
		t.Fatal("writer not cached for second topic")
	}
}

func TestKafkaSubscribe(t *testing.T) {
	d := newTestKafkaDriver(&fakeKafkaConn{})
	ctx := context.Background()

	if err := d.Subscribe(ctx, "", "orders", "", func(*queue.Message) error { return nil }); err == nil {
		t.Fatal("expected error for empty subscription id")
	} else if !strings.Contains(err.Error(), "subscription id is required") {
		t.Fatalf("unexpected error %v", err)
	}

	if err := d.Subscribe(ctx, "sub-1", "orders", "", func(*queue.Message) error { return nil }); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	if d.readers["sub-1"] == nil {
		t.Fatal("reader not registered")
	}
	if d.cancels["sub-1"] == nil {
		t.Fatal("cancel not registered")
	}

	if err := d.Unsubscribe(ctx, "sub-1"); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}
	if _, ok := d.readers["sub-1"]; ok {
		t.Fatal("reader not removed")
	}
	if _, ok := d.cancels["sub-1"]; ok {
		t.Fatal("cancel not removed")
	}

	if err := d.Unsubscribe(ctx, "sub-1"); err == nil {
		t.Fatal("expected error for unknown reader")
	} else if !strings.Contains(err.Error(), "reader not found") {
		t.Fatalf("unexpected error %v", err)
	}
}

func TestKafkaCreateQueue(t *testing.T) {
	t.Run("creates topic", func(t *testing.T) {
		conn := &fakeKafkaConn{}
		d := newTestKafkaDriver(conn)
		if err := d.CreateQueue(context.Background(), &queue.Queue{Name: "orders"}); err != nil {
			t.Fatalf("CreateQueue: %v", err)
		}
		if len(conn.createTopics) != 1 {
			t.Fatalf("expected one topic, got %v", conn.createTopics)
		}
		topic := conn.createTopics[0]
		if topic.Topic != "orders" || topic.NumPartitions != 3 || topic.ReplicationFactor != 1 {
			t.Fatalf("unexpected topic config %+v", topic)
		}
	})

	t.Run("reports broker failure", func(t *testing.T) {
		d := newTestKafkaDriver(&fakeKafkaConn{createErr: errors.New("not controller")})
		if err := d.CreateQueue(context.Background(), &queue.Queue{Name: "orders"}); err == nil {
			t.Fatal("expected error")
		} else if !strings.Contains(err.Error(), "failed to create topic") {
			t.Fatalf("unexpected error %v", err)
		}
	})
}

func TestKafkaGetQueue(t *testing.T) {
	t.Run("reports partition count", func(t *testing.T) {
		conn := &fakeKafkaConn{partitions: []kafka.Partition{
			{Topic: "orders", ID: 0},
			{Topic: "orders", ID: 1},
		}}
		d := newTestKafkaDriver(conn)
		q, err := d.GetQueue(context.Background(), "orders")
		if err != nil {
			t.Fatalf("GetQueue: %v", err)
		}
		if q.Name != "orders" || q.Kind != queue.QueueKindTopic || q.Consumers != 2 {
			t.Fatalf("unexpected queue %+v", q)
		}
		if len(conn.readTopics) != 1 || conn.readTopics[0] != "orders" {
			t.Fatalf("unexpected read topics %v", conn.readTopics)
		}
	})

	t.Run("reports missing topic", func(t *testing.T) {
		d := newTestKafkaDriver(&fakeKafkaConn{readErr: errors.New("unknown topic")})
		if _, err := d.GetQueue(context.Background(), "missing"); err == nil {
			t.Fatal("expected error")
		} else if !strings.Contains(err.Error(), "topic not found") {
			t.Fatalf("unexpected error %v", err)
		}
	})
}

func TestKafkaDeleteQueue(t *testing.T) {
	t.Run("deletes topic", func(t *testing.T) {
		conn := &fakeKafkaConn{}
		d := newTestKafkaDriver(conn)
		if err := d.DeleteQueue(context.Background(), "orders"); err != nil {
			t.Fatalf("DeleteQueue: %v", err)
		}
		if len(conn.deletedTopics) != 1 || conn.deletedTopics[0] != "orders" {
			t.Fatalf("unexpected deleted topics %v", conn.deletedTopics)
		}
	})

	t.Run("reports broker failure", func(t *testing.T) {
		d := newTestKafkaDriver(&fakeKafkaConn{deleteErr: errors.New("unknown topic")})
		if err := d.DeleteQueue(context.Background(), "orders"); err == nil {
			t.Fatal("expected error")
		} else if !strings.Contains(err.Error(), "failed to delete topic") {
			t.Fatalf("unexpected error %v", err)
		}
	})
}

func TestKafkaListQueues(t *testing.T) {
	t.Run("reports controller failure", func(t *testing.T) {
		d := newTestKafkaDriver(&fakeKafkaConn{controllerErr: errors.New("no controller")})
		if _, err := d.ListQueues(context.Background()); err == nil {
			t.Fatal("expected error")
		} else if !strings.Contains(err.Error(), "failed to get controller") {
			t.Fatalf("unexpected error %v", err)
		}
	})

	t.Run("reports controller dial failure", func(t *testing.T) {
		conn := &fakeKafkaConn{broker: kafka.Broker{Host: "127.0.0.1", Port: 1}}
		d := newTestKafkaDriver(conn)
		if _, err := d.ListQueues(context.Background()); err == nil {
			t.Fatal("expected dial error")
		} else if !strings.Contains(err.Error(), "failed to connect to controller") {
			t.Fatalf("unexpected error %v", err)
		}
	})
}

func TestKafkaConsumers(t *testing.T) {
	d := newTestKafkaDriver(&fakeKafkaConn{})

	if err := d.CreateConsumer(context.Background(), &queue.Consumer{Name: "worker"}); err != nil {
		t.Fatalf("CreateConsumer: %v", err)
	}
	got, err := d.GetConsumer(context.Background(), "worker")
	if err != nil {
		t.Fatalf("GetConsumer: %v", err)
	}
	if got.ID != "worker" || got.Name != "worker" {
		t.Fatalf("unexpected consumer %+v", got)
	}

	byID := &queue.Consumer{ID: "consumer-1"}
	if err := d.CreateConsumer(context.Background(), byID); err != nil {
		t.Fatalf("CreateConsumer: %v", err)
	}
	got, err = d.GetConsumer(context.Background(), "consumer-1")
	if err != nil {
		t.Fatalf("GetConsumer: %v", err)
	}
	if got.Name != "consumer-1" {
		t.Fatalf("expected name from id, got %+v", got)
	}

	if _, err := d.GetConsumer(context.Background(), "missing"); err == nil {
		t.Fatal("expected error for unknown consumer")
	} else if !strings.Contains(err.Error(), "consumer not found") {
		t.Fatalf("unexpected error %v", err)
	}

	if err := d.DeleteConsumer(context.Background(), "worker"); err != nil {
		t.Fatalf("DeleteConsumer: %v", err)
	}
	if err := d.DeleteConsumer(context.Background(), "worker"); err == nil {
		t.Fatal("expected error deleting unknown consumer")
	} else if !strings.Contains(err.Error(), "consumer not found") {
		t.Fatalf("unexpected error %v", err)
	}
}

func TestKafkaClose(t *testing.T) {
	t.Run("closes resources", func(t *testing.T) {
		conn := &fakeKafkaConn{}
		d := newTestKafkaDriver(conn)
		ctx, cancel := context.WithCancel(context.Background())
		d.writers["orders"] = &kafka.Writer{Addr: kafka.TCP(deadBroker), Topic: "orders"}
		d.readers["sub-1"] = kafka.NewReader(kafka.ReaderConfig{Brokers: []string{deadBroker}, Topic: "orders"})
		d.cancels["sub-1"] = cancel

		if err := d.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if !conn.closed {
			t.Fatal("connection not closed")
		}
		select {
		case <-ctx.Done():
		default:
			t.Fatal("subscription context not cancelled")
		}
	})

	t.Run("tolerates nil connection", func(t *testing.T) {
		d := &KafkaDriver{cancels: make(map[string]context.CancelFunc)}
		if err := d.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	})
}
