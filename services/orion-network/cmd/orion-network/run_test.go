package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/horizon/orion/libs/go/kit/events"
	"github.com/horizon/orion/libs/go/kit/natsx"
	"github.com/horizon/orion/services/orion-network/internal/ports"
)

var errRunDependency = errors.New("dependency failure")

type fakeObservability struct {
	metrics   http.Handler
	wrap      func(http.Handler) http.Handler
	shutdowns int
}

func (o *fakeObservability) MetricsHandler() http.Handler { return o.metrics }

func (o *fakeObservability) WrapHTTP(next http.Handler) http.Handler {
	if o.wrap != nil {
		return o.wrap(next)
	}
	return next
}

func (o *fakeObservability) Shutdown(context.Context) error {
	o.shutdowns++
	return nil
}

type fakeDatabase struct {
	store      ports.NetworkStore
	storeErr   error
	manager    idempotencyAPI
	managerErr error
}

func (d fakeDatabase) Store(context.Context) (ports.NetworkStore, error) {
	return d.store, d.storeErr
}

func (d fakeDatabase) Idempotency() (idempotencyAPI, error) {
	return d.manager, d.managerErr
}

type fakeIdempotency struct {
	initErr error
}

func (f *fakeIdempotency) InitSchema(context.Context) error { return f.initErr }

func (f *fakeIdempotency) CheckAndMark(context.Context, string, string, string) (bool, error) {
	return false, nil
}

type fakePublisher struct{}

func (fakePublisher) PublishTask(context.Context, events.TaskEvent) error { return nil }

func (fakePublisher) PublishResource(context.Context, events.ResourceEvent) error { return nil }

type fakeNATSRuntime struct {
	ensureErr error
	closed    int
}

func (n *fakeNATSRuntime) EnsureDefaultStreams(context.Context) error { return n.ensureErr }

func (n *fakeNATSRuntime) Close() { n.closed++ }

type fakeSubscriber struct {
	started chan struct{}
	err     error
}

func (s *fakeSubscriber) SubscribeCommand(context.Context, string, natsx.CommandHandler, ...natsx.SubscribeOption) error {
	if s.started != nil {
		select {
		case s.started <- struct{}{}:
		default:
		}
	}
	return s.err
}

type logSink struct {
	mu      sync.Mutex
	entries []string
}

func (s *logSink) add(message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append(s.entries, message)
}

func (s *logSink) has(message string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entry := range s.entries {
		if entry == message {
			return true
		}
	}
	return false
}

type logSinkHandler struct {
	sink *logSink
}

func (h logSinkHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h logSinkHandler) Handle(_ context.Context, record slog.Record) error {
	h.sink.add(record.Message)
	return nil
}

func (h logSinkHandler) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h logSinkHandler) WithGroup(string) slog.Handler { return h }

func testLogger() (*slog.Logger, *logSink) {
	sink := &logSink{}
	return slog.New(logSinkHandler{sink: sink}), sink
}

type fakeDeps struct {
	obs          observabilityRuntime
	obsErr       error
	db           database
	dbErr        error
	publisher    events.Publisher
	publisherErr error
	nats         natsRuntime
	natsErr      error
	subscriber   commandSubscriber
	driver       ports.Driver
}

func (f *fakeDeps) dependencies() dependencies {
	obs := f.obs
	if obs == nil {
		obs = &fakeObservability{metrics: http.NotFoundHandler()}
	}
	db := f.db
	if db == nil {
		db = fakeDatabase{store: newMemoryNetworkStore(), manager: &fakeIdempotency{}}
	}
	publisher := f.publisher
	if publisher == nil {
		publisher = fakePublisher{}
	}
	natsClient := f.nats
	if natsClient == nil {
		natsClient = &fakeNATSRuntime{}
	}
	subscriber := f.subscriber
	if subscriber == nil {
		subscriber = &fakeSubscriber{}
	}
	driver := f.driver
	if driver == nil {
		driver = commandDriver{}
	}
	return dependencies{
		newObservability: func(context.Context, string) (observabilityRuntime, error) {
			return obs, f.obsErr
		},
		connectDatabase: func(context.Context, string) (database, error) {
			return db, f.dbErr
		},
		newPublisher: func(string) (events.Publisher, error) {
			return publisher, f.publisherErr
		},
		newNATS: func(string) (natsRuntime, error) {
			return natsClient, f.natsErr
		},
		newSubscriber: func(natsRuntime) commandSubscriber {
			return subscriber
		},
		newDriver: func(string) ports.Driver {
			return driver
		},
	}
}

