package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"

	operationv1 "github.com/horizon/orion/gen/go/operation/v1"
	"github.com/horizon/orion/libs/go/kit/natsx"
	"github.com/horizon/orion/services/orion-operation/internal/application"
	"github.com/horizon/orion/services/orion-operation/internal/domain"
	operationports "github.com/horizon/orion/services/orion-operation/internal/ports"
	"github.com/nats-io/nats.go"
	"google.golang.org/grpc"
)

type outboxStoreFake struct {
	leader      bool
	leaderErr   error
	listErr     error
	events      []operationports.OutboxEventRecord
	released    bool
	called      chan struct{}
	markFailed  int
	markPublish int
	markErr     error
}

func newOutboxStoreFake() *outboxStoreFake {
	return &outboxStoreFake{called: make(chan struct{}, 1)}
}

func (s *outboxStoreFake) signal() {
	select {
	case s.called <- struct{}{}:
	default:
	}
}

func (s *outboxStoreFake) TryAcquireOutboxLeader(context.Context) (operationports.LeaderRelease, bool, error) {
	if s.leaderErr != nil {
		s.signal()
		return nil, false, s.leaderErr
	}
	if !s.leader {
		s.signal()
		return func() {}, false, nil
	}
	return func() { s.released = true }, true, nil
}

func (s *outboxStoreFake) ListUnpublishedOutbox(context.Context, int) ([]operationports.OutboxEventRecord, error) {
	s.signal()
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.events, nil
}

func (s *outboxStoreFake) MarkOutboxPublished(context.Context, string) error {
	s.markPublish++
	return s.markErr
}

func (s *outboxStoreFake) MarkOutboxFailed(context.Context, operationports.OutboxEventRecord, string) error {
	s.markFailed++
	return s.markErr
}

type loggerFake struct {
	errors int
	infos  int
}

func (l *loggerFake) Info(string, ...any)  { l.infos++ }
func (l *loggerFake) Error(string, ...any) { l.errors++ }

func runOutboxTick(t *testing.T, store *outboxStoreFake, publisher outboxPublisher) *loggerFake {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	logger := &loggerFake{}
	done := make(chan struct{})
	go func() {
		startOutboxDispatcher(ctx, store, publisher, logger)
		close(done)
	}()

	select {
	case <-store.called:
		cancel()
	case <-time.After(5 * time.Second):
		t.Fatal("outbox dispatcher did not tick")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("outbox dispatcher did not stop")
	}
	return logger
}

func TestOutboxDispatcherReportsLeaderError(t *testing.T) {
	store := newOutboxStoreFake()
	store.leaderErr = errors.New("db down")
	logger := runOutboxTick(t, store, nil)
	if logger.errors == 0 {
		t.Fatal("expected leader error logged")
	}
}

func TestOutboxDispatcherSkipsWhenNotLeader(t *testing.T) {
	store := newOutboxStoreFake()
	logger := runOutboxTick(t, store, nil)
	if logger.errors != 0 {
		t.Fatalf("expected no errors, got %d", logger.errors)
	}
	if store.released {
		t.Fatal("must not release a lock it does not hold")
	}
}

func TestOutboxDispatcherReleasesOnPollError(t *testing.T) {
	store := newOutboxStoreFake()
	store.leader = true
	store.listErr = errors.New("db down")
	logger := runOutboxTick(t, store, nil)
	if logger.errors == 0 {
		t.Fatal("expected poll error logged")
	}
	if !store.released {
		t.Fatal("expected leader lock released after poll error")
	}
}

func TestOutboxDispatcherReleasesWhenIdle(t *testing.T) {
	store := newOutboxStoreFake()
	store.leader = true
	logger := runOutboxTick(t, store, nil)
	if logger.errors != 0 {
		t.Fatalf("expected no errors, got %d", logger.errors)
	}
	if !store.released {
		t.Fatal("expected leader lock released")
	}
}

type publisherFake struct {
	publishErr error
	published  int
}

func (p *publisherFake) PublishWithHeaders(_ context.Context, _ string, _ []byte, _ nats.Header, _ ...natsx.PublishOption) error {
	p.published++
	return p.publishErr
}

func TestOutboxDispatcherPublishesEvents(t *testing.T) {
	store := newOutboxStoreFake()
	store.leader = true
	store.events = []operationports.OutboxEventRecord{
		{OutboxEvent: operationports.OutboxEvent{ID: "obox-1", Subject: "orion.event.volume.created.v1", Payload: []byte(`{}`)}},
		{OutboxEvent: operationports.OutboxEvent{ID: "obox-2", Subject: "operation.succeeded", Payload: []byte(`{}`)}},
	}
	publisher := &publisherFake{}
	logger := runOutboxTick(t, store, publisher)
	if publisher.published != 2 {
		t.Fatalf("expected two publishes, got %d", publisher.published)
	}
	if store.markPublish != 2 {
		t.Fatalf("expected two publishes marked, got %d", store.markPublish)
	}
	if logger.errors != 0 {
		t.Fatalf("expected no errors, got %d", logger.errors)
	}
	if !store.released {
		t.Fatal("expected leader lock released")
	}
}

