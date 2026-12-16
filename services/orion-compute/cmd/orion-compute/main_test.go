package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/horizon/orion/libs/go/kit/compute"
	"github.com/horizon/orion/libs/go/kit/events"
	"github.com/horizon/orion/libs/go/kit/image"
	networkkit "github.com/horizon/orion/libs/go/kit/network"
	"github.com/horizon/orion/libs/go/kit/task"
	volumekit "github.com/horizon/orion/libs/go/kit/volume"
	"github.com/horizon/orion/services/orion-compute/internal/adapters/nats"
	operationclient "github.com/horizon/orion/services/orion-compute/internal/adapters/operationclient"
	"github.com/horizon/orion/services/orion-compute/internal/application"
	"github.com/horizon/orion/services/orion-compute/internal/ports"
	"github.com/jackc/pgx/v5/pgxpool"
)

type testStore struct {
	mu        sync.Mutex
	servers   map[string]compute.Server
	tasks     map[string]task.Task
	listErr   error
	listItems []compute.Server
	saveErr   error
}

func newTestStore() *testStore {
	return &testStore{servers: map[string]compute.Server{}, tasks: map[string]task.Task{}}
}

func (s *testStore) SaveServer(_ context.Context, server compute.Server) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saveErr != nil {
		return s.saveErr
	}
	s.servers[server.ID] = server
	return nil
}

func (s *testStore) GetServer(_ context.Context, id string) (compute.Server, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	server, ok := s.servers[id]
	if !ok {
		return compute.Server{}, ports.ErrServerNotFound
	}
	return server, nil
}

func (s *testStore) ListServers(context.Context) ([]compute.Server, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listErr != nil {
		return nil, s.listErr
	}
	if s.listItems != nil {
		return s.listItems, nil
	}
	items := make([]compute.Server, 0, len(s.servers))
	for _, server := range s.servers {
		items = append(items, server)
	}
	return items, nil
}

func (s *testStore) DeleteServer(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.servers, id)
	return nil
}

func (s *testStore) CreateTaskIfAbsent(_ context.Context, t task.Task) (task.Task, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks[t.ID] = t
	return t, true, nil
}

func (s *testStore) SaveTask(_ context.Context, t task.Task) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks[t.ID] = t
	return nil
}

func (s *testStore) GetTask(_ context.Context, id string) (task.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return task.Task{}, ports.ErrTaskNotFound
	}
	return t, nil
}

func (s *testStore) GetTaskByRequest(_ context.Context, kind, requestID string) (task.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.tasks {
		if t.Kind == kind && t.RequestID == requestID {
			return t, nil
		}
	}
	return task.Task{}, ports.ErrTaskNotFound
}

type testExecutor struct {
	observations map[string]ports.ServerObservation
	observeErrs  map[string]error
}

func (e *testExecutor) BuildServer(context.Context, compute.Server, image.Image, []networkkit.Port, int, int, int) (compute.Server, error) {
	return compute.Server{}, nil
}

func (e *testExecutor) DeleteServer(context.Context, compute.Server) error { return nil }

func (e *testExecutor) AttachVolume(context.Context, compute.Server, volumekit.Volume) error {
	return nil
}

func (e *testExecutor) DetachVolume(context.Context, compute.Server, volumekit.Volume) error {
	return nil
}

func (e *testExecutor) ObserveServer(_ context.Context, server compute.Server) (ports.ServerObservation, error) {
	if err, ok := e.observeErrs[server.ID]; ok {
		return ports.ServerObservation{}, err
	}
	return e.observations[server.ID], nil
}

type testEventPublisher struct{}

func (testEventPublisher) PublishTask(context.Context, events.TaskEvent) error { return nil }
func (testEventPublisher) PublishResource(context.Context, events.ResourceEvent) error {
	return nil
}

type testObservability struct {
	shutdowns int32
}

func (o *testObservability) MetricsHandler() http.Handler { return http.NotFoundHandler() }
func (o *testObservability) WrapHTTP(handler http.Handler) http.Handler {
	return handler
}
func (o *testObservability) Shutdown(context.Context) error {
	atomic.AddInt32(&o.shutdowns, 1)
	return nil
}

type testNATS struct {
	ensureErr error
	closes    int32
}

func (n *testNATS) EnsureDefaultStreams(context.Context) error { return n.ensureErr }
func (n *testNATS) CommandPublisher() *nats.CommandPublisher   { return nil }
func (n *testNATS) Close()                                     { atomic.AddInt32(&n.closes, 1) }

type testOperationClient struct {
	closes int32
}

func (c *testOperationClient) CreateOperation(context.Context, operationclient.CreateOperationRequest) (operationclient.OperationResponse, error) {
	return operationclient.OperationResponse{ID: "op-1"}, nil
}

func (c *testOperationClient) TransitionOperation(context.Context, string, string, string, []byte) error {
	return nil
}

func (c *testOperationClient) FailOperation(context.Context, string, string) error { return nil }
func (c *testOperationClient) Close() error {
	atomic.AddInt32(&c.closes, 1)
	return nil
}

