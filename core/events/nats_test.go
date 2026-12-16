package events

import (
	"context"
	"testing"
)

func TestNatsPublisherRequiresConfiguration(t *testing.T) {
	ctx := context.Background()

	var nilPublisher *NatsPublisher
	if err := nilPublisher.Publish(ctx, "orion.event.resource.created.v1", []byte(`{}`)); err == nil {
		t.Fatal("nil NatsPublisher must reject Publish")
	}

	unconfigured := NewNatsPublisher(nil)
	if err := unconfigured.Publish(ctx, "orion.event.resource.created.v1", []byte(`{}`)); err == nil {
		t.Fatal("NatsPublisher without an underlying natsx publisher must reject Publish")
	}
}
