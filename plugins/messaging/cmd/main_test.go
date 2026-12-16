package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/horizon/orion/plugins/messaging/driver"
	"github.com/horizon/orion/plugins/messaging/queue"
	"github.com/horizon/orion/sdk/go/plugin"
)

type fakeDriver struct {
	publishErr        error
	subscribeErr      error
	unsubscribeErr    error
	createQueueErr    error
	getQueueErr       error
	deleteQueueErr    error
	listQueuesErr     error
	createConsumerErr error
	getConsumerErr    error
	deleteConsumerErr error

	publishedSubjects  []string
	publishedMessages  []*queue.Message
	subscribedID       string
	subscribedSubject  string
	subscribedConsumer string
	subscribedHandler  queue.MessageHandler
	unsubscribedIDs    []string
	queues             map[string]*queue.Queue
	consumers          map[string]*queue.Consumer
	listedQueues       []*queue.Queue
}

var _ driver.Driver = (*fakeDriver)(nil)

func newFakeDriver() *fakeDriver {
	return &fakeDriver{
		queues:    make(map[string]*queue.Queue),
		consumers: make(map[string]*queue.Consumer),
	}
}

func (f *fakeDriver) Publish(ctx context.Context, subject string, msg *queue.Message) error {
	if f.publishErr != nil {
		return f.publishErr
	}
	f.publishedSubjects = append(f.publishedSubjects, subject)
	f.publishedMessages = append(f.publishedMessages, msg)
	return nil
}

func (f *fakeDriver) Subscribe(ctx context.Context, subscriptionID, subject, consumer string, handler queue.MessageHandler) error {
	if f.subscribeErr != nil {
		return f.subscribeErr
	}
	f.subscribedID = subscriptionID
	f.subscribedSubject = subject
	f.subscribedConsumer = consumer
	f.subscribedHandler = handler
	return nil
}

func (f *fakeDriver) Unsubscribe(ctx context.Context, subscriptionID string) error {
	if f.unsubscribeErr != nil {
		return f.unsubscribeErr
	}
	f.unsubscribedIDs = append(f.unsubscribedIDs, subscriptionID)
	return nil
}

func (f *fakeDriver) CreateQueue(ctx context.Context, q *queue.Queue) error {
	if f.createQueueErr != nil {
		return f.createQueueErr
	}
	f.queues[q.Name] = q
	return nil
}

func (f *fakeDriver) GetQueue(ctx context.Context, name string) (*queue.Queue, error) {
	if f.getQueueErr != nil {
		return nil, f.getQueueErr
	}
	q, ok := f.queues[name]
	if !ok {
		return nil, fmt.Errorf("queue not found: %s", name)
	}
	return q, nil
}

func (f *fakeDriver) DeleteQueue(ctx context.Context, name string) error {
	if f.deleteQueueErr != nil {
		return f.deleteQueueErr
	}
	delete(f.queues, name)
	return nil
}

func (f *fakeDriver) ListQueues(ctx context.Context) ([]*queue.Queue, error) {
	if f.listQueuesErr != nil {
		return nil, f.listQueuesErr
	}
	return f.listedQueues, nil
}

func (f *fakeDriver) CreateConsumer(ctx context.Context, c *queue.Consumer) error {
	if f.createConsumerErr != nil {
		return f.createConsumerErr
	}
	f.consumers[c.ID] = c
	return nil
}

func (f *fakeDriver) GetConsumer(ctx context.Context, id string) (*queue.Consumer, error) {
	if f.getConsumerErr != nil {
		return nil, f.getConsumerErr
	}
	c, ok := f.consumers[id]
	if !ok {
		return nil, fmt.Errorf("consumer not found: %s", id)
	}
	return c, nil
}

func (f *fakeDriver) DeleteConsumer(ctx context.Context, id string) error {
	if f.deleteConsumerErr != nil {
		return f.deleteConsumerErr
	}
	delete(f.consumers, id)
	return nil
}

func (f *fakeDriver) Close() error { return nil }

func resetState(t *testing.T, d driver.Driver) {
	t.Helper()
	_subs = sync.Map{}
	_queues = sync.Map{}
	_consumers = sync.Map{}
	_drv = d
}

