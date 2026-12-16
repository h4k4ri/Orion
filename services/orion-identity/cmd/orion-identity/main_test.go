package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/horizon/orion/services/orion-identity/internal/adapters/memory"
	pgstore "github.com/horizon/orion/services/orion-identity/internal/adapters/postgres"
)

type fakeStore struct {
	*memory.Store
	appended  []pgstore.AuditRecord
	appendErr error
}

func (s *fakeStore) AppendAudit(_ context.Context, record pgstore.AuditRecord) error {
	if s.appendErr != nil {
		return s.appendErr
	}
	s.appended = append(s.appended, record)
	return nil
}

type fakeAuditClient struct {
	consume       func(context.Context, string, func(*nats.Msg) error) error
	streamsErr    error
	streamsCalled bool
	closed        bool
}

func (c *fakeAuditClient) Close() { c.closed = true }

func (c *fakeAuditClient) EnsureDefaultStreams(context.Context) error {
	c.streamsCalled = true
	return c.streamsErr
}

func (c *fakeAuditClient) Consume(ctx context.Context, subject string, handler func(*nats.Msg) error) error {
	if c.consume != nil {
		return c.consume(ctx, subject, handler)
	}
	return nil
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func fakeOpener(store identityStore, err error) storeOpener {
	return func(context.Context, *slog.Logger) (identityStore, error) {
		return store, err
	}
}

func unusedConnector(t *testing.T) natsConnector {
	t.Helper()
	return func(string) (auditClient, error) {
		t.Fatal("NATS connector must not be called")
		return nil, nil
	}
}

func TestOpenPostgresStoreRequiresDSN(t *testing.T) {
	t.Setenv("ORION_DB_DSN", "")
	store, err := openPostgresStore(context.Background(), testLogger())
	if err == nil || store != nil {
		t.Fatalf("store = %#v err = %v, want error", store, err)
	}
	if !strings.Contains(err.Error(), "ORION_DB_DSN") {
		t.Fatalf("error = %v", err)
	}
}

func TestOpenPostgresStoreConnectFailure(t *testing.T) {
	t.Setenv("ORION_DB_DSN", "postgres://orion:orion@127.0.0.1:1/orion?sslmode=disable&connect_timeout=1")
	store, err := openPostgresStore(context.Background(), testLogger())
	if err == nil || store != nil {
		t.Fatalf("store = %#v err = %v, want error", store, err)
	}
}

func TestRunServesAndShutsDown(t *testing.T) {
	t.Setenv("ORION_DB_DSN", "")
	t.Setenv("ORION_NATS_URL", "")
	t.Setenv("ORION_IDENTITY_LISTEN_ADDR", "127.0.0.1:0")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := run(ctx, testLogger(), fakeOpener(&fakeStore{Store: memory.NewStore()}, nil), unusedConnector(t)); err != nil {
		t.Fatalf("run: %v", err)
	}
}

func TestRunPropagatesOpenerError(t *testing.T) {
	t.Setenv("ORION_NATS_URL", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")

	want := errors.New("open failed")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := run(ctx, testLogger(), fakeOpener(nil, want), unusedConnector(t)); !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func TestRunPropagatesNATSConnectError(t *testing.T) {
	t.Setenv("ORION_NATS_URL", "nats://127.0.0.1:4222")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")

	want := errors.New("nats connect: refused")
	connector := func(string) (auditClient, error) { return nil, want }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := run(ctx, testLogger(), fakeOpener(&fakeStore{Store: memory.NewStore()}, nil), connector); !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func TestRunPropagatesNATSStreamError(t *testing.T) {
	t.Setenv("ORION_NATS_URL", "nats://127.0.0.1:4222")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")

	want := errors.New("streams failed")
	client := &fakeAuditClient{streamsErr: want}
	connector := func(string) (auditClient, error) { return client, nil }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := run(ctx, testLogger(), fakeOpener(&fakeStore{Store: memory.NewStore()}, nil), connector); !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
	if !client.closed {
		t.Fatal("NATS client was not closed")
	}
}

func TestRunStartsAuditConsumer(t *testing.T) {
	t.Setenv("ORION_NATS_URL", "nats://127.0.0.1:4222")
	t.Setenv("ORION_IDENTITY_LISTEN_ADDR", "127.0.0.1:0")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")

	store := &fakeStore{Store: memory.NewStore()}
	consumed := make(chan struct{})
	client := &fakeAuditClient{consume: func(context.Context, string, func(*nats.Msg) error) error {
		close(consumed)
		return nil
	}}
	connector := func(string) (auditClient, error) { return client, nil }

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := run(ctx, testLogger(), fakeOpener(store, nil), connector); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !client.streamsCalled {
		t.Fatal("default streams were not ensured")
	}
	select {
	case <-consumed:
	case <-time.After(5 * time.Second):
		t.Fatal("audit consumer was not started")
	}
}

func TestStartAuditConsumerHandlesMessages(t *testing.T) {
	ctx := context.Background()
	store := &fakeStore{Store: memory.NewStore()}
	client := &fakeAuditClient{consume: func(_ context.Context, subject string, handler func(*nats.Msg) error) error {
		if subject != "orion.event.>" {
			t.Fatalf("subject = %q", subject)
		}
		if err := handler(&nats.Msg{Subject: "orion.event.image", Data: []byte(`{"event_type":"image.uploaded"}`)}); err != nil {
			t.Fatal(err)
		}
		return nil
	}}

	startAuditConsumer(ctx, store, client, testLogger())
	if len(store.appended) != 1 || store.appended[0].Operation != "image.uploaded" {
		t.Fatalf("appended = %#v", store.appended)
	}
}

func TestStartAuditConsumerLogsFailure(t *testing.T) {
	client := &fakeAuditClient{consume: func(context.Context, string, func(*nats.Msg) error) error {
		return errors.New("consume failed")
	}}
	startAuditConsumer(context.Background(), &fakeStore{Store: memory.NewStore()}, client, testLogger())
}

func TestMainExitShutsDownOnSignal(t *testing.T) {
	t.Setenv("ORION_NATS_URL", "")
	t.Setenv("ORION_IDENTITY_LISTEN_ADDR", "127.0.0.1:0")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")

	opened := make(chan struct{})
	open := func(context.Context, *slog.Logger) (identityStore, error) {
		close(opened)
		return &fakeStore{Store: memory.NewStore()}, nil
	}
	connect := func(string) (auditClient, error) { return nil, errors.New("unexpected connect") }

	done := make(chan int, 1)
	go func() {
		done <- mainExit(open, connect)
	}()

	select {
	case <-opened:
	case <-time.After(5 * time.Second):
		t.Fatal("service did not start")
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("mainExit did not return after SIGTERM")
	}
}

func TestMainExitReportsStartupFailure(t *testing.T) {
	t.Setenv("ORION_NATS_URL", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")

	open := func(context.Context, *slog.Logger) (identityStore, error) {
		return nil, errors.New("open failed")
	}
	connect := func(string) (auditClient, error) { return nil, errors.New("unexpected connect") }

	if code := mainExit(open, connect); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
}

func TestAuditHandlerErrors(t *testing.T) {
	ctx := context.Background()

	store := &fakeStore{Store: memory.NewStore()}
	handler := auditHandler(ctx, store)
	if err := handler(&nats.Msg{Data: []byte("{")}); err == nil {
		t.Fatal("invalid payload must fail")
	}

	store.appendErr = errors.New("append failed")
	if err := handler(&nats.Msg{Data: []byte(`{}`)}); err == nil {
		t.Fatal("append failure must be returned")
	}
}

func TestAuditRecord(t *testing.T) {
	t.Run("full envelope", func(t *testing.T) {
		payload := []byte(`{
			"event_type":"image.uploaded",
			"resource_type":"image",
			"resource_id":"img_1",
			"project_id":"proj_1",
			"request_id":"req_top",
			"operation_id":"op_1",
			"task":{"requested_by":"usr_1","request_id":"req_task","target_ref":"img_task"}
		}`)
		record, err := auditRecord("orion.event.image", payload)
		if err != nil {
			t.Fatal(err)
		}
		if record.Operation != "image.uploaded" || record.ResourceType != "image" || record.ResourceID != "img_1" {
			t.Fatalf("record = %#v", record)
		}
		if record.ProjectID != "proj_1" || record.OperationID != "op_1" || record.Result != "accepted" {
			t.Fatalf("record = %#v", record)
		}
		if record.ActorID != "usr_1" {
			t.Fatalf("actor = %q", record.ActorID)
		}
		if record.RequestID != "req_task" {
			t.Fatalf("request id = %q, want task request id", record.RequestID)
		}
		if string(record.Metadata) != string(payload) {
			t.Fatalf("metadata = %q", record.Metadata)
		}
	})

	t.Run("fallbacks", func(t *testing.T) {
		payload := []byte(`{"operation_id":"op_2","task":{"target_ref":"img_target"}}`)
		record, err := auditRecord("orion.event.default", payload)
		if err != nil {
			t.Fatal(err)
		}
		if record.Operation != "orion.event.default" {
			t.Fatalf("operation = %q", record.Operation)
		}
		if record.ResourceType != "event" {
			t.Fatalf("resource type = %q", record.ResourceType)
		}
		if record.ResourceID != "op_2" {
			t.Fatalf("resource id = %q", record.ResourceID)
		}
		if record.RequestID != "" || record.ActorID != "" {
			t.Fatalf("record = %#v", record)
		}
	})

	t.Run("task target fallback", func(t *testing.T) {
		record, err := auditRecord("orion.event.default", []byte(`{"task":{"target_ref":"img_target"}}`))
		if err != nil {
			t.Fatal(err)
		}
		if record.ResourceID != "img_target" {
			t.Fatalf("resource id = %q, want task target", record.ResourceID)
		}
	})

	t.Run("invalid json", func(t *testing.T) {
		if _, err := auditRecord("orion.event", []byte("{")); err == nil {
			t.Fatal("invalid JSON must fail")
		}
	})
}

func TestStringField(t *testing.T) {
	values := map[string]any{"present": "value", "blank": "  ", "number": 7}

	if got := stringField(values, "present", "fallback"); got != "value" {
		t.Fatalf("present = %q", got)
	}
	if got := stringField(values, "blank", "fallback"); got != "fallback" {
		t.Fatalf("blank = %q", got)
	}
	if got := stringField(values, "number", "fallback"); got != "fallback" {
		t.Fatalf("number = %q", got)
	}
	if got := stringField(values, "missing", "fallback"); got != "fallback" {
		t.Fatalf("missing = %q", got)
	}
}
