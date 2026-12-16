package middleware

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/horizon/orion/sdk/go/metrics"
)

type stubStream struct {
	ctx context.Context
}

func (s *stubStream) SetHeader(metadata.MD) error  { return nil }
func (s *stubStream) SendHeader(metadata.MD) error { return nil }
func (s *stubStream) SetTrailer(metadata.MD)       {}
func (s *stubStream) Context() context.Context     { return s.ctx }
func (s *stubStream) SendMsg(interface{}) error    { return nil }
func (s *stubStream) RecvMsg(interface{}) error    { return nil }

func TestLoggingUnaryServerInterceptor(t *testing.T) {
	var buf bytes.Buffer
	logger := NewLogging(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("x-client-id", "client-1"))

	response, err := logger.UnaryServerInterceptor()(ctx, "request", &grpc.UnaryServerInfo{FullMethod: "/orion.Plugin/Invoke"},
		func(context.Context, interface{}) (interface{}, error) { return "response", nil })
	if err != nil || response != "response" {
		t.Fatalf("unexpected result %v %v", response, err)
	}
	logs := buf.String()
	if !strings.Contains(logs, "gRPC request") || !strings.Contains(logs, "client-1") || !strings.Contains(logs, "gRPC response") {
		t.Fatalf("unexpected logs: %s", logs)
	}
}

func TestLoggingStreamServerInterceptor(t *testing.T) {
	var buf bytes.Buffer
	logger := NewLogging(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("x-client-id", "client-2"))

	err := logger.StreamServerInterceptor()(nil, &stubStream{ctx: ctx}, &grpc.StreamServerInfo{FullMethod: "/orion.Plugin/Stream"},
		func(interface{}, grpc.ServerStream) error { return errors.New("stream failed") })
	if err == nil {
		t.Fatal("expected stream error to propagate")
	}
	logs := buf.String()
	if !strings.Contains(logs, "gRPC stream start") || !strings.Contains(logs, "gRPC stream end") || !strings.Contains(logs, "client-2") {
		t.Fatalf("unexpected logs: %s", logs)
	}
}

func TestMetricsUnaryServerInterceptor(t *testing.T) {
	recorder := metrics.NewRecorder()
	interceptor := NewMetrics(recorder).UnaryServerInterceptor()
	info := &grpc.UnaryServerInfo{FullMethod: "/orion.Plugin/Invoke"}

	if _, err := interceptor(context.Background(), "request", info, func(context.Context, interface{}) (interface{}, error) {
		return "ok", nil
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	failure := errors.New("boom")
	if _, err := interceptor(context.Background(), "request", info, func(context.Context, interface{}) (interface{}, error) {
		return nil, failure
	}); !errors.Is(err, failure) {
		t.Fatalf("expected failure to propagate, got %v", err)
	}

	requests, successes, failures, _ := recorder.Get(info.FullMethod)
	if requests != 2 || successes != 1 || failures != 1 {
		t.Fatalf("unexpected metrics %d %d %d", requests, successes, failures)
	}
}

func TestMetricsStreamServerInterceptor(t *testing.T) {
	recorder := metrics.NewRecorder()
	interceptor := NewMetrics(recorder).StreamServerInterceptor()
	info := &grpc.StreamServerInfo{FullMethod: "/orion.Plugin/Stream"}
	stream := &stubStream{ctx: context.Background()}

	if err := interceptor(nil, stream, info, func(interface{}, grpc.ServerStream) error { return nil }); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	failure := errors.New("stream failed")
	if err := interceptor(nil, stream, info, func(interface{}, grpc.ServerStream) error { return failure }); !errors.Is(err, failure) {
		t.Fatalf("expected failure to propagate, got %v", err)
	}

	requests, successes, failures, _ := recorder.Get(info.FullMethod)
	if requests != 2 || successes != 1 || failures != 1 {
		t.Fatalf("unexpected metrics %d %d %d", requests, successes, failures)
	}
}
