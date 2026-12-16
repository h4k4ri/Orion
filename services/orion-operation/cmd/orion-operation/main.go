package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	operationv1 "github.com/horizon/orion/gen/go/operation/v1"
	"github.com/horizon/orion/libs/go/kit/config"
	"github.com/horizon/orion/libs/go/kit/httpx"
	"github.com/horizon/orion/libs/go/kit/logging"
	"github.com/horizon/orion/libs/go/kit/natsx"
	"github.com/horizon/orion/libs/go/kit/observability"
	kitpg "github.com/horizon/orion/libs/go/kit/postgres"
	"github.com/horizon/orion/libs/go/kit/tlsconfig"
	grpcadapter "github.com/horizon/orion/services/orion-operation/internal/adapters/grpc"
	httpadapter "github.com/horizon/orion/services/orion-operation/internal/adapters/http"
	eventnats "github.com/horizon/orion/services/orion-operation/internal/adapters/nats"
	"github.com/horizon/orion/services/orion-operation/internal/adapters/postgres"
	"github.com/horizon/orion/services/orion-operation/internal/application"
	operationports "github.com/horizon/orion/services/orion-operation/internal/ports"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
)

var errMissingConfig = errors.New("missing required configuration")

type observabilityRuntime interface {
	MetricsHandler() http.Handler
	WrapHTTP(http.Handler) http.Handler
	Shutdown(context.Context) error
}

type operationDatabase interface {
	Close()
}

type operationStore interface {
	operationports.OperationStore
	outboxStore
}

type natsRuntime interface {
	EnsureDefaultStreams(context.Context) error
	Close()
}

type eventStarter interface {
	Start(context.Context) error
}

type outboxPublisher interface {
	PublishWithHeaders(ctx context.Context, subject string, data []byte, headers nats.Header, opts ...natsx.PublishOption) error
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
	connectDatabase  func(context.Context, string) (operationDatabase, error)
	newStore         func(context.Context, operationDatabase) (operationStore, error)
	newNATS          func(string) (natsRuntime, error)
	newEventHandler  func(*application.Service, natsRuntime) eventStarter
	newPublisher     func(natsRuntime) outboxPublisher
	newGRPCServer    func() grpcServer
	newGRPCService   func(*application.Service) operationv1.OperationServiceServer
	listen           func(string, string) (net.Listener, error)
	newHTTPServer    func(string, http.Handler) httpServer
	newHTTPHandler   func(*slog.Logger, *application.Service, operationDatabase) http.Handler
}

func defaultRuntime() runtime {
	return runtime{
		newObservability: func(ctx context.Context, name string) (observabilityRuntime, error) {
			return observability.New(ctx, name)
		},
		connectDatabase: func(ctx context.Context, dsn string) (operationDatabase, error) {
			return kitpg.Connect(ctx, dsn)
		},
		newStore: func(ctx context.Context, db operationDatabase) (operationStore, error) {
			return postgres.New(ctx, db.(*pgxpool.Pool))
		},
		newNATS: func(url string) (natsRuntime, error) { return natsx.New(url) },
		newEventHandler: func(service *application.Service, client natsRuntime) eventStarter {
			return eventnats.NewEventHandler(service, client.(*natsx.Client))
		},
		newPublisher: func(client natsRuntime) outboxPublisher {
			return natsx.NewPublisher(client.(*natsx.Client))
		},
		newGRPCServer: func() grpcServer { return grpc.NewServer() },
		newGRPCService: func(service *application.Service) operationv1.OperationServiceServer {
			return grpcadapter.NewServer(service)
		},
		listen: net.Listen,
		newHTTPServer: func(addr string, handler http.Handler) httpServer {
			return &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second}
		},
		newHTTPHandler: func(logger *slog.Logger, service *application.Service, db operationDatabase) http.Handler {
			return httpadapter.NewHandler(logger, service, db.(*pgxpool.Pool)).Routes()
		},
	}
}

