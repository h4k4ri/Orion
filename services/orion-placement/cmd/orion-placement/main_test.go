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

	placementv1 "github.com/horizon/orion/gen/go/placement/v1"
	"github.com/horizon/orion/libs/go/kit/natsx"
	"github.com/horizon/orion/services/orion-placement/internal/application"
	"github.com/horizon/orion/services/orion-placement/internal/domain"
	"github.com/horizon/orion/services/orion-placement/internal/ports"
	"google.golang.org/grpc"
)

func TestMemoryPlacementStoreSeedsLocalHost(t *testing.T) {
	store := newMemoryPlacementStore()
	host, err := store.GetHost(context.Background(), "host_local")
	if err != nil {
		t.Fatalf("GetHost: %v", err)
	}
	if host.CellID != "cell_local" || !host.Enabled || host.Inventory.VCPUsTotal != 8 {
		t.Fatalf("unexpected seeded host: %#v", host)
	}
	if _, err := store.GetHost(context.Background(), "missing"); !errors.Is(err, ports.ErrHostRecordNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}

func TestMemoryPlacementStoreHostLifecycle(t *testing.T) {
	store := newMemoryPlacementStore()
	ctx := context.Background()
	host := domain.Host{HostID: "host-a", CellID: "cell-a", Enabled: true, Traits: []string{"general"}, Generation: 1}
	if err := store.SaveHost(ctx, host); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	host.Traits[0] = "mutated"
	got, err := store.GetHost(ctx, "host-a")
	if err != nil || got.Traits[0] != "general" {
		t.Fatalf("expected cloned traits, got %#v (%v)", got, err)
	}
	hosts, err := store.ListHosts(ctx)
	if err != nil || len(hosts) != 2 {
		t.Fatalf("ListHosts: %v %#v", err, hosts)
	}
}

func TestMemoryPlacementStoreUpdateAllocation(t *testing.T) {
	store := newMemoryPlacementStore()
	ctx := context.Background()
	if err := store.SaveHost(ctx, domain.Host{HostID: "host-a", Generation: 3, Inventory: domain.Inventory{VCPUsTotal: 8}}); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}

	updated, err := store.UpdateAllocation(ctx, domain.AllocationUpdate{HostID: "host-a", ExpectedGen: 3, DeltaVCPUs: 2, DeltaMemoryMB: 1024, DeltaDiskGB: 5})
	if err != nil {
		t.Fatalf("UpdateAllocation: %v", err)
	}
	if updated.Generation != 4 || updated.Inventory.VCPUsAllocated != 2 || updated.Inventory.MemoryAllocatedMB != 1024 || updated.Inventory.DiskAllocatedGB != 5 {
		t.Fatalf("unexpected host: %#v", updated)
	}

	if _, err := store.UpdateAllocation(ctx, domain.AllocationUpdate{HostID: "host-a", ExpectedGen: 3}); !errors.Is(err, ports.ErrConcurrentUpdate) {
		t.Fatalf("expected concurrent update, got %v", err)
	}
	if _, err := store.UpdateAllocation(ctx, domain.AllocationUpdate{HostID: "missing", ExpectedGen: 1}); !errors.Is(err, ports.ErrHostRecordNotFound) {
		t.Fatalf("expected host not found, got %v", err)
	}
}

func TestMemoryPlacementStoreReservationStubs(t *testing.T) {
	store := newMemoryPlacementStore()
	ctx := context.Background()
	if err := store.CreateReservation(ctx, domain.Reservation{}); err != nil {
		t.Fatalf("CreateReservation: %v", err)
	}
	if _, err := store.GetReservation(ctx, "x"); err != nil {
		t.Fatalf("GetReservation: %v", err)
	}
	if err := store.DeleteReservation(ctx, "x"); err != nil {
		t.Fatalf("DeleteReservation: %v", err)
	}
	if err := store.DeleteReservationByHostAndProject(ctx, "h", "p"); err != nil {
		t.Fatalf("DeleteReservationByHostAndProject: %v", err)
	}
	if items, err := store.ListReservationsByProject(ctx, "p"); err != nil || items != nil {
		t.Fatalf("ListReservationsByProject: %v %#v", err, items)
	}
	if count, err := store.CountProjectInstancesOnHost(ctx, "h", "p"); err != nil || count != 0 {
		t.Fatalf("CountProjectInstancesOnHost: %v %d", err, count)
	}
	if count, err := store.CleanupExpiredReservations(ctx); err != nil || count != 0 {
		t.Fatalf("CleanupExpiredReservations: %v %d", err, count)
	}
}