func TestLoadConfig(t *testing.T) {
	t.Setenv("ORION_DB_DSN", "postgres://db")
	t.Setenv("ORION_NATS_URL", "nats://nats")
	t.Setenv("ORION_NETWORK_LISTEN_ADDR", "127.0.0.1:9999")
	t.Setenv("ORION_NETWORK_OVN_NB_DB", "unix:/ovn.sock")
	t.Setenv("ORION_NETWORK_RECONCILE_INTERVAL", "30s")

	cfg := loadConfig()
	if cfg.dsn != "postgres://db" || cfg.natsURL != "nats://nats" || cfg.listenAddr != "127.0.0.1:9999" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if cfg.ovnNBDB != "unix:/ovn.sock" || cfg.reconcileInterval != 30*time.Second {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestRunServesAndShutsDown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	logger, logs := testLogger()
	obs := &fakeObservability{metrics: http.NotFoundHandler()}
	publisher := fakePublisher{}
	natsClient := &fakeNATSRuntime{}
	subscriber := &fakeSubscriber{started: make(chan struct{}, 1)}
	deps := &fakeDeps{
		obs:        obs,
		publisher:  publisher,
		nats:       natsClient,
		subscriber: subscriber,
	}
	address := "127.0.0.1:" + itoa(freePort(t))
	cfg := runtimeConfig{dsn: "postgres://db", natsURL: "nats://nats", listenAddr: address}

	done := make(chan error, 1)
	go func() {
		done <- run(ctx, logger, cfg, deps.dependencies())
	}()

	waitForHealth(t, "http://"+address+"/healthz")

	select {
	case <-subscriber.started:
	case <-time.After(2 * time.Second):
		t.Fatalf("command subscriber was not started")
	}

	resp, err := http.Get("http://" + address + "/v1/networks/")
	if err != nil {
		t.Fatalf("list networks: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected networks status 200, got %d", resp.StatusCode)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run returned error: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("run did not shut down")
	}

	if obs.shutdowns != 1 {
		t.Fatalf("expected one observability shutdown, got %d", obs.shutdowns)
	}
	if natsClient.closed != 1 {
		t.Fatalf("expected one NATS close, got %d", natsClient.closed)
	}
	if !logs.has("using postgres store") || !logs.has("starting orion-network") {
		t.Fatalf("expected startup logs, got %+v", logs.entries)
	}
	if !logs.has("shutdown signal received, draining...") {
		t.Fatalf("expected shutdown log, got %+v", logs.entries)
	}
}

func TestRunFailsBeforeServing(t *testing.T) {
	storeErr := fakeDatabase{storeErr: errRunDependency, manager: &fakeIdempotency{}}
	schemaErr := fakeDatabase{store: newMemoryNetworkStore(), manager: &fakeIdempotency{initErr: errRunDependency}}

	cases := []struct {
		name      string
		deps      *fakeDeps
		cfg       runtimeConfig
		wantError error
		wantLog   string
	}{
		{
			name:      "observability",
			deps:      &fakeDeps{obsErr: errRunDependency},
			cfg:       runtimeConfig{dsn: "postgres://db", natsURL: "nats://nats"},
			wantError: errRunDependency,
			wantLog:   "observability init failed",
		},
		{
			name:      "missing dsn",
			deps:      &fakeDeps{},
			cfg:       runtimeConfig{},
			wantError: errors.New("ORION_DB_DSN is required"),
			wantLog:   "ORION_DB_DSN is required",
		},
		{
			name:      "connect",
			deps:      &fakeDeps{dbErr: errRunDependency},
			cfg:       runtimeConfig{dsn: "postgres://db"},
			wantError: errRunDependency,
			wantLog:   "postgres connect failed",
		},
		{
			name:      "store",
			deps:      &fakeDeps{db: storeErr},
			cfg:       runtimeConfig{dsn: "postgres://db"},
			wantError: errRunDependency,
			wantLog:   "postgres migrate failed",
		},
		{
			name:      "idempotency manager",
			deps:      &fakeDeps{db: fakeDatabase{store: newMemoryNetworkStore(), managerErr: errRunDependency}},
			cfg:       runtimeConfig{dsn: "postgres://db"},
			wantError: errRunDependency,
			wantLog:   "idempotency manager config failed",
		},
		{
			name:      "idempotency schema",
			deps:      &fakeDeps{db: schemaErr},
			cfg:       runtimeConfig{dsn: "postgres://db"},
			wantError: errRunDependency,
			wantLog:   "idempotency schema init failed",
		},
		{
			name:      "missing nats url",
			deps:      &fakeDeps{},
			cfg:       runtimeConfig{dsn: "postgres://db"},
			wantError: errors.New("ORION_NATS_URL is required"),
			wantLog:   "ORION_NATS_URL is required",
		},
		{
			name:      "publisher",
			deps:      &fakeDeps{publisherErr: errRunDependency},
			cfg:       runtimeConfig{dsn: "postgres://db", natsURL: "nats://nats"},
			wantError: errRunDependency,
			wantLog:   "nats connect failed",
		},
		{
			name:      "nats",
			deps:      &fakeDeps{natsErr: errRunDependency},
			cfg:       runtimeConfig{dsn: "postgres://db", natsURL: "nats://nats"},
			wantError: errRunDependency,
			wantLog:   "nats jetstream connect failed",
		},
		{
			name:      "ensure streams",
			deps:      &fakeDeps{nats: &fakeNATSRuntime{ensureErr: errRunDependency}},
			cfg:       runtimeConfig{dsn: "postgres://db", natsURL: "nats://nats"},
			wantError: errRunDependency,
			wantLog:   "ensure streams failed",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			logger, logs := testLogger()
			err := run(context.Background(), logger, testCase.cfg, testCase.deps.dependencies())
			if err == nil {
				t.Fatalf("expected error")
			}
			if !strings.Contains(err.Error(), testCase.wantError.Error()) {
				t.Fatalf("unexpected error: %v", err)
			}
			if !logs.has(testCase.wantLog) {
				t.Fatalf("expected log %q, got %+v", testCase.wantLog, logs.entries)
			}
			if obs, ok := testCase.deps.depsObservability(); ok && obs.shutdowns != 1 {
				t.Fatalf("expected observability shutdown on failure, got %d", obs.shutdowns)
			}
		})
	}
}

