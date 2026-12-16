package events

import (
	"context"
	"fmt"

	"github.com/horizon/orion/libs/go/kit/natsx"
)

// NatsPublisher adapts natsx's JetStream publisher to the Publisher interface
// used by Dispatcher. Publication is at-least-once: dedup happens in the store
// (event id) and in the outbox; natsx's optional MsgID dedup is not used here
// because Publisher only carries subject and payload.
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