func request(t *testing.T, payload string) *plugin.ResourceRequest {
	t.Helper()
	return &plugin.ResourceRequest{RequestID: "req-1", Operation: "test", Payload: []byte(payload)}
}

func requireFailure(t *testing.T, resp *plugin.ResourceResponse, contains string) {
	t.Helper()
	if resp == nil {
		t.Fatal("nil response")
	}
	if resp.Success {
		t.Fatalf("expected failure, got success %q", string(resp.Result))
	}
	if resp.Error == nil {
		t.Fatal("expected error payload")
	}
	if resp.Error.Code != "OPERATION_FAILED" {
		t.Fatalf("unexpected error code %q", resp.Error.Code)
	}
	if !strings.Contains(resp.Error.Message, contains) {
		t.Fatalf("error %q does not contain %q", resp.Error.Message, contains)
	}
}

func requireResult(t *testing.T, resp *plugin.ResourceResponse) map[string]interface{} {
	t.Helper()
	if resp == nil {
		t.Fatal("nil response")
	}
	if !resp.Success {
		t.Fatalf("expected success, got error %+v", resp.Error)
	}
	var result map[string]interface{}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode result %q: %v", string(resp.Result), err)
	}
	return result
}

func TestHandlePublish(t *testing.T) {
	t.Run("publishes message with client id", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handlePublish(context.Background(), request(t, `{"subject":"orders","data":"aGVsbG8=","headers":{"trace":"abc"},"id":"fixed-id"}`))
		if err != nil {
			t.Fatalf("handlePublish: %v", err)
		}
		if result := requireResult(t, resp); result["status"] != "published" {
			t.Fatalf("unexpected result %v", result)
		}
		if len(d.publishedMessages) != 1 {
			t.Fatalf("expected one publish, got %d", len(d.publishedMessages))
		}
		if d.publishedSubjects[0] != "orders" {
			t.Fatalf("unexpected subject %q", d.publishedSubjects[0])
		}
		msg := d.publishedMessages[0]
		if msg.ID != "fixed-id" || string(msg.Data) != "hello" || msg.Headers["trace"] != "abc" {
			t.Fatalf("unexpected message %+v", msg)
		}
	})

	t.Run("generates id when omitted", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handlePublish(context.Background(), request(t, `{"subject":"orders"}`))
		if err != nil {
			t.Fatalf("handlePublish: %v", err)
		}
		requireResult(t, resp)
		if len(d.publishedMessages) != 1 {
			t.Fatalf("expected one publish, got %d", len(d.publishedMessages))
		}
		id := d.publishedMessages[0].ID
		if len(id) != 36 || strings.Count(id, "-") != 4 {
			t.Fatalf("expected generated uuid, got %q", id)
		}
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handlePublish(context.Background(), request(t, `{`))
		if err != nil {
			t.Fatalf("handlePublish: %v", err)
		}
		requireFailure(t, resp, "unexpected end of JSON input")
	})

	t.Run("requires subject", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handlePublish(context.Background(), request(t, `{"data":"aGVsbG8="}`))
		if err != nil {
			t.Fatalf("handlePublish: %v", err)
		}
		requireFailure(t, resp, "subject is required")
		if len(d.publishedMessages) != 0 {
			t.Fatalf("unexpected publish %v", d.publishedMessages)
		}
	})

	t.Run("reports driver failure", func(t *testing.T) {
		d := newFakeDriver()
		d.publishErr = errors.New("broker down")
		resetState(t, d)
		resp, err := handlePublish(context.Background(), request(t, `{"subject":"orders"}`))
		if err != nil {
			t.Fatalf("handlePublish: %v", err)
		}
		requireFailure(t, resp, "broker down")
	})
}

