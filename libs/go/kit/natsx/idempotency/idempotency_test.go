package idempotency

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestTableSchema(t *testing.T) {
	cases := []struct {
		table string
		want  string
	}{
		{table: "public.processed_commands", want: "public"},
		{table: "orion_api.processed_commands", want: "orion_api"},
		{table: "a.b.c", want: "a"},
		{table: ".hidden", want: "public"},
		{table: "processed_commands", want: "public"},
	}

	for _, tc := range cases {
		if got := tableSchema(tc.table); got != tc.want {
			t.Errorf("tableSchema(%q) = %q, want %q", tc.table, got, tc.want)
		}
	}
}

func TestNewDefaults(t *testing.T) {
	store := New(nil)
	if store.table != "processed_commands" {
		t.Fatalf("table = %q", store.table)
	}
	if store.ttl != 7*24*time.Hour {
		t.Fatalf("ttl = %v", store.ttl)
	}

	store = New(nil, WithTTL(time.Minute))
	if store.ttl != time.Minute {
		t.Fatalf("ttl with option = %v", store.ttl)
	}
}

func TestNewForSchema(t *testing.T) {
	store, err := NewForSchema(nil, "orion_api")
	if err != nil {
		t.Fatalf("NewForSchema: %v", err)
	}
	if store.table != "orion_api.processed_commands" {
		t.Fatalf("table = %q", store.table)
	}
	if store.ttl != 7*24*time.Hour {
		t.Fatalf("ttl = %v", store.ttl)
	}

	store, err = NewForSchema(nil, "orion_2", WithTTL(time.Hour))
	if err != nil {
		t.Fatalf("NewForSchema with ttl: %v", err)
	}
	if store.ttl != time.Hour {
		t.Fatalf("ttl with option = %v", store.ttl)
	}

	invalid := []string{"", "Orion", "a-b", "a.b", "a b", "escopö", "with$"}
	for _, schema := range invalid {
		if _, err := NewForSchema(nil, schema); err == nil {
			t.Errorf("NewForSchema(%q) accepted invalid schema", schema)
		}
	}
}

func TestManagers(t *testing.T) {
	manager := NewManager(nil)
	if manager.Store() == nil {
		t.Fatal("Store() is nil")
	}

	schemaManager, err := NewManagerForSchema(nil, "orion_test")
	if err != nil {
		t.Fatalf("NewManagerForSchema: %v", err)
	}
	if schemaManager.Store().table != "orion_test.processed_commands" {
		t.Fatalf("table = %q", schemaManager.Store().table)
	}

	if _, err := NewManagerForSchema(nil, ""); err == nil {
		t.Fatal("expected error for empty schema")
	}
}

func TestCheckAndMarkRequiresMessageID(t *testing.T) {
	processed, err := NewManager(nil).CheckAndMark(context.Background(), "", "op-1", "handler")
	if processed {
		t.Fatal("processed = true for empty message id")
	}
	if err == nil || !strings.Contains(err.Error(), "message id is required") {
		t.Fatalf("error = %v", err)
	}
}

func closedPool(t *testing.T) *pgxpool.Pool {
	t.Helper()

	pool, err := pgxpool.New(context.Background(), "postgres://orion:orion@127.0.0.1:1/orion?sslmode=disable")
	if err != nil {
		t.Fatalf("create pool: %v", err)
	}
	pool.Close()
	return pool
}

func TestStoreReportsClosedPoolErrors(t *testing.T) {
	pool := closedPool(t)
	store := New(pool)
	ctx := context.Background()

	if err := store.Migrate(ctx); err == nil {
		t.Error("Migrate: expected error")
	}

	if _, err := store.Claim(ctx, "msg-1", "op-1", "handler"); err == nil || !strings.Contains(err.Error(), "claim processed") {
		t.Errorf("Claim error = %v", err)
	}
	if _, err := store.IsProcessed(ctx, "msg-1"); err == nil || !strings.Contains(err.Error(), "check processed") {
		t.Errorf("IsProcessed error = %v", err)
	}
	if err := store.MarkProcessed(ctx, "msg-1", "op-1", "handler", nil); err == nil || !strings.Contains(err.Error(), "mark processed") {
		t.Errorf("MarkProcessed error = %v", err)
	}
	if _, err := store.Get(ctx, "msg-1"); err == nil || !strings.Contains(err.Error(), "get processed") {
		t.Errorf("Get error = %v", err)
	}
	if _, err := store.Cleanup(ctx); err == nil || !strings.Contains(err.Error(), "cleanup") {
		t.Errorf("Cleanup error = %v", err)
	}

	manager := NewManager(pool)
	if err := manager.InitSchema(ctx); err == nil {
		t.Error("InitSchema: expected error")
	}
	if processed, err := manager.CheckAndMark(ctx, "msg-1", "op-1", "handler"); processed || err == nil {
		t.Errorf("CheckAndMark = %v, %v", processed, err)
	}
}