type testHTTPServer struct {
	listenFn       func() error
	listenErr      error
	shutdownErr    error
	started        chan struct{}
	shutdownCalled chan struct{}
}

func (s *testHTTPServer) ListenAndServe() error {
	if s.started != nil {
		select {
		case s.started <- struct{}{}:
		default:
		}
	}
	if s.listenFn != nil {
		return s.listenFn()
	}
	return s.listenErr
}

func (s *testHTTPServer) Shutdown(context.Context) error {
	if s.shutdownCalled != nil {
		select {
		case s.shutdownCalled <- struct{}{}:
		default:
		}
	}
	return s.shutdownErr
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func unsetEnv(t *testing.T, key string) {
	t.Helper()
	old, ok := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatalf("unset %s: %v", key, err)
	}
	t.Cleanup(func() {
		if ok {
			_ = os.Setenv(key, old)
			return
		}
		_ = os.Unsetenv(key)
	})
}

func runDepsWith(store ports.Store, obs *testObservability, natsConn *testNATS, publisher events.Publisher, op *testOperationClient, server *testHTTPServer) runDeps {
	return runDeps{
		newObservability: func(context.Context, string) (observabilityRuntime, error) {
			return obs, nil
		},
		connectPostgres: func(context.Context, string) (*pgxpool.Pool, error) {
			return nil, nil
		},
		newStore: func(context.Context, *pgxpool.Pool) (ports.Store, error) {
			return store, nil
		},
		newNATS: func(string) (natsRuntime, error) {
			return natsConn, nil
		},
		newEventPublisher: func(string) (events.Publisher, func(), error) {
			return publisher, func() {}, nil
		},
		newOperationClient: func(string) operationClient {
			return op
		},
		newServer: func(string, http.Handler) httpServer {
			return server
		},
	}
}

func setRequiredEnv(t *testing.T) {
	t.Helper()
	t.Setenv("ORION_DB_DSN", "postgres://test")
	t.Setenv("ORION_NATS_URL", "nats://test")
	t.Setenv("ORION_COMPUTE_RECONCILE_INTERVAL", "0s")
}

func TestRunSuccess(t *testing.T) {
	setRequiredEnv(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	obs := &testObservability{}
	natsRuntime := &testNATS{}
	op := &testOperationClient{}
	server := &testHTTPServer{
		started:        make(chan struct{}, 1),
		shutdownCalled: make(chan struct{}, 1),
		shutdownErr:    errors.New("drain failed"),
		listenFn: func() error {
			<-ctx.Done()
			return http.ErrServerClosed
		},
	}
	deps := runDepsWith(newTestStore(), obs, natsRuntime, testEventPublisher{}, op, server)

	result := make(chan int, 1)
	go func() {
		result <- run(ctx, testLogger(), deps)
	}()

	select {
	case <-server.started:
	case <-time.After(5 * time.Second):
		t.Fatal("server did not start")
	}
	cancel()

	select {
	case code := <-result:
		if code != 0 {
			t.Fatalf("unexpected exit code: %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not finish")
	}

	select {
	case <-server.shutdownCalled:
	case <-time.After(5 * time.Second):
		t.Fatal("server shutdown was not called")
	}
	if atomic.LoadInt32(&obs.shutdowns) != 1 {
		t.Fatalf("unexpected observability shutdowns: %d", obs.shutdowns)
	}
	if atomic.LoadInt32(&natsRuntime.closes) != 1 {
		t.Fatalf("unexpected nats closes: %d", natsRuntime.closes)
	}
	if atomic.LoadInt32(&op.closes) != 1 {
		t.Fatalf("unexpected operation client closes: %d", op.closes)
	}
}

func TestRunServerErrorDoesNotFail(t *testing.T) {
	setRequiredEnv(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	obs := &testObservability{}
	server := &testHTTPServer{listenErr: errors.New("serve failed")}
	deps := runDepsWith(newTestStore(), obs, &testNATS{}, testEventPublisher{}, &testOperationClient{}, server)

	if code := run(ctx, testLogger(), deps); code != 0 {
		t.Fatalf("unexpected exit code: %d", code)
	}
	cancel()
}

func TestRunStartupFailures(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, deps *runDeps)
		env    func(t *testing.T)
	}{
		{
			name: "observability",
			mutate: func(_ *testing.T, deps *runDeps) {
				deps.newObservability = func(context.Context, string) (observabilityRuntime, error) {
					return nil, errors.New("otel down")
				}
			},
		},
		{
			name: "missing dsn",
			env: func(t *testing.T) {
				unsetEnv(t, "ORION_DB_DSN")
			},
		},
		{
			name: "postgres connect",
			mutate: func(_ *testing.T, deps *runDeps) {
				deps.connectPostgres = func(context.Context, string) (*pgxpool.Pool, error) {
					return nil, errors.New("connect failed")
				}
			},
		},
		{
			name: "store migration",
			mutate: func(_ *testing.T, deps *runDeps) {
				deps.newStore = func(context.Context, *pgxpool.Pool) (ports.Store, error) {
					return nil, errors.New("migrate failed")
				}
			},
		},
		{
			name: "missing nats",
			env: func(t *testing.T) {
				unsetEnv(t, "ORION_NATS_URL")
			},
		},
		{
			name: "nats connect",
			mutate: func(_ *testing.T, deps *runDeps) {
				deps.newNATS = func(string) (natsRuntime, error) {
					return nil, errors.New("nats down")
				}
			},
		},
		{
			name: "nats streams",
			mutate: func(_ *testing.T, deps *runDeps) {
				deps.newNATS = func(string) (natsRuntime, error) {
					return &testNATS{ensureErr: errors.New("streams failed")}, nil
				}
			},
		},
		{
			name: "event publisher",
			mutate: func(_ *testing.T, deps *runDeps) {
				deps.newEventPublisher = func(string) (events.Publisher, func(), error) {
					return nil, nil, errors.New("events down")
				}
			},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			setRequiredEnv(t)
			if tt.env != nil {
				tt.env(t)
			}

			deps := runDepsWith(newTestStore(), &testObservability{}, &testNATS{}, testEventPublisher{}, &testOperationClient{}, &testHTTPServer{})
			if tt.mutate != nil {
				tt.mutate(t, &deps)
			}
			if code := run(context.Background(), testLogger(), deps); code != 1 {
				t.Fatalf("unexpected exit code: %d", code)
			}
		})
	}
}