func TestHandleSubscribe(t *testing.T) {
	t.Run("registers subscription", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleSubscribe(context.Background(), request(t, `{"subject":"orders","queueName":"orders"}`))
		if err != nil {
			t.Fatalf("handleSubscribe: %v", err)
		}
		result := requireResult(t, resp)
		subID, ok := result["subscriptionId"].(string)
		if !ok || subID == "" {
			t.Fatalf("missing subscriptionId: %v", result)
		}
		if d.subscribedID != subID || d.subscribedSubject != "orders" {
			t.Fatalf("unexpected driver call %q %q", d.subscribedID, d.subscribedSubject)
		}
		stored, ok := _subs.Load(subID)
		if !ok {
			t.Fatal("subscription not stored")
		}
		sub := stored.(*queue.Subscription)
		if sub.Subject != "orders" || sub.QueueName != "orders" || sub.Messages == nil {
			t.Fatalf("unexpected subscription %+v", sub)
		}
	})

	t.Run("resolves consumer by name and id", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		c := &queue.Consumer{ID: "consumer-1", Name: "worker", QueueName: "orders"}
		_consumers.Store(c.ID, c)

		resp, err := handleSubscribe(context.Background(), request(t, `{"subject":"orders","consumer":"worker"}`))
		if err != nil {
			t.Fatalf("handleSubscribe: %v", err)
		}
		result := requireResult(t, resp)
		sub := loadSubscription(t, result["subscriptionId"].(string))
		if d.subscribedConsumer != "consumer-1" || sub.Consumer != "consumer-1" {
			t.Fatalf("consumer name not resolved: driver=%q sub=%q", d.subscribedConsumer, sub.Consumer)
		}

		resp, err = handleSubscribe(context.Background(), request(t, `{"subject":"orders","consumer":"consumer-1"}`))
		if err != nil {
			t.Fatalf("handleSubscribe: %v", err)
		}
		result = requireResult(t, resp)
		sub = loadSubscription(t, result["subscriptionId"].(string))
		if d.subscribedConsumer != "consumer-1" || sub.Consumer != "consumer-1" {
			t.Fatalf("consumer id not resolved: driver=%q sub=%q", d.subscribedConsumer, sub.Consumer)
		}
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleSubscribe(context.Background(), request(t, `{`))
		if err != nil {
			t.Fatalf("handleSubscribe: %v", err)
		}
		requireFailure(t, resp, "unexpected end of JSON input")
	})

	t.Run("requires subject", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleSubscribe(context.Background(), request(t, `{}`))
		if err != nil {
			t.Fatalf("handleSubscribe: %v", err)
		}
		requireFailure(t, resp, "subject is required")
	})

	t.Run("reports driver failure", func(t *testing.T) {
		d := newFakeDriver()
		d.subscribeErr = errors.New("cannot subscribe")
		resetState(t, d)
		resp, err := handleSubscribe(context.Background(), request(t, `{"subject":"orders"}`))
		if err != nil {
			t.Fatalf("handleSubscribe: %v", err)
		}
		requireFailure(t, resp, "cannot subscribe")
	})

	t.Run("handler signals full buffer", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		if _, err := handleSubscribe(context.Background(), request(t, `{"subject":"orders"}`)); err != nil {
			t.Fatalf("handleSubscribe: %v", err)
		}
		handler := d.subscribedHandler
		if handler == nil {
			t.Fatal("handler not registered")
		}
		msg := &queue.Message{ID: "msg-1", Subject: "orders"}
		for i := 0; i < 256; i++ {
			if err := handler(msg); err != nil {
				t.Fatalf("handler rejected message %d: %v", i, err)
			}
		}
		if err := handler(msg); err == nil || !strings.Contains(err.Error(), "subscription buffer is full") {
			t.Fatalf("expected buffer full error, got %v", err)
		}
	})
}

func loadSubscription(t *testing.T, id string) *queue.Subscription {
	t.Helper()
	value, ok := _subs.Load(id)
	if !ok {
		t.Fatalf("subscription %q not stored", id)
	}
	return value.(*queue.Subscription)
}