func main() {
	logger := logging.New("orion-operation")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, logger, defaultRuntime()); err != nil {
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger, rt runtime) error {
	obs, err := rt.newObservability(ctx, "orion-operation")
	if err != nil {
		logger.Error("observability init failed", "error", err.Error())
		return err
	}
	defer func() { _ = obs.Shutdown(context.Background()) }()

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

	natsURL := config.String("ORION_NATS_URL", "")
	if natsURL == "" {
		logger.Error("ORION_NATS_URL is required")
		return errMissingConfig
	}
	natsClient, err := rt.newNATS(natsURL)
	if err != nil {
		logger.Error("nats connect failed", "error", err.Error())
		return err
	}
	defer natsClient.Close()
	if err := natsClient.EnsureDefaultStreams(ctx); err != nil {
		logger.Error("ensure NATS streams failed", "error", err.Error())
		return err
	}
	logger.Info("using NATS JetStream", "url", natsURL)

	opSvc := application.NewService(store)
	grpcListener, err := rt.listen("tcp", config.String("ORION_OPERATION_GRPC_ADDR", ":50052"))
	if err != nil {
		logger.Error("operation gRPC listen failed", "error", err.Error())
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
	operationv1.RegisterOperationServiceServer(grpcServer, rt.newGRPCService(opSvc))

	eventHandler := rt.newEventHandler(opSvc, natsClient)
	outboxPublisher := rt.newPublisher(natsClient)
	go startOutboxDispatcher(ctx, store, outboxPublisher, logger)

	handler := rt.newHTTPHandler(logger, opSvc, db)

	root := http.NewServeMux()
	root.Handle("/metrics", obs.MetricsHandler())
	root.Handle("/", obs.WrapHTTP(httpx.RequestID(handler)))

	listenAddr := config.String("ORION_OPERATION_LISTEN_ADDR", ":8090")
	server := rt.newHTTPServer(listenAddr, root)

	go func() {
		if err := grpcServer.Serve(grpcListener); err != nil {
			logger.Error("operation gRPC server exited", "error", err.Error())
		}
	}()

	go func() {
		if err := eventHandler.Start(ctx); err != nil && ctx.Err() == nil {
			logger.Error("event handler failed", "error", err.Error())
		}
	}()

	go func() {
		<-ctx.Done()
		logger.Info("shutdown signal received, draining...")
		grpcServer.GracefulStop()

		drainCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := server.Shutdown(drainCtx); err != nil {
			logger.Error("server shutdown error", "error", err.Error())
		}
	}()

	logger.Info("starting orion-operation", "addr", listenAddr)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		logger.Error("operation server exited", "error", err.Error())
	}
	logger.Info("orion-operation stopped")
	return nil
}

type outboxStore interface {
	ListUnpublishedOutbox(context.Context, int) ([]operationports.OutboxEventRecord, error)
	MarkOutboxPublished(context.Context, string) error
	MarkOutboxFailed(context.Context, operationports.OutboxEventRecord, string) error
	TryAcquireOutboxLeader(context.Context) (operationports.LeaderRelease, bool, error)
}

func startOutboxDispatcher(ctx context.Context, store outboxStore, publisher outboxPublisher, logger interface {
	Info(string, ...any)
	Error(string, ...any)
}) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			release, leader, err := store.TryAcquireOutboxLeader(ctx)
			if err != nil {
				logger.Error("outbox leader election failed", "error", err.Error())
				continue
			}
			if !leader {
				continue
			}
			events, err := store.ListUnpublishedOutbox(ctx, 100)
			if err != nil {
				release()
				logger.Error("outbox poll failed", "error", err.Error())
				continue
			}
			for _, event := range events {
				subject := event.Subject
				if !strings.HasPrefix(subject, "orion.") {
					subject = "orion.event.operation." + subject + ".v1"
				}
				if err := publisher.PublishWithHeaders(ctx, subject, event.Payload, nats.Header{}, natsx.WithMsgID(event.ID)); err != nil {
					logger.Error("outbox publish failed", "id", event.ID, "error", err.Error())
					if markErr := store.MarkOutboxFailed(ctx, event, err.Error()); markErr != nil {
						logger.Error("outbox failure bookkeeping failed", "id", event.ID, "error", markErr.Error())
					}
					continue
				}
				if err := store.MarkOutboxPublished(ctx, event.ID); err != nil {
					logger.Error("outbox mark failed", "id", event.ID, "error", err.Error())
				}
			}
			release()
		}
	}
}
