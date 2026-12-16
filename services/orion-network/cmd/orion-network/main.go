package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/horizon/orion/libs/go/kit/config"
	"github.com/horizon/orion/libs/go/kit/events"
	"github.com/horizon/orion/libs/go/kit/logging"
	"github.com/horizon/orion/libs/go/kit/natsx"
	"github.com/horizon/orion/libs/go/kit/natsx/idempotency"
	"github.com/horizon/orion/libs/go/kit/observability"
	kitpg "github.com/horizon/orion/libs/go/kit/postgres"
	httpadapter "github.com/horizon/orion/services/orion-network/internal/adapters/http"
	natsadapter "github.com/horizon/orion/services/orion-network/internal/adapters/nats"
	"github.com/horizon/orion/services/orion-network/internal/adapters/ovn"
	pgstore "github.com/horizon/orion/services/orion-network/internal/adapters/postgres"
	"github.com/horizon/orion/services/orion-network/internal/application"
	"github.com/horizon/orion/services/orion-network/internal/ports"
)

type runtimeConfig struct {
	dsn               string
	natsURL           string
	listenAddr        string
	ovnNBDB           string
	reconcileInterval time.Duration
}

func loadConfig() runtimeConfig {
	return runtimeConfig{
		dsn:               config.String("ORION_DB_DSN", ""),
		natsURL:           config.String("ORION_NATS_URL", ""),
		listenAddr:        config.String("ORION_NETWORK_LISTEN_ADDR", ":8086"),
		ovnNBDB:           config.String("ORION_NETWORK_OVN_NB_DB", ""),
		reconcileInterval: config.Duration("ORION_NETWORK_RECONCILE_INTERVAL", 15*time.Second),
	}
}

type observabilityRuntime interface {
	MetricsHandler() http.Handler
	WrapHTTP(http.Handler) http.Handler
	Shutdown(context.Context) error
}

type idempotencyAPI interface {
	InitSchema(ctx context.Context) error
	CheckAndMark(ctx context.Context, messageID, operationID, handler string) (bool, error)
}

type database interface {
	Store(ctx context.Context) (ports.NetworkStore, error)
	Idempotency() (idempotencyAPI, error)
}

type pgDatabase struct {
	pool *pgxpool.Pool
}

func (d pgDatabase) Store(ctx context.Context) (ports.NetworkStore, error) {
	return pgstore.New(ctx, d.pool)
}

func (d pgDatabase) Idempotency() (idempotencyAPI, error) {
	return idempotency.NewManagerForSchema(d.pool, "orion_network")
}

type natsRuntime interface {
	EnsureDefaultStreams(ctx context.Context) error
	Close()
}

type commandSubscriber interface {
	SubscribeCommand(ctx context.Context, subject string, handler natsx.CommandHandler, opts ...natsx.SubscribeOption) error
}

type dependencies struct {
	newObservability func(ctx context.Context, service string) (observabilityRuntime, error)
	connectDatabase  func(ctx context.Context, dsn string) (database, error)
	newPublisher     func(url string) (events.Publisher, error)
	newNATS          func(url string) (natsRuntime, error)
	newSubscriber    func(client natsRuntime) commandSubscriber
	newDriver        func(nbDB string) ports.Driver
}

func defaultDependencies() dependencies {
	return dependencies{
		newObservability: func(ctx context.Context, service string) (observabilityRuntime, error) {
			return observability.New(ctx, service)
		},
		connectDatabase: func(ctx context.Context, dsn string) (database, error) {
			pool, err := kitpg.Connect(ctx, dsn)
			if err != nil {
				return nil, err
			}
			return pgDatabase{pool: pool}, nil
		},
		newPublisher: func(url string) (events.Publisher, error) {
			return events.NewNATSPublisher(url)
		},
		newNATS: func(url string) (natsRuntime, error) {
			return natsx.New(url)
		},
		newSubscriber: func(client natsRuntime) commandSubscriber {
			return natsx.NewSubscriber(client.(*natsx.Client), 1)
		},
		newDriver: func(nbDB string) ports.Driver {
			return ovn.New(nbDB)
		},
	}
}