func TestHandleUnsubscribe(t *testing.T) {
	t.Run("removes subscription", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		_subs.Store("sub-1", &queue.Subscription{ID: "sub-1"})
		resp, err := handleUnsubscribe(context.Background(), request(t, `{"subscriptionId":"sub-1"}`))
		if err != nil {
			t.Fatalf("handleUnsubscribe: %v", err)
		}
		if result := requireResult(t, resp); result["status"] != "unsubscribed" {
			t.Fatalf("unexpected result %v", result)
		}
		if _, ok := _subs.Load("sub-1"); ok {
			t.Fatal("subscription not removed")
		}
		if len(d.unsubscribedIDs) != 1 || d.unsubscribedIDs[0] != "sub-1" {
			t.Fatalf("unexpected driver calls %v", d.unsubscribedIDs)
		}
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleUnsubscribe(context.Background(), request(t, `[]`))
		if err != nil {
			t.Fatalf("handleUnsubscribe: %v", err)
		}
		requireFailure(t, resp, "cannot unmarshal array")
	})

	t.Run("requires subscription id", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleUnsubscribe(context.Background(), request(t, `{}`))
		if err != nil {
			t.Fatalf("handleUnsubscribe: %v", err)
		}
		requireFailure(t, resp, "subscriptionId is required")
	})

	t.Run("reports unknown subscription", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleUnsubscribe(context.Background(), request(t, `{"subscriptionId":"missing"}`))
		if err != nil {
			t.Fatalf("handleUnsubscribe: %v", err)
		}
		requireFailure(t, resp, "subscription not found: missing")
	})

	t.Run("reports driver failure", func(t *testing.T) {
		d := newFakeDriver()
		d.unsubscribeErr = errors.New("nats unavailable")
		resetState(t, d)
		_subs.Store("sub-1", &queue.Subscription{ID: "sub-1"})
		resp, err := handleUnsubscribe(context.Background(), request(t, `{"subscriptionId":"sub-1"}`))
		if err != nil {
			t.Fatalf("handleUnsubscribe: %v", err)
		}
		requireFailure(t, resp, "nats unavailable")
		if _, ok := _subs.Load("sub-1"); !ok {
			t.Fatal("subscription removed despite driver failure")
		}
	})
}

func TestHandleReceive(t *testing.T) {
	newSubscription := func(buffered ...*queue.Message) string {
		delivery := make(chan *queue.Message, 256)
		for _, msg := range buffered {
			delivery <- msg
		}
		_subs.Store("sub-1", &queue.Subscription{ID: "sub-1", Subject: "orders", Messages: delivery})
		return "sub-1"
	}
	messageCount := func(t *testing.T, resp *plugin.ResourceResponse) (int, int) {
		t.Helper()
		result := requireResult(t, resp)
		items, ok := result["messages"].([]interface{})
		if !ok {
			t.Fatalf("messages is not a list: %v", result["messages"])
		}
		total, ok := result["total"].(float64)
		if !ok {
			t.Fatalf("total is not numeric: %v", result["total"])
		}
		return len(items), int(total)
	}

	t.Run("drains buffered messages", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		id := newSubscription(&queue.Message{ID: "m1"}, &queue.Message{ID: "m2"})
		resp, err := handleReceive(context.Background(), request(t, fmt.Sprintf(`{"subscriptionId":%q,"max":5}`, id)))
		if err != nil {
			t.Fatalf("handleReceive: %v", err)
		}
		got, total := messageCount(t, resp)
		if got != 2 || total != 2 {
			t.Fatalf("expected 2 messages, got %d/%d", got, total)
		}
	})

	t.Run("waits for message within timeout", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		id := newSubscription(&queue.Message{ID: "m1"})
		resp, err := handleReceive(context.Background(), request(t, fmt.Sprintf(`{"subscriptionId":%q,"timeoutMs":50}`, id)))
		if err != nil {
			t.Fatalf("handleReceive: %v", err)
		}
		got, _ := messageCount(t, resp)
		if got != 1 {
			t.Fatalf("expected one message, got %d", got)
		}
	})

	t.Run("returns empty after timeout", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		id := newSubscription()
		start := time.Now()
		resp, err := handleReceive(context.Background(), request(t, fmt.Sprintf(`{"subscriptionId":%q,"timeoutMs":20}`, id)))
		if err != nil {
			t.Fatalf("handleReceive: %v", err)
		}
		got, total := messageCount(t, resp)
		if got != 0 || total != 0 {
			t.Fatalf("expected no messages, got %d/%d", got, total)
		}
		if elapsed := time.Since(start); elapsed < 15*time.Millisecond {
			t.Fatalf("timeout not honoured, returned after %s", elapsed)
		}
	})

	t.Run("clamps max to one", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		id := newSubscription(&queue.Message{ID: "m1"}, &queue.Message{ID: "m2"})
		resp, err := handleReceive(context.Background(), request(t, fmt.Sprintf(`{"subscriptionId":%q,"max":5000}`, id)))
		if err != nil {
			t.Fatalf("handleReceive: %v", err)
		}
		if got, _ := messageCount(t, resp); got != 1 {
			t.Fatalf("expected one message, got %d", got)
		}
		resp, err = handleReceive(context.Background(), request(t, fmt.Sprintf(`{"subscriptionId":%q,"max":0}`, id)))
		if err != nil {
			t.Fatalf("handleReceive: %v", err)
		}
		if got, _ := messageCount(t, resp); got != 1 {
			t.Fatalf("expected one message, got %d", got)
		}
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleReceive(context.Background(), request(t, `{`))
		if err != nil {
			t.Fatalf("handleReceive: %v", err)
		}
		requireFailure(t, resp, "unexpected end of JSON input")
	})

	t.Run("requires subscription id", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleReceive(context.Background(), request(t, `{"max":1}`))
		if err != nil {
			t.Fatalf("handleReceive: %v", err)
		}
		requireFailure(t, resp, "subscriptionId is required")
	})

	t.Run("validates timeout bounds", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		for _, timeout := range []int{-1, 60001} {
			resp, err := handleReceive(context.Background(), request(t, fmt.Sprintf(`{"subscriptionId":"sub-1","timeoutMs":%d}`, timeout)))
			if err != nil {
				t.Fatalf("handleReceive: %v", err)
			}
			requireFailure(t, resp, "timeoutMs must be between 0 and 60000")
		}
	})

	t.Run("reports unknown subscription", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleReceive(context.Background(), request(t, `{"subscriptionId":"missing"}`))
		if err != nil {
			t.Fatalf("handleReceive: %v", err)
		}
		requireFailure(t, resp, "subscription not found: missing")
	})
}