func TestOutboxDispatcherRecordsPublishFailure(t *testing.T) {
	store := newOutboxStoreFake()
	store.leader = true
	store.events = []operationports.OutboxEventRecord{{OutboxEvent: operationports.OutboxEvent{ID: "obox-1", Subject: "operation.succeeded"}}}
	publisher := &publisherFake{publishErr: errors.New("nats down")}
	logger := runOutboxTick(t, store, publisher)
	if store.markFailed != 1 {
		t.Fatalf("expected failure recorded, got %d", store.markFailed)
	}
	if logger.errors == 0 {
		t.Fatal("expected publish error logged")
	}
}

func TestOutboxDispatcherReportsMarkFailure(t *testing.T) {
	store := newOutboxStoreFake()
	store.leader = true
	store.markErr = errors.New("db down")
	store.events = []operationports.OutboxEventRecord{{OutboxEvent: operationports.OutboxEvent{ID: "obox-1", Subject: "orion.event.operation.succeeded.v1"}}}
	logger := runOutboxTick(t, store, &publisherFake{})
	if logger.errors == 0 {
		t.Fatal("expected mark error logged")
	}
}

type fakeObs struct{}

func (fakeObs) MetricsHandler() http.Handler            { return http.NotFoundHandler() }
func (fakeObs) WrapHTTP(next http.Handler) http.Handler { return next }
func (fakeObs) Shutdown(context.Context) error          { return nil }

type fakeDB struct{}

func (fakeDB) Close() {}

type fakeStore struct{}

func (fakeStore) CreateOperation(context.Context, domain.Operation) (bool, error) { return true, nil }
func (fakeStore) GetOperation(context.Context, string) (domain.Operation, error) {
	return domain.Operation{}, operationports.ErrOperationNotFound
}
func (fakeStore) UpdateOperation(context.Context, domain.Operation) error { return nil }
func (fakeStore) ListOperations(context.Context, string) ([]domain.Operation, error) {
	return nil, nil
}
func (fakeStore) AppendEvent(context.Context, domain.OperationEvent) error { return nil }
func (fakeStore) GetNextSequence(context.Context, string) (int64, error)   { return 1, nil }
func (fakeStore) GetEvents(context.Context, string) ([]domain.OperationEvent, error) {
	return nil, nil
}
func (fakeStore) InsertOutboxEvent(context.Context, operationports.OutboxEvent) error { return nil }
func (fakeStore) TransitionWithOutbox(context.Context, domain.Operation, domain.OperationEvent, operationports.OutboxEvent) error {
	return nil
}
func (fakeStore) ListUnpublishedOutbox(context.Context, int) ([]operationports.OutboxEventRecord, error) {
	return nil, nil
}
func (fakeStore) MarkOutboxPublished(context.Context, string) error { return nil }
func (fakeStore) MarkOutboxFailed(context.Context, operationports.OutboxEventRecord, string) error {
	return nil
}
func (fakeStore) TryAcquireOutboxLeader(context.Context) (operationports.LeaderRelease, bool, error) {
	return func() {}, false, nil
}

type fakeNATS struct{ ensureErr error }

func (f fakeNATS) EnsureDefaultStreams(context.Context) error { return f.ensureErr }
func (f fakeNATS) Close()                                     {}

type fakeEventStarter struct {
	started chan struct{}
	err     error
}

func (f *fakeEventStarter) Start(ctx context.Context) error {
	if f.started != nil {
		close(f.started)
	}
	if f.err != nil {
		return f.err
	}
	<-ctx.Done()
	return nil
}

type fakeAddr struct{}

func (fakeAddr) Network() string { return "fake" }
func (fakeAddr) String() string  { return "fake" }

type fakeListener struct{}

func (fakeListener) Accept() (net.Conn, error) { return nil, errors.New("closed") }
func (fakeListener) Close() error              { return nil }
func (fakeListener) Addr() net.Addr            { return fakeAddr{} }

type fakeGRPC struct {
	serveErr error
	served   chan struct{}
	stopped  chan struct{}
}

func (f *fakeGRPC) RegisterService(*grpc.ServiceDesc, any) {}
func (f *fakeGRPC) Serve(net.Listener) error {
	if f.served != nil {
		close(f.served)
	}
	if f.serveErr != nil {
		return f.serveErr
	}
	return nil
}
func (f *fakeGRPC) GracefulStop() {
	if f.stopped != nil {
		close(f.stopped)
	}
}

type fakeHTTP struct {
	listenErr error
	started   chan struct{}
	shutdown  chan struct{}
}

