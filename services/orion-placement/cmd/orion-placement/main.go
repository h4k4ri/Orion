package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	placementv1 "github.com/horizon/orion/gen/go/placement/v1"
	"github.com/horizon/orion/libs/go/kit/config"
	"github.com/horizon/orion/libs/go/kit/logging"
	"github.com/horizon/orion/libs/go/kit/natsx"
	"github.com/horizon/orion/libs/go/kit/natsx/idempotency"
	"github.com/horizon/orion/libs/go/kit/observability"
	kitpg "github.com/horizon/orion/libs/go/kit/postgres"
	"github.com/horizon/orion/libs/go/kit/tlsconfig"
	grpcadapter "github.com/horizon/orion/services/orion-placement/internal/adapters/grpc"
	httpadapter "github.com/horizon/orion/services/orion-placement/internal/adapters/http"
	natsadapter "github.com/horizon/orion/services/orion-placement/internal/adapters/nats"
	pgstore "github.com/horizon/orion/services/orion-placement/internal/adapters/postgres"
	"github.com/horizon/orion/services/orion-placement/internal/application"
	"github.com/horizon/orion/services/orion-placement/internal/domain"
	"github.com/horizon/orion/services/orion-placement/internal/ports"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
)

var errMissingConfig = errors.New("missing required configuration")

type observabilityRuntime interface {
	MetricsHandler() http.Handler
	WrapHTTP(http.Handler) http.Handler
	Shutdown(context.Context) error
}

type placementDatabase interface {
	Close()
}

type placementStore interface {
	ports.PlacementStore
	ports.ResourceProviderStore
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

type grpcServer interface {
	grpc.ServiceRegistrar
	Serve(net.Listener) error
	GracefulStop()
}

type httpServer interface {
	ListenAndServe() error
	Shutdown(context.Context) error
}

type runtime struct {
	newObservability func(context.Context, string) (observabilityRuntime, error)
	connectDatabase  func(context.Context, string) (placementDatabase, error)
	newStore         func(context.Context, placementDatabase) (placementStore, error)
	newIdempotency   func(placementDatabase) (idempotencyRuntime, error)
	newNATS          func(string) (natsRuntime, error)
	newSubscriber    func(natsRuntime) commandSubscriber
	newGRPCServer    func() grpcServer
	newGRPCService   func(*application.Service) placementv1.PlacementServiceServer
	listen           func(string, string) (net.Listener, error)
	newHTTPServer    func(string, http.Handler) httpServer
}

func defaultRuntime() runtime {
	return runtime{
		newObservability: func(ctx context.Context, name string) (observabilityRuntime, error) {
			return observability.New(ctx, name)
		},
		connectDatabase: func(ctx context.Context, dsn string) (placementDatabase, error) {
			return kitpg.Connect(ctx, dsn)
		},
		newStore: func(ctx context.Context, db placementDatabase) (placementStore, error) {
			return pgstore.New(ctx, db.(*pgxpool.Pool))
		},
		newIdempotency: func(db placementDatabase) (idempotencyRuntime, error) {
			return idempotency.NewManagerForSchema(db.(*pgxpool.Pool), "orion_placement")
		},
		newNATS: func(url string) (natsRuntime, error) { return natsx.New(url) },
		newSubscriber: func(client natsRuntime) commandSubscriber {
			return natsx.NewSubscriber(client.(*natsx.Client), 1)
		},
		newGRPCServer: func() grpcServer { return grpc.NewServer() },
		newGRPCService: func(service *application.Service) placementv1.PlacementServiceServer {
			return grpcadapter.NewServer(service)
		},
		listen: net.Listen,
		newHTTPServer: func(addr string, handler http.Handler) httpServer {
			return &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second}
		},
	}
}

func main() {
	logger := logging.New("orion-placement")
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if err := run(ctx, logger, defaultRuntime()); err != nil {
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger, rt runtime) error {
	obs, err := rt.newObservability(ctx, "orion-placement")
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

	natsURL := config.String("ORION_NATS_URL", "nats://localhost:4222")
	natsClient, err := rt.newNATS(natsURL)
	if err != nil {
		logger.Error("nats connect failed", "error", err.Error())
		return err
	}
	defer natsClient.Close()
	logger.Info("connected to NATS", "url", natsURL)

	if err := natsClient.EnsureDefaultStreams(ctx); err != nil {
		logger.Error("ensure streams failed", "error", err.Error())
		return err
	}
	logger.Info("NATS streams configured")

	service := application.NewService(store, placementWeights())
	handler := httpadapter.NewHandler(logger, service)
	grpcListener, err := rt.listen("tcp", config.String("ORION_PLACEMENT_GRPC_ADDR", ":50053"))
	if err != nil {
		logger.Error("placement gRPC listen failed", "error", err.Error())
		return err
	}
	grpcOptions := []grpc.ServerOption{grpc.StatsHandler(otelgrpc.NewServerHandler())}
	if transport, tlsErr := tlsconfig.ServerCredentialsFromEnv(); tlsErr != nil {
		logger.Error("TLS configuration invalid", "error", tlsErr.Error())
		return tlsErr
	} else if transport != nil {
		grpcOptions = append(grpcOptions, grpc.Creds(transport))
	}
	grpcServer := rt.newGRPCServer()
	placementv1.RegisterPlacementServiceServer(grpcServer, rt.newGRPCService(service))

	cmdHandler := natsadapter.NewCommandHandler(service, idempotencyManager)
	sub := rt.newSubscriber(natsClient)

	go func() {
		logger.Info("starting NATS command subscriber")
		_ = sub.SubscribeCommand(ctx, "orion.command.placement.>", func(subject string, data []byte, headers map[string][]string) error {
			return cmdHandler.HandlePlacementCommand(ctx, subject, data, headers)
		},
			natsx.WithStream(natsx.StreamORIONCommands),
			natsx.WithDurable("placement-commands"),
		)
	}()
	go func() {
		if err := grpcServer.Serve(grpcListener); err != nil && ctx.Err() == nil {
			logger.Error("placement gRPC server exited", "error", err.Error())
		}
	}()
	root := http.NewServeMux()
	root.Handle("/metrics", obs.MetricsHandler())
	root.Handle("/", obs.WrapHTTP(handler.Routes()))

	listenAddr := config.String("ORION_PLACEMENT_LISTEN_ADDR", ":8082")
	server := rt.newHTTPServer(listenAddr, root)
	go func() {
		<-ctx.Done()
		grpcServer.GracefulStop()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutdownCancel()
		_ = server.Shutdown(shutdownCtx)
	}()

	logger.Info("starting orion-placement", "addr", listenAddr)
	go func() {
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("placement server exited", "error", err.Error())
		}
	}()

	<-ctx.Done()
	return nil
}

func placementWeights() domain.ScoreWeights {
	return domain.ScoreWeights{
		VCPUs:  envFloat("ORION_PLACEMENT_WEIGHT_VCPU", 1),
		Memory: envFloat("ORION_PLACEMENT_WEIGHT_MEMORY", 1.0/1024.0),
		Disk:   envFloat("ORION_PLACEMENT_WEIGHT_DISK", 1),
	}
}

func envFloat(name string, fallback float64) float64 {
	value, err := strconv.ParseFloat(config.String(name, ""), 64)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}
