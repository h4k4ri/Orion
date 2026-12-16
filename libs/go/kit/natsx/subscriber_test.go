package natsx

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
)

func mustStream(t *testing.T, client *Client, name string, subject string) {
	t.Helper()
	if err := client.EnsureStream(context.Background(), StreamConfig{Name: name, Subjects: []string{subject}}); err != nil {
		t.Fatalf("EnsureStream(%s): %v", name, err)
	}
}

func mustPublish(t *testing.T, client *Client, subject string, data string, msgID string) {
	t.Helper()
	if err := NewPublisher(client).Publish(context.Background(), subject, []byte(data), WithMsgID(msgID)); err != nil {
		t.Fatalf("publish %s: %v", subject, err)
	}
}

func TestSubscriberSubscribeAcksMessages(t *testing.T) {
	client := newTestClient(t, startNATS(t))
	mustStream(t, client, "TEST_SUBSCRIBE", "test.subscribe.>")
	mustPublish(t, client, "test.subscribe.a", "payload", "subscribe-1")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	received := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- NewSubscriber(client, 1).Subscribe(ctx, "test.subscribe.a", func(msg *nats.Msg) error {
			received <- msg.Subject + "|" + string(msg.Data)
			return nil
		}, WithDurable("test-subscribe"), WithStream("TEST_SUBSCRIBE"))
	}()

	select {
	case got := <-received:
		if got != "test.subscribe.a|payload" {
			t.Fatalf("received = %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("handler was not invoked")
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Subscribe did not return after the batch completed")
	}
}

func TestSubscriberSubscribeNaksHandlerErrors(t *testing.T) {
	client := newTestClient(t, startNATS(t))
	mustStream(t, client, "TEST_SUBSCRIBE_NAK", "test.subscribe.nak.>")
	mustPublish(t, client, "test.subscribe.nak.a", "payload", "subscribe-nak-1")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	calls := make(chan struct{}, 4)
	done := make(chan error, 1)
	go func() {
		done <- NewSubscriber(client, 1).Subscribe(ctx, "test.subscribe.nak.a", func(*nats.Msg) error {
			calls <- struct{}{}
			return errors.New("handler failure")
		}, WithDurable("test-subscribe-nak"), WithStream("TEST_SUBSCRIBE_NAK"))
	}()

	select {
	case <-calls:
	case <-time.After(10 * time.Second):
		t.Fatal("handler was not invoked")
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Subscribe did not return after nacking")
	}
}

func TestSubscribeOptions(t *testing.T) {
	options := &SubscribeOptions{}
	WithDurable("durable")(options)
	WithQueueGroup("workers")(options)
	WithStream("ORION_COMMANDS")(options)

	if options.Durable != "durable" || options.QueueGroup != "workers" || options.Stream != "ORION_COMMANDS" {
		t.Fatalf("options = %+v", options)
	}
}

func TestSubscriberSubscribeRequiresStream(t *testing.T) {
	client := newTestClient(t, startNATS(t))

	err := NewSubscriber(client, 1).Subscribe(context.Background(), "test.missing", func(*nats.Msg) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "create consumer") {
		t.Fatalf("error = %v, want create consumer context", err)
	}
}

func TestSubscriberConsumeHandlesMessages(t *testing.T) {
	testConsume(t, false)
}

func TestSubscriberConsumeNaksHandlerErrors(t *testing.T) {
	testConsume(t, true)
}

func testConsume(t *testing.T, failHandler bool) {
	t.Helper()

	client := newTestClient(t, startNATS(t))
	stream := "TEST_CONSUME"
	subject := "test.consume.>"
	if failHandler {
		stream = "TEST_CONSUME_NAK"
		subject = "test.consume.nak.>"
	}
	mustStream(t, client, stream, subject)
	filtered := strings.TrimSuffix(subject, ".>") + ".a"
	mustPublish(t, client, filtered, "payload", "consume-1")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	handled := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- NewSubscriber(client, 1).Consume(ctx, filtered, func(msg *nats.Msg) error {
			select {
			case handled <- string(msg.Data):
			default:
			}
			if failHandler {
				return errors.New("handler failure")
			}
			return nil
		}, WithDurable("durable-"+strings.ToLower(strings.ReplaceAll(stream, "_", "-"))), WithStream(stream))
	}()

	select {
	case got := <-handled:
		if got != "payload" {
			t.Fatalf("received = %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("handler was not invoked")
	}

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Consume error = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Consume did not return after cancellation")
	}
}

func TestSubscriberConsumeRequiresStream(t *testing.T) {
	client := newTestClient(t, startNATS(t))

	err := NewSubscriber(client, 1).Consume(context.Background(), "test.missing", func(*nats.Msg) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "create consumer") {
		t.Fatalf("error = %v, want create consumer context", err)
	}
}

type commandDelivery struct {
	subject string
	data    string
	headers map[string][]string
}

func TestSubscriberSubscribeCommandHandlesMessages(t *testing.T) {
	testSubscribeCommand(t, false)
}

func TestSubscriberSubscribeCommandNaksHandlerErrors(t *testing.T) {
	testSubscribeCommand(t, true)
}

func testSubscribeCommand(t *testing.T, failHandler bool) {
	t.Helper()

	client := newTestClient(t, startNATS(t))
	stream := "TEST_COMMAND"
	subject := "test.command.>"
	durable := "test-command"
	if failHandler {
		stream = "TEST_COMMAND_NAK"
		subject = "test.command.nak.>"
		durable = "test-command-nak"
	}
	mustStream(t, client, stream, subject)
	filtered := strings.TrimSuffix(subject, ".>") + ".a"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	err := NewPublisher(client).PublishWithHeaders(ctx, filtered, []byte("command"), nats.Header{"X-Command": []string{"create"}}, WithMsgID("command-1"))
	if err != nil {
		t.Fatalf("publish command: %v", err)
	}

	deliveries := make(chan commandDelivery, 1)
	done := make(chan error, 1)
	go func() {
		done <- NewSubscriber(client, 1).SubscribeCommand(ctx, filtered, func(subject string, data []byte, headers map[string][]string) error {
			select {
			case deliveries <- commandDelivery{subject: subject, data: string(data), headers: headers}:
			default:
			}
			if failHandler {
				return errors.New("handler failure")
			}
			return nil
		}, WithDurable(durable), WithStream(stream))
	}()

	select {
	case delivery := <-deliveries:
		if delivery.subject != filtered || delivery.data != "command" {
			t.Fatalf("delivery = %+v", delivery)
		}
		if values := delivery.headers["X-Command"]; len(values) != 1 || values[0] != "create" {
			t.Fatalf("headers = %v", delivery.headers)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("command handler was not invoked")
	}

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("SubscribeCommand error = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("SubscribeCommand did not return after cancellation")
	}
}

func TestSubscriberSubscribeCommandRequiresStream(t *testing.T) {
	client := newTestClient(t, startNATS(t))

	err := NewSubscriber(client, 1).SubscribeCommand(context.Background(), "test.missing", func(string, []byte, map[string][]string) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "create consumer") {
		t.Fatalf("error = %v, want create consumer context", err)
	}
}