func TestStoreLifecycle(t *testing.T) {
	dsn := os.Getenv("ORION_PG_SMOKE_DSN")
	if dsn == "" {
		t.Skip("ORION_PG_SMOKE_DSN not set; skipping live PostgreSQL idempotency test")
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("create pool: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("postgres unavailable: %v", err)
	}

	schema := fmt.Sprintf("orion_idem_%d", time.Now().UnixNano())
	store, err := NewForSchema(pool, schema, WithTTL(time.Hour))
	if err != nil {
		t.Fatalf("NewForSchema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
	})

	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	claimed, err := store.Claim(ctx, "msg-1", "op-1", "handler-a")
	if err != nil || !claimed {
		t.Fatalf("first Claim = %v, %v", claimed, err)
	}
	claimed, err = store.Claim(ctx, "msg-1", "op-1", "handler-a")
	if err != nil || claimed {
		t.Fatalf("duplicate Claim = %v, %v", claimed, err)
	}

	processed, err := store.IsProcessed(ctx, "msg-1")
	if err != nil || !processed {
		t.Fatalf("IsProcessed(msg-1) = %v, %v", processed, err)
	}
	processed, err = store.IsProcessed(ctx, "missing")
	if err != nil || processed {
		t.Fatalf("IsProcessed(missing) = %v, %v", processed, err)
	}

	record, err := store.Get(ctx, "msg-1")
	if err != nil {
		t.Fatalf("Get(msg-1): %v", err)
	}
	if record == nil || record.MessageID != "msg-1" || record.OperationID != "op-1" || record.Handler != "handler-a" {
		t.Fatalf("record = %+v", record)
	}
	if len(record.Result) != 0 {
		t.Fatalf("initial result = %s", record.Result)
	}

	absent, err := store.Get(ctx, "missing")
	if err != nil || absent != nil {
		t.Fatalf("Get(missing) = %+v, %v", absent, err)
	}

	result := []byte(`{"status":"done"}`)
	if err := store.MarkProcessed(ctx, "msg-1", "op-1", "handler-a", result); err != nil {
		t.Fatalf("MarkProcessed update: %v", err)
	}
	record, err = store.Get(ctx, "msg-1")
	if err != nil {
		t.Fatalf("Get after update: %v", err)
	}
	var stored map[string]string
	if err := json.Unmarshal(record.Result, &stored); err != nil {
		t.Fatalf("decode stored result %q: %v", record.Result, err)
	}
	if stored["status"] != "done" {
		t.Fatalf("stored result = %s", record.Result)
	}

	if err := store.MarkProcessed(ctx, "msg-2", "op-2", "handler-b", nil); err != nil {
		t.Fatalf("MarkProcessed insert: %v", err)
	}

	if _, err := store.Claim(ctx, "msg-3", "op-3", "handler-c"); err != nil {
		t.Fatalf("Claim msg-3: %v", err)
	}
	if _, err := pool.Exec(ctx, "UPDATE "+store.table+" SET expires_at = NOW() - INTERVAL '1 hour' WHERE message_id = 'msg-3'"); err != nil {
		t.Fatalf("expire msg-3: %v", err)
	}
	claimed, err = store.Claim(ctx, "msg-3", "op-4", "handler-c")
	if err != nil || !claimed {
		t.Fatalf("Claim expired msg-3 = %v, %v", claimed, err)
	}

	if _, err := pool.Exec(ctx, "UPDATE "+store.table+" SET expires_at = NOW() - INTERVAL '1 hour' WHERE message_id = 'msg-2'"); err != nil {
		t.Fatalf("expire msg-2: %v", err)
	}
	processed, err = store.IsProcessed(ctx, "msg-2")
	if err != nil || processed {
		t.Fatalf("IsProcessed(expired) = %v, %v", processed, err)
	}
	removed, err := store.Cleanup(ctx)
	if err != nil || removed < 1 {
		t.Fatalf("Cleanup = %d, %v", removed, err)
	}
}
