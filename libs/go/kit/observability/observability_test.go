package observability

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestNewExposesContractMetrics(t *testing.T) {
	runtime, err := New(context.Background(), "orion-test")
	if err != nil {
		t.Fatal(err)
	}
	metrics := runtime.Metrics()
	if metrics == nil {
		t.Fatal("expected metrics contract")
	}
	if metrics.HTTPDuration == nil || metrics.GRPCDuration == nil || metrics.NATSPublish == nil ||
		metrics.NATSConsume == nil || metrics.OperationDuration == nil || metrics.NodeReconcile == nil ||
		metrics.LibvirtErrors == nil {
		t.Fatalf("metrics contract is incomplete: %#v", metrics)
	}
	ctx := context.Background()
	metrics.HTTPDuration.Record(ctx, 0.25)
	metrics.GRPCDuration.Record(ctx, 0.5)
	metrics.NATSPublish.Add(ctx, 1)
	metrics.NATSConsume.Add(ctx, 2)
	metrics.OperationDuration.Record(ctx, 1.5)
	metrics.NodeReconcile.Add(ctx, 3)
	metrics.LibvirtErrors.Add(ctx, 4)

	handler := runtime.MetricsHandler()
	if handler == nil {
		t.Fatal("expected metrics handler")
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d", recorder.Code)
	}
	body, err := io.ReadAll(recorder.Body)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"orion_http_request_duration_seconds",
		"orion_grpc_request_duration_seconds",
		"orion_nats_publish_total",
		"orion_nats_consume_total",
		"orion_operation_duration_seconds",
		"orion_node_reconcile_total",
		"orion_libvirt_error_total",
	} {
		if !strings.Contains(string(body), name) {
			t.Fatalf("metric %s was not exported", name)
		}
	}
}

func TestShutdown(t *testing.T) {
	runtime, err := New(context.Background(), "orion-test")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := runtime.Shutdown(ctx); err != nil {
		t.Fatalf("unexpected shutdown error: %v", err)
	}
}

func TestWrapHTTPUsesRoutePatternForSpanNames(t *testing.T) {
	runtime, err := New(context.Background(), "orion-test")
	if err != nil {
		t.Fatal(err)
	}
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	otel.SetTracerProvider(provider)
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	wrapped := runtime.WrapHTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	routed := httptest.NewRequest(http.MethodGet, "http://example.com/v1/volumes/42", nil)
	routed.Pattern = "/v1/volumes/{id}"
	response := httptest.NewRecorder()
	wrapped.ServeHTTP(response, routed)
	if response.Code != http.StatusNoContent {
		t.Fatalf("unexpected status: %d", response.Code)
	}

	unrouted := httptest.NewRequest(http.MethodPost, "http://example.com/raw/path", nil)
	wrapped.ServeHTTP(httptest.NewRecorder(), unrouted)

	names := make([]string, 0, 2)
	for _, span := range recorder.Ended() {
		names = append(names, span.Name())
	}
	if len(names) != 2 {
		t.Fatalf("expected two spans, got %v", names)
	}
	if names[0] != "GET /v1/volumes/{id}" {
		t.Fatalf("route pattern was not used for the span name: %q", names[0])
	}
	if names[1] != "POST /raw/path" {
		t.Fatalf("request path was not used for the span name: %q", names[1])
	}
}

func TestHasOTLPEndpoint(t *testing.T) {
	for _, key := range []string{"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"} {
		t.Setenv(key, "")
	}
	if hasOTLPEndpoint() {
		t.Fatal("expected no OTLP endpoint")
	}
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:4318")
	if !hasOTLPEndpoint() {
		t.Fatal("expected OTLP endpoint to be detected")
	}
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "   ")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "http://127.0.0.1:4318")
	if !hasOTLPEndpoint() {
		t.Fatal("expected traces endpoint to be detected")
	}
}

func TestNewWithOTLPEndpoint(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:4318")
	runtime, err := New(context.Background(), "orion-otlp")
	if err != nil {
		t.Fatal(err)
	}
	if runtime.MetricsHandler() == nil {
		t.Fatal("expected metrics handler")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_ = runtime.Shutdown(ctx)
}

func TestNewToleratesInvalidOTLPEndpoint(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "://invalid")
	runtime, err := New(context.Background(), "orion-otlp")
	if err != nil {
		t.Fatal(err)
	}
	if runtime.MetricsHandler() == nil {
		t.Fatal("expected metrics handler fallback")
	}
	t.Cleanup(func() { _ = runtime.Shutdown(context.Background()) })
}
