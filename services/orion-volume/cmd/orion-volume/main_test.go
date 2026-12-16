package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/horizon/orion/libs/go/kit/events"
	"github.com/horizon/orion/libs/go/kit/natsx"
	volumekit "github.com/horizon/orion/libs/go/kit/volume"
	"github.com/horizon/orion/services/orion-volume/internal/application"
	"github.com/horizon/orion/services/orion-volume/internal/ports"
)

func newMemoryStore() *memoryVolumeStore {
	return &memoryVolumeStore{items: map[string]volumekit.Volume{}}
}

func TestMemoryVolumeStoreRoundTrip(t *testing.T) {
	store := newMemoryStore()
	ctx := context.Background()
	now := time.Now().UTC()
	volume := volumekit.Volume{ID: "vol-1", ProjectID: "proj-1", Name: "data", SizeGB: 10, Status: "available", CreatedAt: now, UpdatedAt: now}

	if err := store.SaveVolume(ctx, volume); err != nil {
		t.Fatalf("SaveVolume: %v", err)
	}
	got, err := store.GetVolume(ctx, "vol-1")
	if err != nil || got.ID != "vol-1" || got.Name != "data" {
		t.Fatalf("GetVolume: %v %#v", err, got)
	}
	items, err := store.ListVolumes(ctx)
	if err != nil || len(items) != 1 {
		t.Fatalf("ListVolumes: %v %#v", err, items)
	}
	if err := store.DeleteVolume(ctx, "vol-1"); err != nil {
		t.Fatalf("DeleteVolume: %v", err)
	}
	if _, err := store.GetVolume(ctx, "vol-1"); !errors.Is(err, ports.ErrVolumeRecordNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
	if items, err := store.ListVolumes(ctx); err != nil || len(items) != 0 {
		t.Fatalf("expected empty list, got %#v (%v)", items, err)
	}
}

func TestMemoryVolumeStoreSnapshots(t *testing.T) {
	store := newMemoryStore()
	ctx := context.Background()
	now := time.Now().UTC()
	items := []volumekit.VolumeSnapshot{
		{ID: "snap-1", VolumeID: "vol-1", ProjectID: "proj-1", Name: "a", CreatedAt: now},
		{ID: "snap-2", VolumeID: "vol-1", ProjectID: "proj-2", Name: "b", CreatedAt: now},
		{ID: "snap-3", VolumeID: "vol-2", ProjectID: "proj-1", Name: "c", CreatedAt: now},
	}
	for _, item := range items {
		if err := store.SaveSnapshot(ctx, item); err != nil {
			t.Fatalf("SaveSnapshot: %v", err)
		}
	}

	got, err := store.GetSnapshot(ctx, "snap-1")
	if err != nil || got.Name != "a" {
		t.Fatalf("GetSnapshot: %v %#v", err, got)
	}
	if got, err := store.ListSnapshots(ctx, "proj-1", ""); err != nil || len(got) != 2 {
		t.Fatalf("ListSnapshots by project: %v %#v", err, got)
	}
	if got, err := store.ListSnapshots(ctx, "", "vol-1"); err != nil || len(got) != 2 {
		t.Fatalf("ListSnapshots by volume: %v %#v", err, got)
	}
	if got, err := store.ListSnapshots(ctx, "proj-1", "vol-1"); err != nil || len(got) != 1 || got[0].ID != "snap-1" {
		t.Fatalf("ListSnapshots filtered: %v %#v", err, got)
	}

	if err := store.DeleteSnapshot(ctx, "snap-1"); err != nil {
		t.Fatalf("DeleteSnapshot: %v", err)
	}
	if _, err := store.GetSnapshot(ctx, "snap-1"); !errors.Is(err, ports.ErrSnapshotRecordNotFound) {
		t.Fatalf("expected snapshot not found, got %v", err)
	}
}

func TestStartReconcileLoopDisabled(t *testing.T) {
	startReconcileLoop(nil, application.NewService(nil, nil, nil, nil, ""), 0)
}

type fakeObs struct {
	shutdownErr error
}

func (f *fakeObs) MetricsHandler() http.Handler            { return http.NotFoundHandler() }
func (f *fakeObs) WrapHTTP(next http.Handler) http.Handler { return next }
func (f *fakeObs) Shutdown(context.Context) error          { return f.shutdownErr }

type fakeDB struct{ closed bool }

func (f *fakeDB) Close() { f.closed = true }

type fakeStore struct {
	*memoryVolumeStore
	quotaErr     error
	finalizerErr error
}

func (f *fakeStore) AllocateProjectQuota(context.Context, string, int, int) error {
	return f.quotaErr
}
func (f *fakeStore) ReleaseProjectQuota(context.Context, string, int, int) error { return nil }
func (f *fakeStore) EnsureFinalizers(context.Context, string, string, []string) error {
	return f.finalizerErr
}
func (f *fakeStore) RemoveFinalizer(context.Context, string, string, string) error { return nil }
func (f *fakeStore) ListFinalizers(context.Context, string, string) ([]string, error) {
	return nil, nil
}

type fakeIdempotency struct {
	initErr error
}

func (f *fakeIdempotency) InitSchema(context.Context) error { return f.initErr }
func (f *fakeIdempotency) CheckAndMark(context.Context, string, string, string) (bool, error) {
	return false, nil
}

type fakeNATS struct {
	ensureErr error
	closed    bool
}

func (f *fakeNATS) EnsureDefaultStreams(context.Context) error { return f.ensureErr }
func (f *fakeNATS) Close()                                     { f.closed = true }

type fakeSubscriber struct {
	called chan struct{}
	err    error
}

func (f *fakeSubscriber) SubscribeCommand(_ context.Context, _ string, handler natsx.CommandHandler, _ ...natsx.SubscribeOption) error {
	if f.called != nil {
		_ = handler("subject", []byte(`{"message_id":"m","action":"unknown"}`), nil)
		close(f.called)
	}
	return f.err
}

type fakePublisher struct{}

func (fakePublisher) PublishTask(context.Context, events.TaskEvent) error         { return nil }
func (fakePublisher) PublishResource(context.Context, events.ResourceEvent) error { return nil }

type fakeHosts struct{}

func (fakeHosts) GetHost(context.Context, string) (ports.HostRecord, error) {
	return ports.HostRecord{}, nil
}
func (fakeHosts) ListHosts(context.Context) ([]ports.HostRecord, error) { return nil, nil }
func (fakeHosts) SelectHost(context.Context, ports.SelectHostRequest) (ports.HostSelection, error) {
	return ports.HostSelection{HostID: "host-a"}, nil
}
func (fakeHosts) ReleaseHost(context.Context, ports.ReleaseHostRequest) error { return nil }

type fakeAgent struct{}

func (fakeAgent) CreateVolume(context.Context, string, ports.CreateVolumeRequest) (ports.CreateVolumeResult, error) {
	return ports.CreateVolumeResult{}, nil
}
func (fakeAgent) DeleteVolume(context.Context, string, string) error { return nil }
func (fakeAgent) ObserveVolume(context.Context, string, string) (ports.VolumeObservation, error) {
	return ports.VolumeObservation{}, nil
}
func (fakeAgent) CreateSnapshot(context.Context, string, string, string) error  { return nil }
func (fakeAgent) DeleteSnapshot(context.Context, string, string, string) error  { return nil }
func (fakeAgent) RestoreSnapshot(context.Context, string, string, string) error { return nil }

type fakeServer struct {
	listenErr   error
	shutdownErr error
	started     chan struct{}
}

func (f *fakeServer) ListenAndServe() error {
	if f.started != nil {
		close(f.started)
	}
	if f.listenErr != nil {
		return f.listenErr
	}
	return http.ErrServerClosed
}

func (f *fakeServer) Shutdown(context.Context) error { return f.shutdownErr }

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func healthyRuntime(server *fakeServer) runtime {
	db := &fakeDB{}
	store := &fakeStore{memoryVolumeStore: newMemoryStore()}
	return runtime{
		newObservability: func(context.Context, string) (observabilityRuntime, error) { return &fakeObs{}, nil },
		connectDatabase:  func(context.Context, string) (volumeDatabase, error) { return db, nil },
		newStore:         func(context.Context, volumeDatabase) (volumeStore, error) { return store, nil },
		newIdempotency: func(volumeDatabase) (idempotencyRuntime, error) {
			return &fakeIdempotency{}, nil
		},
		newPublisher: func(string) (events.Publisher, error) { return fakePublisher{}, nil },
		newNATS:      func(string) (natsRuntime, error) { return &fakeNATS{}, nil },
		newSubscriber: func(natsRuntime) commandSubscriber {
			return &fakeSubscriber{}
		},
		newPlacement: func(string) ports.HostDirectory { return fakeHosts{} },
		newAgent:     func(string, ports.HostDirectory) ports.HostAgent { return fakeAgent{} },
		newHTTPServer: func(string, http.Handler) httpServer {
			return server
		},
	}
}

func configureEnv(t *testing.T) {
	t.Helper()
	t.Setenv("ORION_DB_DSN", "postgres://orion:orion@localhost/orion")
	t.Setenv("ORION_NATS_URL", "nats://localhost:4222")
	t.Setenv("ORION_VOLUME_RECONCILE_INTERVAL", "0s")
}

func TestRunServesAndShutsDown(t *testing.T) {
	configureEnv(t)
	server := &fakeServer{started: make(chan struct{})}
	sub := &fakeSubscriber{called: make(chan struct{})}
	rt := healthyRuntime(server)
	rt.newSubscriber = func(natsRuntime) commandSubscriber { return sub }

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, discardLogger(), rt) }()

	select {
	case <-server.started:
	case <-time.After(5 * time.Second):
		t.Fatal("server did not start")
	}
	select {
	case <-sub.called:
	case <-time.After(5 * time.Second):
		t.Fatal("command subscriber was not invoked")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not stop")
	}
}