func main() {
	logger := logging.New("orion-network")
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if err := run(ctx, logger, loadConfig(), defaultDependencies()); err != nil {
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger, cfg runtimeConfig, deps dependencies) error {
	obs, err := deps.newObservability(ctx, "orion-network")
	if err != nil {
		logger.Error("observability init failed", "error", err.Error())
		return err
	}
	defer func() {
		_ = obs.Shutdown(context.Background())
	}()

	if cfg.dsn == "" {
		logger.Error("ORION_DB_DSN is required")
		return errors.New("ORION_DB_DSN is required")
	}
	db, err := deps.connectDatabase(ctx, cfg.dsn)
	if err != nil {
		logger.Error("postgres connect failed", "error", err.Error())
		return err
	}
	store, err := db.Store(ctx)
	if err != nil {
		logger.Error("postgres migrate failed", "error", err.Error())
		return err
	}
	logger.Info("using postgres store")

	manager, err := db.Idempotency()
	if err != nil {
		logger.Error("idempotency manager config failed", "error", err.Error())
		return err
	}
	if err := manager.InitSchema(ctx); err != nil {
		logger.Error("idempotency schema init failed", "error", err.Error())
		return err
	}
	logger.Info("idempotency manager initialized")

	if cfg.natsURL == "" {
		logger.Error("ORION_NATS_URL is required")
		return errors.New("ORION_NATS_URL is required")
	}

	publisher, err := deps.newPublisher(cfg.natsURL)
	if err != nil {
		logger.Error("nats connect failed", "error", err.Error())
		return err
	}
	logger.Info("using NATS publisher", "url", cfg.natsURL)

	natsClient, err := deps.newNATS(cfg.natsURL)
	if err != nil {
		logger.Error("nats jetstream connect failed", "error", err.Error())
		return err
	}
	defer natsClient.Close()
	logger.Info("connected to NATS JetStream", "url", cfg.natsURL)

	if err := natsClient.EnsureDefaultStreams(ctx); err != nil {
		logger.Error("ensure streams failed", "error", err.Error())
		return err
	}
	logger.Info("NATS streams configured")

	driver := deps.newDriver(cfg.ovnNBDB)
	service := application.NewService(store, driver, publisher)
	handler := httpadapter.NewHandler(logger, service)

	cmdHandler := natsadapter.NewCommandHandler(service, manager)
	sub := deps.newSubscriber(natsClient)

	go func() {
		logger.Info("starting NATS command subscriber")
		_ = sub.SubscribeCommand(ctx, "orion.command.network.>", func(subject string, data []byte, headers map[string][]string) error {
			return cmdHandler.HandleNetworkCommand(ctx, subject, data, headers)
		},
			natsx.WithStream(natsx.StreamORIONCommands),
			natsx.WithDurable("network-commands"),
		)
	}()

	root := http.NewServeMux()
	root.Handle("/metrics", obs.MetricsHandler())
	root.Handle("/", obs.WrapHTTP(handler.Routes()))

	server := &http.Server{
		Addr:              cfg.listenAddr,
		Handler:           root,
		ReadHeaderTimeout: 5 * time.Second,
	}

	startReconcileLoop(logger, service, cfg.reconcileInterval)

	logger.Info("starting orion-network", "addr", server.Addr)
	serveUntilShutdown(ctx, server, logger)
	return nil
}

func serveUntilShutdown(ctx context.Context, server *http.Server, logger *slog.Logger) {
	serverErr := make(chan error, 1)
	go func() { serverErr <- server.ListenAndServe() }()

	<-ctx.Done()
	logger.Info("shutdown signal received, draining...")
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer shutdownCancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("network server shutdown error", "error", err.Error())
	}
	select {
	case err := <-serverErr:
		if err != nil && err != http.ErrServerClosed {
			logger.Error("network server exited", "error", err.Error())
		}
	default:
	}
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
				logger.Error("network reconcile failed", "error", err.Error())
				continue
			}
			if reconciled > 0 {
				logger.Info("network reconcile applied", "ports", reconciled)
			}
		}
	}()
}