func TestNodeAgentGRPCAddr(t *testing.T) {
	t.Run("explicit grpc address", func(t *testing.T) {
		unsetEnv(t, "ORION_NODE_AGENT_URL")
		t.Setenv("ORION_NODE_AGENT_GRPC_ADDR", "explicit:6000")
		if got := nodeAgentGRPCAddr(); got != "explicit:6000" {
			t.Fatalf("unexpected address: %s", got)
		}
	})

	t.Run("legacy url host", func(t *testing.T) {
		unsetEnv(t, "ORION_NODE_AGENT_GRPC_ADDR")
		t.Setenv("ORION_NODE_AGENT_URL", "http://192.0.2.10:9999")
		if got := nodeAgentGRPCAddr(); got != "192.0.2.10:50051" {
			t.Fatalf("unexpected address: %s", got)
		}
	})

	t.Run("legacy value without host", func(t *testing.T) {
		unsetEnv(t, "ORION_NODE_AGENT_GRPC_ADDR")
		t.Setenv("ORION_NODE_AGENT_URL", "  agent-host  ")
		if got := nodeAgentGRPCAddr(); got != "agent-host" {
			t.Fatalf("unexpected address: %s", got)
		}
	})

	t.Run("default", func(t *testing.T) {
		unsetEnv(t, "ORION_NODE_AGENT_GRPC_ADDR")
		unsetEnv(t, "ORION_NODE_AGENT_URL")
		if got := nodeAgentGRPCAddr(); got != "localhost:50051" {
			t.Fatalf("unexpected address: %s", got)
		}
	})
}

type testReconcileLogger struct {
	infos  chan string
	errors chan string
}

func (l *testReconcileLogger) Info(msg string, _ ...any) {
	select {
	case l.infos <- msg:
	default:
	}
}

func (l *testReconcileLogger) Error(msg string, _ ...any) {
	select {
	case l.errors <- msg:
	default:
	}
}

func TestStartReconcileLoopDisabled(t *testing.T) {
	t.Parallel()

	logger := &testReconcileLogger{infos: make(chan string, 1), errors: make(chan string, 1)}
	startReconcileLoop(logger, application.NewService(newTestStore(), testEventPublisher{}, nil, nil, nil, nil, nil, nil, nil), context.Background(), 0)
	select {
	case msg := <-logger.infos:
		t.Fatalf("unexpected log: %s", msg)
	default:
	}
}

func TestStartReconcileLoopLogsErrors(t *testing.T) {
	t.Parallel()

	store := newTestStore()
	store.listErr = errors.New("list failed")
	service := application.NewService(store, testEventPublisher{}, nil, nil, nil, nil, nil, nil, nil)
	logger := &testReconcileLogger{infos: make(chan string, 1), errors: make(chan string, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startReconcileLoop(logger, service, ctx, 5*time.Millisecond)
	select {
	case msg := <-logger.errors:
		if msg != "compute reconcile failed" {
			t.Fatalf("unexpected log: %s", msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reconcile error was not logged")
	}
	cancel()
}

func TestStartReconcileLoopLogsApplied(t *testing.T) {
	t.Parallel()

	store := newTestStore()
	store.listItems = []compute.Server{{ID: "srv-1", Status: "active"}}
	executor := &testExecutor{observations: map[string]ports.ServerObservation{"srv-1": {Status: "stopped"}}, observeErrs: map[string]error{}}
	service := application.NewService(store, testEventPublisher{}, nil, nil, nil, nil, nil, nil, executor)
	logger := &testReconcileLogger{infos: make(chan string, 1), errors: make(chan string, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startReconcileLoop(logger, service, ctx, 5*time.Millisecond)
	select {
	case msg := <-logger.infos:
		if msg != "compute reconcile applied" {
			t.Fatalf("unexpected log: %s", msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reconcile success was not logged")
	}
	cancel()
}
