package natsx

import (
	"context"
	"testing"

	"github.com/nats-io/nats.go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/trace"
	oteltrace "go.opentelemetry.io/otel/trace"
)

func TestHeaderCarrier(t *testing.T) {
	carrier := headerCarrier(nats.Header{})
	carrier.Set("X-Orion", "value")

	if got := carrier.Get("X-Orion"); got != "value" {
		t.Fatalf("Get = %q", got)
	}
	keys := carrier.Keys()
	if len(keys) != 1 || keys[0] != "X-Orion" {
		t.Fatalf("Keys = %v", keys)
	}
}

func TestInjectContextCreatesTraceparent(t *testing.T) {
	previous := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(previous) })

	provider := trace.NewTracerProvider(trace.WithSampler(trace.AlwaysSample()))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	ctx, span := provider.Tracer("test").Start(context.Background(), "publish")
	defer span.End()

	headers := InjectContext(ctx, nil)
	if headers.Get("traceparent") == "" {
		t.Fatal("traceparent header was not injected")
	}

	extracted := ExtractContext(context.Background(), headers)
	original := oteltrace.SpanContextFromContext(ctx)
	restored := oteltrace.SpanContextFromContext(extracted)
	if original.TraceID() != restored.TraceID() {
		t.Fatalf("trace id mismatch: %s vs %s", original.TraceID(), restored.TraceID())
	}
	if original.SpanID() != restored.SpanID() {
		t.Fatalf("span id mismatch: %s vs %s", original.SpanID(), restored.SpanID())
	}
}

func TestInjectContextPreservesExistingHeaders(t *testing.T) {
	headers := nats.Header{"X-Custom": []string{"kept"}}
	InjectContext(context.Background(), headers)

	if got := headers.Get("X-Custom"); got != "kept" {
		t.Fatalf("existing header = %q", got)
	}
}