func TestHandleCreateQueue(t *testing.T) {
	t.Run("creates stream queue by default", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleCreateQueue(context.Background(), request(t, `{"name":"orders"}`))
		if err != nil {
			t.Fatalf("handleCreateQueue: %v", err)
		}
		result := requireResult(t, resp)
		if result["name"] != "orders" || result["kind"] != "stream" {
			t.Fatalf("unexpected result %v", result)
		}
		if _, ok := _queues.Load("orders"); !ok {
			t.Fatal("queue not stored")
		}
		if d.queues["orders"] == nil {
			t.Fatal("driver did not receive queue")
		}
	})

	t.Run("honours kind and flags", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleCreateQueue(context.Background(), request(t, `{"name":"tasks","kind":"queue","durable":true,"autoDelete":true}`))
		if err != nil {
			t.Fatalf("handleCreateQueue: %v", err)
		}
		result := requireResult(t, resp)
		if result["kind"] != "queue" || result["durable"] != true || result["autoDelete"] != true {
			t.Fatalf("unexpected result %v", result)
		}
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleCreateQueue(context.Background(), request(t, `{`))
		if err != nil {
			t.Fatalf("handleCreateQueue: %v", err)
		}
		requireFailure(t, resp, "unexpected end of JSON input")
	})

	t.Run("requires name", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleCreateQueue(context.Background(), request(t, `{}`))
		if err != nil {
			t.Fatalf("handleCreateQueue: %v", err)
		}
		requireFailure(t, resp, "name is required")
	})

	t.Run("reports driver failure", func(t *testing.T) {
		d := newFakeDriver()
		d.createQueueErr = errors.New("stream exists")
		resetState(t, d)
		resp, err := handleCreateQueue(context.Background(), request(t, `{"name":"orders"}`))
		if err != nil {
			t.Fatalf("handleCreateQueue: %v", err)
		}
		requireFailure(t, resp, "stream exists")
		if _, ok := _queues.Load("orders"); ok {
			t.Fatal("queue stored despite driver failure")
		}
	})
}