func TestMemoryPlacementStoreResourceProviders(t *testing.T) {
	store := newMemoryPlacementStore()
	ctx := context.Background()

	root := domain.ResourceProvider{UUID: "root", Name: "root", RootProviderID: "root"}
	child := domain.ResourceProvider{UUID: "child", Name: "child", ParentProviderID: "root", RootProviderID: "root"}
	for _, provider := range []domain.ResourceProvider{root, child} {
		if err := store.SaveResourceProvider(ctx, provider); err != nil {
			t.Fatalf("SaveResourceProvider: %v", err)
		}
	}
	if got, err := store.GetResourceProvider(ctx, "child"); err != nil || got.ParentProviderID != "root" {
		t.Fatalf("GetResourceProvider: %v %#v", err, got)
	}
	if _, err := store.GetResourceProvider(ctx, "missing"); !errors.Is(err, ports.ErrResourceProviderNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
	if items, err := store.ListResourceProviders(ctx, "root"); err != nil || len(items) != 2 {
		t.Fatalf("ListResourceProviders: %v %#v", err, items)
	}
	if items, err := store.ListResourceProviders(ctx, ""); err != nil || len(items) != 2 {
		t.Fatalf("ListResourceProviders all: %v %#v", err, items)
	}
	if err := store.DeleteResourceProvider(ctx, "child"); err != nil {
		t.Fatalf("DeleteResourceProvider: %v", err)
	}
	if _, err := store.GetResourceProvider(ctx, "child"); !errors.Is(err, ports.ErrResourceProviderNotFound) {
		t.Fatalf("expected not found after delete, got %v", err)
	}
}

func TestPlacementWeightsDefaultsAndOverrides(t *testing.T) {
	t.Setenv("ORION_PLACEMENT_WEIGHT_VCPU", "")
	t.Setenv("ORION_PLACEMENT_WEIGHT_MEMORY", "")
	t.Setenv("ORION_PLACEMENT_WEIGHT_DISK", "")
	weights := placementWeights()
	if weights.VCPUs != 1 || weights.Memory != 1.0/1024.0 || weights.Disk != 1 {
		t.Fatalf("unexpected defaults: %#v", weights)
	}

	t.Setenv("ORION_PLACEMENT_WEIGHT_VCPU", "2")
	t.Setenv("ORION_PLACEMENT_WEIGHT_MEMORY", "0.5")
	t.Setenv("ORION_PLACEMENT_WEIGHT_DISK", "3")
	weights = placementWeights()
	if weights.VCPUs != 2 || weights.Memory != 0.5 || weights.Disk != 3 {
		t.Fatalf("unexpected overrides: %#v", weights)
	}
}

func TestEnvFloatFallbacks(t *testing.T) {
	t.Setenv("ORION_TEST_FLOAT", "not-a-number")
	if got := envFloat("ORION_TEST_FLOAT", 1.5); got != 1.5 {
		t.Fatalf("expected fallback for invalid value, got %v", got)
	}
	t.Setenv("ORION_TEST_FLOAT", "0")
	if got := envFloat("ORION_TEST_FLOAT", 2.5); got != 2.5 {
		t.Fatalf("expected fallback for non-positive value, got %v", got)
	}
	t.Setenv("ORION_TEST_FLOAT", "4.25")
	if got := envFloat("ORION_TEST_FLOAT", 1); got != 4.25 {
		t.Fatalf("expected parsed value, got %v", got)
	}
}

type fakeObs struct{}

func (fakeObs) MetricsHandler() http.Handler            { return http.NotFoundHandler() }
func (fakeObs) WrapHTTP(next http.Handler) http.Handler { return next }
func (fakeObs) Shutdown(context.Context) error          { return nil }

type fakeDB struct{}

func (fakeDB) Close() {}

type fakeIdempotency struct{ initErr error }

func (f fakeIdempotency) InitSchema(context.Context) error { return f.initErr }
func (f fakeIdempotency) CheckAndMark(context.Context, string, string, string) (bool, error) {
	return false, nil
}

type fakeNATS struct {
	ensureErr error
}

func (f fakeNATS) EnsureDefaultStreams(context.Context) error { return f.ensureErr }
func (f fakeNATS) Close()                                     {}

type fakeSubscriber struct {
	called chan struct{}
}

func (f *fakeSubscriber) SubscribeCommand(_ context.Context, _ string, handler natsx.CommandHandler, _ ...natsx.SubscribeOption) error {
	if f.called != nil {
		_ = handler("subject", []byte(`{"message_id":"m","action":"unknown"}`), nil)
		close(f.called)
	}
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
	return http.ErrServerClosed
}
func (f *fakeHTTP) Shutdown(context.Context) error {
	if f.shutdown != nil {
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

func healthyRuntime(server *fakeHTTP, grpcRuntime *fakeGRPC) runtime {
	return runtime{
		newObservability: func(context.Context, string) (observabilityRuntime, error) { return fakeObs{}, nil },
		connectDatabase:  func(context.Context, string) (placementDatabase, error) { return fakeDB{}, nil },
		newStore: func(context.Context, placementDatabase) (placementStore, error) {
			return newMemoryPlacementStore(), nil
		},
		newIdempotency: func(placementDatabase) (idempotencyRuntime, error) { return fakeIdempotency{}, nil },
		newNATS:        func(string) (natsRuntime, error) { return fakeNATS{}, nil },
		newSubscriber:  func(natsRuntime) commandSubscriber { return &fakeSubscriber{} },
		newGRPCServer:  func() grpcServer { return grpcRuntime },
		newGRPCService: func(*application.Service) placementv1.PlacementServiceServer { return nil },
		listen:         func(string, string) (net.Listener, error) { return fakeListener{}, nil },
		newHTTPServer:  func(string, http.Handler) httpServer { return server },
	}
}

func TestRunServesAndShutsDown(t *testing.T) {
	configureEnv(t)
	server := &fakeHTTP{started: make(chan struct{}), shutdown: make(chan struct{})}
	grpcServer := &fakeGRPC{served: make(chan struct{}), stopped: make(chan struct{})}
	sub := &fakeSubscriber{called: make(chan struct{})}
	rt := healthyRuntime(server, grpcServer)
	rt.newSubscriber = func(natsRuntime) commandSubscriber { return sub }

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, discardLogger(), rt) }()

	for name, signal := range map[string]chan struct{}{"http": server.started, "grpc": grpcServer.served, "subscriber": sub.called} {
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
	case <-server.shutdown:
	case <-time.After(5 * time.Second):
		t.Fatal("HTTP server was not shut down")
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
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, discardLogger(), healthyRuntime(server, grpcServer)) }()
	<-server.started
	<-grpcServer.served
	cancel()
	<-server.shutdown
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
			rt.connectDatabase = func(context.Context, string) (placementDatabase, error) {
				return nil, errors.New("db down")
			}
		}},
		{"store", func(_ *testing.T, rt *runtime) {
			rt.newStore = func(context.Context, placementDatabase) (placementStore, error) {
				return nil, errors.New("migrate failed")
			}
		}},
		{"idempotency", func(_ *testing.T, rt *runtime) {
			rt.newIdempotency = func(placementDatabase) (idempotencyRuntime, error) {
				return nil, errors.New("config failed")
			}
		}},
		{"idempotency schema", func(_ *testing.T, rt *runtime) {
			rt.newIdempotency = func(placementDatabase) (idempotencyRuntime, error) {
				return fakeIdempotency{initErr: errors.New("schema failed")}, nil
			}
		}},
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
			server := &fakeHTTP{}
			rt := healthyRuntime(server, &fakeGRPC{})
			tc.setup(t, &rt)
			if err := run(context.Background(), discardLogger(), rt); err == nil {
				t.Fatal("expected run to fail")
			}
		})
	}
}
