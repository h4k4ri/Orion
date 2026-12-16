package queue

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestMessageJSONContract(t *testing.T) {
	expires := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	original := Message{
		ID:        "msg-1",
		Subject:   "orders.created",
		Data:      []byte("payload"),
		Headers:   map[string]string{"trace": "abc"},
		Timestamp: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		ExpiresAt: &expires,
	}

	encoded, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal message: %v", err)
	}
	for _, field := range []string{`"id":"msg-1"`, `"subject":"orders.created"`, `"expiresAt":"2026-01-02T03:04:05Z"`, `"trace":"abc"`} {
		if !strings.Contains(string(encoded), field) {
			t.Fatalf("encoded message %s is missing %s", encoded, field)
		}
	}

	var decoded Message
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal message: %v", err)
	}
	if decoded.ID != original.ID || decoded.Subject != original.Subject || string(decoded.Data) != "payload" {
		t.Fatalf("unexpected round trip %+v", decoded)
	}
	if !decoded.Timestamp.Equal(original.Timestamp) || decoded.ExpiresAt == nil || !decoded.ExpiresAt.Equal(expires) {
		t.Fatalf("timestamps lost in round trip: %+v", decoded)
	}

	empty, err := json.Marshal(Message{ID: "only-id"})
	if err != nil {
		t.Fatalf("marshal minimal message: %v", err)
	}
	if strings.Contains(string(empty), "data") || strings.Contains(string(empty), "headers") || strings.Contains(string(empty), "expiresAt") {
		t.Fatalf("omitempty fields serialized for minimal message: %s", empty)
	}
}

func TestQueueJSONContract(t *testing.T) {
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	encoded, err := json.Marshal(Queue{
		Name:       "orders",
		Kind:       QueueKindStream,
		Durable:    true,
		AutoDelete: false,
		Consumers:  2,
		Messages:   10,
		BytesUsed:  2048,
		CreatedAt:  created,
	})
	if err != nil {
		t.Fatalf("marshal queue: %v", err)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal queue: %v", err)
	}
	if decoded["kind"] != "stream" || decoded["durable"] != true || decoded["bytesUsed"] != float64(2048) {
		t.Fatalf("unexpected queue encoding %v", decoded)
	}
}

func TestSubscriptionDoesNotSerializeChannels(t *testing.T) {
	encoded, err := json.Marshal(Subscription{
		ID:        "sub-1",
		Consumer:  "worker",
		Subject:   "orders",
		QueueName: "orders",
		Handler:   func(*Message) error { return nil },
		Messages:  make(chan *Message, 1),
	})
	if err != nil {
		t.Fatalf("marshal subscription: %v", err)
	}
	if strings.Contains(string(encoded), "handler") || strings.Contains(string(encoded), "messages") {
		t.Fatalf("subscription serialized channels: %s", encoded)
	}
	if !strings.Contains(string(encoded), `"queueName":"orders"`) {
		t.Fatalf("subscription lost queueName: %s", encoded)
	}
}

func TestQueueKindValues(t *testing.T) {
	kinds := map[QueueKind]string{
		QueueKindStream: "stream",
		QueueKindQueue:  "queue",
		QueueKindTopic:  "topic",
	}
	for kind, want := range kinds {
		if string(kind) != want {
			t.Fatalf("kind %q = %q, want %q", kind, string(kind), want)
		}
	}
}