func TestRunLogsShutdownFailure(t *testing.T) {
	configureEnv(t)
	server := &fakeServer{shutdownErr: errors.New("shutdown failed"), started: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, discardLogger(), healthyRuntime(server)) }()
	<-server.started
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("run: %v", err)
	}
}

func TestRunLogsServerExitFailure(t *testing.T) {
	configureEnv(t)
	server := &fakeServer{listenErr: errors.New("listen failed"), started: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, discardLogger(), healthyRuntime(server)) }()
	<-server.started
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("run: %v", err)
	}
}

func TestRunFailsFastWithoutConfiguration(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*testing.T, *runtime, *fakeServer)
	}{
		{"observability", func(_ *testing.T, rt *runtime, _ *fakeServer) {
			rt.newObservability = func(context.Context, string) (observabilityRuntime, error) {
				return nil, errors.New("otel down")
			}
		}},
		{"missing dsn", func(t *testing.T, _ *runtime, _ *fakeServer) {
			t.Setenv("ORION_DB_DSN", "")
		}},
		{"connect", func(_ *testing.T, rt *runtime, _ *fakeServer) {
			rt.connectDatabase = func(context.Context, string) (volumeDatabase, error) {
				return nil, errors.New("db down")
			}
		}},
		{"store", func(_ *testing.T, rt *runtime, _ *fakeServer) {
			rt.newStore = func(context.Context, volumeDatabase) (volumeStore, error) {
				return nil, errors.New("migrate failed")
			}
		}},
		{"idempotency", func(_ *testing.T, rt *runtime, _ *fakeServer) {
			rt.newIdempotency = func(volumeDatabase) (idempotencyRuntime, error) {
				return nil, errors.New("config failed")
			}
		}},
		{"idempotency schema", func(_ *testing.T, rt *runtime, _ *fakeServer) {
			rt.newIdempotency = func(volumeDatabase) (idempotencyRuntime, error) {
				return &fakeIdempotency{initErr: errors.New("schema failed")}, nil
			}
		}},
		{"missing nats url", func(t *testing.T, _ *runtime, _ *fakeServer) {
			t.Setenv("ORION_NATS_URL", "")
		}},
		{"publisher", func(_ *testing.T, rt *runtime, _ *fakeServer) {
			rt.newPublisher = func(string) (events.Publisher, error) { return nil, errors.New("nats down") }
		}},
		{"nats", func(_ *testing.T, rt *runtime, _ *fakeServer) {
			rt.newNATS = func(string) (natsRuntime, error) { return nil, errors.New("jetstream down") }
		}},
		{"streams", func(_ *testing.T, rt *runtime, _ *fakeServer) {
			rt.newNATS = func(string) (natsRuntime, error) { return &fakeNATS{ensureErr: errors.New("streams")}, nil }
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			configureEnv(t)
			server := &fakeServer{started: make(chan struct{})}
			rt := healthyRuntime(server)
			tc.setup(t, &rt, server)
			if err := run(context.Background(), discardLogger(), rt); err == nil {
				t.Fatal("expected run to fail")
			}
		})
	}
}
