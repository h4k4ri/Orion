package events

import (
	"context"
	"fmt"

	"github.com/horizon/orion/libs/go/kit/natsx"
)

// NatsPublisher adapts natsx's JetStream publisher to the Publisher interface
// used by Dispatcher.
//
// natsx requires an already-open connection, so the concrete publisher is
// injected by the caller:
//
//	client, err := natsx.New("nats://127.0.0.1:4222")
//	if err != nil { ... }
//	defer client.Close()
//
//	dispatcher := events.NewDispatcher(
//	    outbox, store, events.NewNatsPublisher(natsx.NewPublisher(client)),
//	    time.Second, 5,
//	)
//
// Publication is at-least-once: dedup happens in the store (event id) and in
// the outbox, while natsx's optional MsgID JetStream dedup is not used here
// because Publisher only carries subject and payload. Consumers additionally
// deduplicate by event id (Consumer.Deliver).
type NatsPublisher struct {
	publisher *natsx.Publisher
}

// NewNatsPublisher wraps a natsx.Publisher obtained from an open *natsx.Client.
func NewNatsPublisher(p *natsx.Publisher) *NatsPublisher {
	return &NatsPublisher{publisher: p}
}

// Publish sends payload to subject through JetStream.
func (n *NatsPublisher) Publish(ctx context.Context, subject string, payload []byte) error {
	if n == nil || n.publisher == nil {
		return fmt.Errorf("nats publisher is not configured")
	}
	return n.publisher.Publish(ctx, subject, payload)
}
