package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/horizon/orion/libs/go/kit/config"
	"github.com/horizon/orion/libs/go/kit/events"
	"github.com/horizon/orion/libs/go/kit/logging"
	"github.com/horizon/orion/libs/go/kit/natsx"
	"github.com/horizon/orion/libs/go/kit/natsx/idempotency"
	"github.com/horizon/orion/libs/go/kit/observability"
	kitpg "github.com/horizon/orion/libs/go/kit/postgres"
	volumekit "github.com/horizon/orion/libs/go/kit/volume"
	hostagent "github.com/horizon/orion/services/orion-volume/internal/adapters/hostagent"
	httpadapter "github.com/horizon/orion/services/orion-volume/internal/adapters/http"
	natsadapter "github.com/horizon/orion/services/orion-volume/internal/adapters/nats"
	placementclient "github.com/horizon/orion/services/orion-volume/internal/adapters/placementclient"
	pgstore "github.com/horizon/orion/services/orion-volume/internal/adapters/postgres"
	"github.com/horizon/orion/services/orion-volume/internal/application"
	"github.com/horizon/orion/services/orion-volume/internal/ports"
	"github.com/jackc/pgx/v5/pgxpool"
)

var errMissingConfig = errors.New("missing required configuration")

type observabilityRuntime interface {
	MetricsHandler() http.Handler
	WrapHTTP(http.Handler) http.Handler
	Shutdown(context.Context) error
}

type volumeDatabase interface {
	Close()
}

type volumeStore interface {
	ports.VolumeStore
	ports.QuotaStore
	ports.FinalizerStore
	ports.SnapshotStore
}

type idempotencyRuntime interface {
	InitSchema(context.Context) error
	CheckAndMark(ctx context.Context, messageID, operationID, handler string) (bool, error)
}

type natsRuntime interface {
	EnsureDefaultStreams(context.Context) error
	Close()
}

type commandSubscriber interface {
	SubscribeCommand(ctx context.Context, subject string, handler natsx.CommandHandler, opts ...natsx.SubscribeOption) error
}

type httpServer interface {
	ListenAndServe() error
	Shutdown(context.Context) error
}

type runtime struct {
	newObservability func(context.Context, string) (observabilityRuntime, error)
	connectDatabase  func(context.Context, string) (volumeDatabase, error)
	newStore         func(context.Context, volumeDatabase) (volumeStore, error)
	newIdempotency   func(volumeDatabase) (idempotencyRuntime, error)
	newPublisher     func(string) (events.Publisher, error)
	newNATS          func(string) (natsRuntime, error)
	newSubscriber    func(natsRuntime) commandSubscriber
	newPlacement     func(string) ports.HostDirectory
	newAgent         func(string, ports.HostDirectory) ports.HostAgent
	newHTTPServer    func(string, http.Handler) httpServer
}

func defaultRuntime() runtime {
	return runtime{
		newObservability: func(ctx context.Context, name string) (observabilityRuntime, error) {
			return observability.New(ctx, name)
		},
		connectDatabase: func(ctx context.Context, dsn string) (volumeDatabase, error) {
			return kitpg.Connect(ctx, dsn)
		},
		newStore: func(ctx context.Context, db volumeDatabase) (volumeStore, error) {
			return pgstore.New(ctx, db.(*pgxpool.Pool))
		},
		newIdempotency: func(db volumeDatabase) (idempotencyRuntime, error) {
			return idempotency.NewManagerForSchema(db.(*pgxpool.Pool), "orion_volume")
		},
		newPublisher: func(url string) (events.Publisher, error) { return events.NewNATSPublisher(url) },
		newNATS:      func(url string) (natsRuntime, error) { return natsx.New(url) },
		newSubscriber: func(client natsRuntime) commandSubscriber {
			return natsx.NewSubscriber(client.(*natsx.Client), 1)
		},
		newPlacement: func(url string) ports.HostDirectory { return placementclient.New(url) },
		newAgent:     func(url string, placement ports.HostDirectory) ports.HostAgent { return hostagent.New(url, placement) },
		newHTTPServer: func(addr string, handler http.Handler) httpServer {
			return &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second}
		},
	}
}

