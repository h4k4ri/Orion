package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/horizon/orion/libs/go/kit/config"
	"github.com/horizon/orion/libs/go/kit/logging"
	"github.com/horizon/orion/libs/go/kit/natsx"
	"github.com/horizon/orion/libs/go/kit/observability"
	kitpg "github.com/horizon/orion/libs/go/kit/postgres"
	"github.com/horizon/orion/services/orion-identity/internal/adapters/catalog"
	httpadapter "github.com/horizon/orion/services/orion-identity/internal/adapters/http"
	pgstore "github.com/horizon/orion/services/orion-identity/internal/adapters/postgres"
	identityapp "github.com/horizon/orion/services/orion-identity/internal/application"
	"github.com/horizon/orion/services/orion-identity/internal/ports"
	"github.com/nats-io/nats.go"
)

type identityStore interface {
	ports.Store
	AppendAudit(context.Context, pgstore.AuditRecord) error
}

type storeOpener func(context.Context, *slog.Logger) (identityStore, error)

type auditClient interface {
	Close()
	EnsureDefaultStreams(context.Context) error
	Consume(context.Context, string, func(*nats.Msg) error) error
}

type natsConnector func(string) (auditClient, error)

type natsClient struct {
	client *natsx.Client
}

func (c natsClient) Close() { c.client.Close() }

func (c natsClient) EnsureDefaultStreams(ctx context.Context) error {
	return c.client.EnsureDefaultStreams(ctx)
}

func (c natsClient) Consume(ctx context.Context, subject string, handler func(*nats.Msg) error) error {
	return natsx.NewSubscriber(c.client, 1).Consume(ctx, subject, handler)
}

func connectNATS(url string) (auditClient, error) {
	client, err := natsx.New(url)
	if err != nil {
		return nil, err
	}
	return natsClient{client: client}, nil
}

func main() {
	os.Exit(mainExit(openPostgresStore, connectNATS))
}

func mainExit(open storeOpener, connect natsConnector) int {
	logger := logging.New("orion-identity")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, logger, open, connect); err != nil {
		return 1
	}
	return 0
}

func openPostgresStore(ctx context.Context, logger *slog.Logger) (identityStore, error) {
	dsn := config.String("ORION_DB_DSN", "")
	if dsn == "" {
		logger.Error("ORION_DB_DSN is required")
		return nil, errors.New("ORION_DB_DSN is required")
	}

	pool, err := kitpg.Connect(ctx, dsn)
	if err != nil {
		logger.Error("postgres connect failed", "error", err.Error())
		return nil, err
	}
	store, err := pgstore.New(ctx, pool)
	if err != nil {
		logger.Error("postgres migrate failed", "error", err.Error())
		return nil, err
	}
	logger.Info("using postgres store")
	return store, nil
}

func run(ctx context.Context, logger *slog.Logger, open storeOpener, connect natsConnector) error {
	obs, err := observability.New(ctx, "orion-identity")
	if err != nil {
		logger.Error("observability init failed", "error", err.Error())
		return err
	}
	defer func() {
		_ = obs.Shutdown(context.Background())
	}()

	store, err := open(ctx, logger)
	if err != nil {
		return err
	}

	if natsURL := config.String("ORION_NATS_URL", ""); natsURL != "" {
		client, natsErr := connect(natsURL)
		if natsErr != nil {
			logger.Error("audit NATS connect failed", "error", natsErr.Error())
			return natsErr
		}
		defer client.Close()
		if natsErr := client.EnsureDefaultStreams(ctx); natsErr != nil {
			logger.Error("audit NATS streams failed", "error", natsErr.Error())
			return natsErr
		}
		go startAuditConsumer(ctx, store, client, logger)
	} else {
		logger.Warn("ORION_NATS_URL is empty; audit event consumer disabled")
	}

	catalogProvider := catalog.NewStatic()
	service := identityapp.NewService(
		store,
		catalogProvider,
		config.Duration("ORION_IDENTITY_TOKEN_TTL", time.Hour),
	)

	handler := httpadapter.NewHandler(logger, service)
	root := http.NewServeMux()
	root.Handle("/metrics", obs.MetricsHandler())
	root.Handle("/", obs.WrapHTTP(handler.Routes()))
	server := &http.Server{
		Addr:              config.String("ORION_IDENTITY_LISTEN_ADDR", ":8081"),
		Handler:           root,
		ReadHeaderTimeout: 5 * time.Second,
	}

	logger.Info("starting orion-identity", "addr", server.Addr)
	go func() {
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("identity server exited", "error", err.Error())
		}
	}()
	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("identity server shutdown error", "error", err.Error())
	}
	return nil
}

func startAuditConsumer(ctx context.Context, store identityStore, client auditClient, logger interface {
	Info(string, ...any)
	Error(string, ...any)
}) {
	err := client.Consume(ctx, "orion.event.>", auditHandler(ctx, store))
	if err != nil && ctx.Err() == nil {
		logger.Error("audit consumer stopped", "error", err.Error())
	}
}

func auditHandler(ctx context.Context, store identityStore) func(*nats.Msg) error {
	return func(msg *nats.Msg) error {
		record, err := auditRecord(msg.Subject, msg.Data)
		if err != nil {
			return err
		}
		if err := store.AppendAudit(ctx, record); err != nil {
			return err
		}
		return nil
	}
}

func auditRecord(subject string, data []byte) (pgstore.AuditRecord, error) {
	var envelope map[string]any
	if err := json.Unmarshal(data, &envelope); err != nil {
		return pgstore.AuditRecord{}, err
	}
	record := pgstore.AuditRecord{
		Operation:    stringField(envelope, "event_type", subject),
		ResourceType: stringField(envelope, "resource_type", "event"),
		ResourceID:   stringField(envelope, "resource_id", stringField(envelope, "operation_id", "")),
		ProjectID:    stringField(envelope, "project_id", ""),
		RequestID:    stringField(envelope, "request_id", ""),
		OperationID:  stringField(envelope, "operation_id", ""),
		Result:       "accepted",
		Metadata:     data,
	}
	if task, ok := envelope["task"].(map[string]any); ok {
		record.ActorID = stringField(task, "requested_by", "")
		record.RequestID = stringField(task, "request_id", record.RequestID)
		if record.ResourceID == "" {
			record.ResourceID = stringField(task, "target_ref", "")
		}
	}
	return record, nil
}

func stringField(values map[string]any, key, fallback string) string {
	value, ok := values[key].(string)
	if !ok || strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}