func TestHandleGetQueue(t *testing.T) {
	t.Run("returns queue", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		d.queues["orders"] = &queue.Queue{Name: "orders", Kind: queue.QueueKindStream}
		resp, err := handleGetQueue(context.Background(), request(t, `{"name":"orders"}`))
		if err != nil {
			t.Fatalf("handleGetQueue: %v", err)
		}
		if result := requireResult(t, resp); result["name"] != "orders" {
			t.Fatalf("unexpected result %v", result)
		}
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleGetQueue(context.Background(), request(t, `[]`))
		if err != nil {
			t.Fatalf("handleGetQueue: %v", err)
		}
		requireFailure(t, resp, "cannot unmarshal array")
	})

	t.Run("requires name", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleGetQueue(context.Background(), request(t, `{}`))
		if err != nil {
			t.Fatalf("handleGetQueue: %v", err)
		}
		requireFailure(t, resp, "name is required")
	})

	t.Run("reports missing queue", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleGetQueue(context.Background(), request(t, `{"name":"missing"}`))
		if err != nil {
			t.Fatalf("handleGetQueue: %v", err)
		}
		requireFailure(t, resp, "queue not found: missing")
	})
}

func TestHandleDeleteQueue(t *testing.T) {
	t.Run("deletes queue", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		_queues.Store("orders", &queue.Queue{Name: "orders"})
		resp, err := handleDeleteQueue(context.Background(), request(t, `{"name":"orders"}`))
		if err != nil {
			t.Fatalf("handleDeleteQueue: %v", err)
		}
		if result := requireResult(t, resp); result["status"] != "deleted" {
			t.Fatalf("unexpected result %v", result)
		}
		if _, ok := _queues.Load("orders"); ok {
			t.Fatal("queue not removed from cache")
		}
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleDeleteQueue(context.Background(), request(t, `{`))
		if err != nil {
			t.Fatalf("handleDeleteQueue: %v", err)
		}
		requireFailure(t, resp, "unexpected end of JSON input")
	})

	t.Run("requires name", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleDeleteQueue(context.Background(), request(t, `{}`))
		if err != nil {
			t.Fatalf("handleDeleteQueue: %v", err)
		}
		requireFailure(t, resp, "name is required")
	})

	t.Run("reports driver failure", func(t *testing.T) {
		d := newFakeDriver()
		d.deleteQueueErr = errors.New("delete failed")
		resetState(t, d)
		_queues.Store("orders", &queue.Queue{Name: "orders"})
		resp, err := handleDeleteQueue(context.Background(), request(t, `{"name":"orders"}`))
		if err != nil {
			t.Fatalf("handleDeleteQueue: %v", err)
		}
		requireFailure(t, resp, "delete failed")
		if _, ok := _queues.Load("orders"); !ok {
			t.Fatal("queue removed despite driver failure")
		}
	})
}

func TestHandleListQueues(t *testing.T) {
	t.Run("lists queues", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		d.listedQueues = []*queue.Queue{{Name: "orders"}, {Name: "tasks"}}
		resp, err := handleListQueues(context.Background(), request(t, `{}`))
		if err != nil {
			t.Fatalf("handleListQueues: %v", err)
		}
		result := requireResult(t, resp)
		if result["total"] != float64(2) {
			t.Fatalf("unexpected total %v", result["total"])
		}
		if items, ok := result["items"].([]interface{}); !ok || len(items) != 2 {
			t.Fatalf("unexpected items %v", result["items"])
		}
	})

	t.Run("reports driver failure", func(t *testing.T) {
		d := newFakeDriver()
		d.listQueuesErr = errors.New("listing failed")
		resetState(t, d)
		resp, err := handleListQueues(context.Background(), request(t, `{}`))
		if err != nil {
			t.Fatalf("handleListQueues: %v", err)
		}
		requireFailure(t, resp, "listing failed")
	})
}