func main() {
	logger := logging.New("orion-volume")
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if err := run(ctx, logger, defaultRuntime()); err != nil {
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger, rt runtime) error {
	obs, err := rt.newObservability(ctx, "orion-volume")
	if err != nil {
		logger.Error("observability init failed", "error", err.Error())
		return err
	}
	defer func() {
		_ = obs.Shutdown(context.Background())
	}()

	dsn := config.String("ORION_DB_DSN", "")
	if dsn == "" {
		logger.Error("ORION_DB_DSN is required")
		return errMissingConfig
	}
	db, err := rt.connectDatabase(ctx, dsn)
	if err != nil {
		logger.Error("postgres connect failed", "error", err.Error())
		return err
	}
	store, err := rt.newStore(ctx, db)
	if err != nil {
		logger.Error("postgres migrate failed", "error", err.Error())
		return err
	}
	logger.Info("using postgres store")

	idempotencyManager, err := rt.newIdempotency(db)
	if err != nil {
		logger.Error("idempotency manager config failed", "error", err.Error())
		return err
	}
	if err := idempotencyManager.InitSchema(ctx); err != nil {
		logger.Error("idempotency schema init failed", "error", err.Error())
		return err
	}
	logger.Info("idempotency manager initialized")

	natsURL := config.String("ORION_NATS_URL", "")
	if natsURL == "" {
		logger.Error("ORION_NATS_URL is required")
		return errMissingConfig
	}

	publisher, err := rt.newPublisher(natsURL)
	if err != nil {
		logger.Error("nats connect failed", "error", err.Error())
		return err
	}
	logger.Info("using NATS publisher", "url", natsURL)

	natsClient, err := rt.newNATS(natsURL)
	if err != nil {
		logger.Error("nats jetstream connect failed", "error", err.Error())
		return err
	}
	defer natsClient.Close()
	logger.Info("connected to NATS JetStream", "url", natsURL)

	if err := natsClient.EnsureDefaultStreams(ctx); err != nil {
		logger.Error("ensure streams failed", "error", err.Error())
		return err
	}
	logger.Info("NATS streams configured")

	placement := rt.newPlacement(config.String("ORION_PLACEMENT_URL", "http://localhost:8082"))
	agent := rt.newAgent(config.String("ORION_VOLUME_HOST_AGENT_URL", "grpc://localhost:50055"), placement)
	service := application.NewService(
		store,
		agent,
		placement,
		publisher,
		config.String("ORION_VOLUME_CELL_ID", "cell_local"),
	)
	handler := httpadapter.NewHandler(logger, service)

	cmdHandler := natsadapter.NewCommandHandler(service, idempotencyManager)
	sub := rt.newSubscriber(natsClient)

	go func() {
		logger.Info("starting NATS command subscriber")
		_ = sub.SubscribeCommand(ctx, "orion.command.volume.>", func(subject string, data []byte, headers map[string][]string) error {
			return cmdHandler.HandleVolumeCommand(ctx, subject, data, headers)
		},
			natsx.WithStream(natsx.StreamORIONCommands),
			natsx.WithDurable("volume-commands"),
		)
	}()

	root := http.NewServeMux()
	root.Handle("/metrics", obs.MetricsHandler())
	root.Handle("/", obs.WrapHTTP(handler.Routes()))

	listenAddr := config.String("ORION_VOLUME_LISTEN_ADDR", ":8087")
	server := rt.newHTTPServer(listenAddr, root)

	startReconcileLoop(logger, service, config.Duration("ORION_VOLUME_RECONCILE_INTERVAL", 30*time.Second))

	logger.Info("starting orion-volume", "addr", listenAddr)
	serverErr := make(chan error, 1)
	go func() { serverErr <- server.ListenAndServe() }()

	<-ctx.Done()
	logger.Info("shutdown signal received, draining...")
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer shutdownCancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("volume server shutdown error", "error", err.Error())
	}
	select {
	case err := <-serverErr:
		if err != nil && err != http.ErrServerClosed {
			logger.Error("volume server exited", "error", err.Error())
		}
	default:
	}
	return nil
}

func startReconcileLoop(logger interface {
	Info(msg string, args ...any)
	Error(msg string, args ...any)
}, service *application.Service, interval time.Duration) {
	if interval <= 0 {
		return
	}

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for range ticker.C {
			reconciled, err := service.Reconcile(context.Background())
			if err != nil {
				logger.Error("volume reconcile failed", "error", err.Error())
				continue
			}
			if reconciled > 0 {
				logger.Info("volume reconcile applied", "volumes", reconciled)
			}
		}
	}()
}

// memoryVolumeStore is a legacy in-memory implementation kept for isolated tests and tooling.
type memoryVolumeStore struct {
	mu        sync.RWMutex
	items     map[string]volumekit.Volume
	snapshots map[string]volumekit.VolumeSnapshot
}

func (m *memoryVolumeStore) SaveVolume(_ context.Context, v volumekit.Volume) error {
	m.mu.Lock()
	m.items[v.ID] = v
	m.mu.Unlock()
	return nil
}

func (m *memoryVolumeStore) GetVolume(_ context.Context, id string) (volumekit.Volume, error) {
	m.mu.RLock()
	v, ok := m.items[id]
	m.mu.RUnlock()
	if !ok {
		return volumekit.Volume{}, ports.ErrVolumeRecordNotFound
	}
	return v, nil
}

func (m *memoryVolumeStore) ListVolumes(_ context.Context) ([]volumekit.Volume, error) {
	m.mu.RLock()
	items := make([]volumekit.Volume, 0, len(m.items))
	for _, v := range m.items {
		items = append(items, v)
	}
	m.mu.RUnlock()
	return items, nil
}

func (m *memoryVolumeStore) DeleteVolume(_ context.Context, id string) error {
	m.mu.Lock()
	delete(m.items, id)
	m.mu.Unlock()
	return nil
}

func (m *memoryVolumeStore) SaveSnapshot(_ context.Context, item volumekit.VolumeSnapshot) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.snapshots == nil {
		m.snapshots = map[string]volumekit.VolumeSnapshot{}
	}
	m.snapshots[item.ID] = item
	return nil
}
func (m *memoryVolumeStore) GetSnapshot(_ context.Context, id string) (volumekit.VolumeSnapshot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	item, ok := m.snapshots[id]
	if !ok {
		return volumekit.VolumeSnapshot{}, ports.ErrSnapshotRecordNotFound
	}
	return item, nil
}
func (m *memoryVolumeStore) ListSnapshots(_ context.Context, projectID, volumeID string) ([]volumekit.VolumeSnapshot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	items := make([]volumekit.VolumeSnapshot, 0)
	for _, item := range m.snapshots {
		if (projectID == "" || item.ProjectID == projectID) && (volumeID == "" || item.VolumeID == volumeID) {
			items = append(items, item)
		}
	}
	return items, nil
}
func (m *memoryVolumeStore) DeleteSnapshot(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.snapshots, id)
	return nil
}