func (f *fakeHTTP) ListenAndServe() error {
	if f.started != nil {
		close(f.started)
	}
	if f.listenErr != nil {
		return f.listenErr
	}
	<-f.shutdown
	return http.ErrServerClosed
}
func (f *fakeHTTP) Shutdown(context.Context) error {
	select {
	case <-f.shutdown:
	default:
		close(f.shutdown)
	}
	return nil
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func configureEnv(t *testing.T) {
	t.Helper()
	t.Setenv("ORION_DB_DSN", "postgres://orion:orion@localhost/orion")
	t.Setenv("ORION_NATS_URL", "nats://localhost:4222")
	t.Setenv("ORION_TLS_CERT_FILE", "")
	t.Setenv("ORION_TLS_KEY_FILE", "")
	t.Setenv("ORION_TLS_CA_FILE", "")
}

func healthyRuntime(server *fakeHTTP, grpcRuntime *fakeGRPC, events *fakeEventStarter) runtime {
	return runtime{
		newObservability: func(context.Context, string) (observabilityRuntime, error) { return fakeObs{}, nil },
		connectDatabase:  func(context.Context, string) (operationDatabase, error) { return fakeDB{}, nil },
		newStore:         func(context.Context, operationDatabase) (operationStore, error) { return fakeStore{}, nil },
		newNATS:          func(string) (natsRuntime, error) { return fakeNATS{}, nil },
		newEventHandler:  func(*application.Service, natsRuntime) eventStarter { return events },
		newPublisher:     func(natsRuntime) outboxPublisher { return &publisherFake{} },
		newGRPCServer:    func() grpcServer { return grpcRuntime },
		newGRPCService: func(*application.Service) operationv1.OperationServiceServer {
			return nil
		},
		listen:        func(string, string) (net.Listener, error) { return fakeListener{}, nil },
		newHTTPServer: func(string, http.Handler) httpServer { return server },
		newHTTPHandler: func(*slog.Logger, *application.Service, operationDatabase) http.Handler {
			return http.NotFoundHandler()
		},
	}
}

func TestRunServesAndShutsDown(t *testing.T) {
	configureEnv(t)
	server := &fakeHTTP{started: make(chan struct{}), shutdown: make(chan struct{})}
	grpcServer := &fakeGRPC{served: make(chan struct{}), stopped: make(chan struct{})}
	events := &fakeEventStarter{started: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, discardLogger(), healthyRuntime(server, grpcServer, events)) }()

	for name, signal := range map[string]chan struct{}{"http": server.started, "grpc": grpcServer.served, "events": events.started} {
		select {
		case <-signal:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s did not start", name)
		}
	}
	cancel()
	select {
	case <-grpcServer.stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("gRPC server was not stopped")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not stop")
	}
}

func TestRunLogsServerFailures(t *testing.T) {
	configureEnv(t)
	server := &fakeHTTP{listenErr: errors.New("http down"), started: make(chan struct{}), shutdown: make(chan struct{})}
	grpcServer := &fakeGRPC{serveErr: errors.New("grpc down"), served: make(chan struct{}), stopped: make(chan struct{})}
	events := &fakeEventStarter{started: make(chan struct{}), err: errors.New("events down")}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx, discardLogger(), healthyRuntime(server, grpcServer, events)) }()
	<-server.started
	<-grpcServer.served
	<-events.started
	if err := <-done; err != nil {
		t.Fatalf("run: %v", err)
	}
}

func TestRunFailsFast(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*testing.T, *runtime)
	}{
		{"observability", func(_ *testing.T, rt *runtime) {
			rt.newObservability = func(context.Context, string) (observabilityRuntime, error) {
				return nil, errors.New("otel down")
			}
		}},
		{"missing dsn", func(t *testing.T, _ *runtime) { t.Setenv("ORION_DB_DSN", "") }},
		{"connect", func(_ *testing.T, rt *runtime) {
			rt.connectDatabase = func(context.Context, string) (operationDatabase, error) {
				return nil, errors.New("db down")
			}
		}},
		{"store", func(_ *testing.T, rt *runtime) {
			rt.newStore = func(context.Context, operationDatabase) (operationStore, error) {
				return nil, errors.New("migrate failed")
			}
		}},
		{"missing nats", func(t *testing.T, _ *runtime) { t.Setenv("ORION_NATS_URL", "") }},
		{"nats", func(_ *testing.T, rt *runtime) {
			rt.newNATS = func(string) (natsRuntime, error) { return nil, errors.New("nats down") }
		}},
		{"streams", func(_ *testing.T, rt *runtime) {
			rt.newNATS = func(string) (natsRuntime, error) { return fakeNATS{ensureErr: errors.New("streams")}, nil }
		}},
		{"listen", func(_ *testing.T, rt *runtime) {
			rt.listen = func(string, string) (net.Listener, error) { return nil, errors.New("listen failed") }
		}},
		{"tls", func(t *testing.T, rt *runtime) {
			t.Setenv("ORION_TLS_CERT_FILE", "/tmp/missing-cert")
			t.Setenv("ORION_TLS_KEY_FILE", "/tmp/missing-key")
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			configureEnv(t)
			server := &fakeHTTP{shutdown: make(chan struct{})}
			rt := healthyRuntime(server, &fakeGRPC{}, &fakeEventStarter{})
			tc.setup(t, &rt)
			if err := run(context.Background(), discardLogger(), rt); err == nil {
				t.Fatal("expected run to fail")
			}
		})
	}
}