func TestHandleCreateConsumer(t *testing.T) {
	t.Run("creates consumer", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleCreateConsumer(context.Background(), request(t, `{"name":"worker","queueName":"orders"}`))
		if err != nil {
			t.Fatalf("handleCreateConsumer: %v", err)
		}
		result := requireResult(t, resp)
		id, ok := result["id"].(string)
		if !ok || id == "" {
			t.Fatalf("missing consumer id: %v", result)
		}
		if result["name"] != "worker" || result["queueName"] != "orders" {
			t.Fatalf("unexpected result %v", result)
		}
		if _, ok := _consumers.Load(id); !ok {
			t.Fatal("consumer not cached")
		}
		if d.consumers[id] == nil {
			t.Fatal("driver did not receive consumer")
		}
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleCreateConsumer(context.Background(), request(t, `{`))
		if err != nil {
			t.Fatalf("handleCreateConsumer: %v", err)
		}
		requireFailure(t, resp, "unexpected end of JSON input")
	})

	t.Run("requires name and queue", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleCreateConsumer(context.Background(), request(t, `{"name":"worker"}`))
		if err != nil {
			t.Fatalf("handleCreateConsumer: %v", err)
		}
		requireFailure(t, resp, "name and queueName are required")
	})

	t.Run("reports driver failure", func(t *testing.T) {
		d := newFakeDriver()
		d.createConsumerErr = errors.New("consumer exists")
		resetState(t, d)
		resp, err := handleCreateConsumer(context.Background(), request(t, `{"name":"worker","queueName":"orders"}`))
		if err != nil {
			t.Fatalf("handleCreateConsumer: %v", err)
		}
		requireFailure(t, resp, "consumer exists")
	})
}

func TestHandleGetConsumer(t *testing.T) {
	t.Run("returns consumer", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		d.consumers["consumer-1"] = &queue.Consumer{ID: "consumer-1", Name: "worker", QueueName: "orders"}
		resp, err := handleGetConsumer(context.Background(), request(t, `{"id":"consumer-1"}`))
		if err != nil {
			t.Fatalf("handleGetConsumer: %v", err)
		}
		if result := requireResult(t, resp); result["name"] != "worker" {
			t.Fatalf("unexpected result %v", result)
		}
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleGetConsumer(context.Background(), request(t, `[]`))
		if err != nil {
			t.Fatalf("handleGetConsumer: %v", err)
		}
		requireFailure(t, resp, "cannot unmarshal array")
	})

	t.Run("requires id", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleGetConsumer(context.Background(), request(t, `{}`))
		if err != nil {
			t.Fatalf("handleGetConsumer: %v", err)
		}
		requireFailure(t, resp, "id is required")
	})

	t.Run("reports missing consumer", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleGetConsumer(context.Background(), request(t, `{"id":"missing"}`))
		if err != nil {
			t.Fatalf("handleGetConsumer: %v", err)
		}
		requireFailure(t, resp, "consumer not found: missing")
	})
}

func TestHandleDeleteConsumer(t *testing.T) {
	t.Run("deletes consumer", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		d.consumers["consumer-1"] = &queue.Consumer{ID: "consumer-1"}
		_consumers.Store("consumer-1", &queue.Consumer{ID: "consumer-1"})
		resp, err := handleDeleteConsumer(context.Background(), request(t, `{"id":"consumer-1"}`))
		if err != nil {
			t.Fatalf("handleDeleteConsumer: %v", err)
		}
		if result := requireResult(t, resp); result["status"] != "deleted" {
			t.Fatalf("unexpected result %v", result)
		}
		if _, ok := _consumers.Load("consumer-1"); ok {
			t.Fatal("consumer not removed from cache")
		}
	})

	t.Run("rejects invalid payload", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleDeleteConsumer(context.Background(), request(t, `{`))
		if err != nil {
			t.Fatalf("handleDeleteConsumer: %v", err)
		}
		requireFailure(t, resp, "unexpected end of JSON input")
	})

	t.Run("requires id", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleDeleteConsumer(context.Background(), request(t, `{}`))
		if err != nil {
			t.Fatalf("handleDeleteConsumer: %v", err)
		}
		requireFailure(t, resp, "id is required")
	})

	t.Run("reports driver failure", func(t *testing.T) {
		d := newFakeDriver()
		d.deleteConsumerErr = errors.New("delete failed")
		resetState(t, d)
		_consumers.Store("consumer-1", &queue.Consumer{ID: "consumer-1"})
		resp, err := handleDeleteConsumer(context.Background(), request(t, `{"id":"consumer-1"}`))
		if err != nil {
			t.Fatalf("handleDeleteConsumer: %v", err)
		}
		requireFailure(t, resp, "delete failed")
		if _, ok := _consumers.Load("consumer-1"); !ok {
			t.Fatal("consumer removed despite driver failure")
		}
	})
}