func (f *fakeDeps) depsObservability() (*fakeObservability, bool) {
	obs, ok := f.obs.(*fakeObservability)
	return obs, ok
}

func TestRunLogsServerFailure(t *testing.T) {
	logger, logs := testLogger()
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()

	cfg := runtimeConfig{dsn: "postgres://db", natsURL: "nats://nats", listenAddr: "127.0.0.1:70000"}
	if err := run(ctx, logger, cfg, (&fakeDeps{}).dependencies()); err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	if !logs.has("network server exited") {
		t.Fatalf("expected server error log, got %+v", logs.entries)
	}
}

func itoa(value int) string {
	return strconv.Itoa(value)
}

func TestDefaultDependenciesConstructComponents(t *testing.T) {
	deps := defaultDependencies()

	runtime, err := deps.newObservability(context.Background(), "orion-network")
	if err != nil {
		t.Fatalf("new observability: %v", err)
	}
	if err := runtime.Shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown observability: %v", err)
	}

	if driver := deps.newDriver("unix:/tmp/ovn.sock"); driver == nil {
		t.Fatalf("expected driver")
	}

	client := &natsx.Client{}
	subscriber := deps.newSubscriber(client)
	if subscriber == nil {
		t.Fatalf("expected command subscriber")
	}
}