func TestHandleListConsumers(t *testing.T) {
	t.Run("lists cached consumers", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		_consumers.Store("consumer-1", &queue.Consumer{ID: "consumer-1", Name: "one"})
		_consumers.Store("consumer-2", &queue.Consumer{ID: "consumer-2", Name: "two"})
		resp, err := handleListConsumers(context.Background(), request(t, `{}`))
		if err != nil {
			t.Fatalf("handleListConsumers: %v", err)
		}
		result := requireResult(t, resp)
		if result["total"] != float64(2) {
			t.Fatalf("unexpected total %v", result["total"])
		}
	})

	t.Run("returns empty list without consumers", func(t *testing.T) {
		d := newFakeDriver()
		resetState(t, d)
		resp, err := handleListConsumers(context.Background(), request(t, `{}`))
		if err != nil {
			t.Fatalf("handleListConsumers: %v", err)
		}
		result := requireResult(t, resp)
		if result["total"] != float64(0) {
			t.Fatalf("unexpected total %v", result["total"])
		}
		if items, ok := result["items"]; ok && items != nil {
			t.Fatalf("expected null items, got %v", items)
		}
	})
}

func TestGetString(t *testing.T) {
	input := map[string]interface{}{"name": "orders", "count": 3.0, "nil": nil}
	if got := getString(input, "name"); got != "orders" {
		t.Fatalf("getString(name) = %q", got)
	}
	if got := getString(input, "count"); got != "" {
		t.Fatalf("getString(count) = %q", got)
	}
	if got := getString(input, "missing"); got != "" {
		t.Fatalf("getString(missing) = %q", got)
	}
	if got := getString(nil, "name"); got != "" {
		t.Fatalf("getString(nil) = %q", got)
	}
}

func TestGetEnvList(t *testing.T) {
	t.Setenv("ORION_TEST_BROKERS", "kafka-1:9092,kafka-2:9092")
	if got := getEnvList("ORION_TEST_BROKERS"); len(got) != 2 || got[0] != "kafka-1:9092" || got[1] != "kafka-2:9092" {
		t.Fatalf("unexpected brokers %v", got)
	}
	if err := os.Unsetenv("ORION_TEST_BROKERS"); err != nil {
		t.Fatalf("unset env: %v", err)
	}
	if got := getEnvList("ORION_TEST_BROKERS"); got != nil {
		t.Fatalf("expected nil for empty env, got %v", got)
	}
}

func TestSplitAndIndex(t *testing.T) {
	splitCases := []struct {
		input string
		want  []string
	}{
		{"a,b,c", []string{"a", "b", "c"}},
		{"a", []string{"a"}},
		{"", []string{}},
		{"a,,b", []string{"a", "", "b"}},
		{"a:b", []string{"a:b"}},
	}
	for _, tc := range splitCases {
		got := split(tc.input, ",")
		if len(got) != len(tc.want) {
			t.Fatalf("split(%q) = %v, want %v", tc.input, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("split(%q) = %v, want %v", tc.input, got, tc.want)
			}
		}
	}

	indexCases := []struct {
		s     string
		sub   string
		start int
		want  int
	}{
		{"a,b", ",", 0, 1},
		{"a,b", ",", 2, -1},
		{"a,b", "z", 0, -1},
		{"abc", "c", 0, 2},
	}
	for _, tc := range indexCases {
		if got := index(tc.s, tc.sub, tc.start); got != tc.want {
			t.Fatalf("index(%q, %q, %d) = %d, want %d", tc.s, tc.sub, tc.start, got, tc.want)
		}
	}
}

func TestMustMarshalAndErrorResponse(t *testing.T) {
	if got := string(mustMarshal(map[string]string{"status": "ok"})); got != `{"status":"ok"}` {
		t.Fatalf("unexpected marshal output %q", got)
	}
	if got := mustMarshal(make(chan int)); got != nil {
		t.Fatalf("expected nil for unmarshalable value, got %q", string(got))
	}

	resp := errorResponse(errors.New("boom"))
	if resp.Success || resp.Error == nil || resp.Error.Code != "OPERATION_FAILED" || resp.Error.Message != "boom" {
		t.Fatalf("unexpected error response %+v", resp)
	}
}
