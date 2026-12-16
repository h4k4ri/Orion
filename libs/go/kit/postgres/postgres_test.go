package postgres

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestSchemaName(t *testing.T) {
	cases := map[string]string{
		"orion-placement": "orion_placement",
		"placement":       "placement",
		"a-b-c":           "a_b_c",
		"":                "",
	}
	for service, want := range cases {
		if got := schemaName(service); got != want {
			t.Fatalf("schemaName(%q) = %q, want %q", service, got, want)
		}
	}
}

func TestConnectRejectsInvalidDSN(t *testing.T) {
	pool, err := Connect(context.Background(), "://invalid")
	if err == nil {
		pool.Close()
		t.Fatal("expected invalid DSN error")
	}
	if pool != nil {
		t.Fatalf("expected nil pool, got %#v", pool)
	}
	if !strings.Contains(err.Error(), "pgxpool.New") {
		t.Fatalf("expected wrapped pool error, got %v", err)
	}
}

func TestConnectFailsWhenPingFails(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	pool, err := Connect(ctx, "postgres://orion:orion@127.0.0.1:1/orion?sslmode=disable&connect_timeout=1")
	if err == nil {
		pool.Close()
		t.Fatal("expected ping error")
	}
	if !strings.Contains(err.Error(), "postgres ping") {
		t.Fatalf("expected wrapped ping error, got %v", err)
	}
}

func TestApplyMigrationsFailsToAcquireConnection(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://orion:orion@127.0.0.1:1/orion?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	err = ApplyMigrations(ctx, pool, "placement", fstest.MapFS{}, "migrations")
	if err == nil || !strings.Contains(err.Error(), "acquire migration connection") {
		t.Fatalf("expected acquire error, got %v", err)
	}
}

type fakeRow struct {
	applied bool
	err     error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != 1 {
		return fmt.Errorf("unexpected scan destinations: %d", len(dest))
	}
	value, ok := dest[0].(*bool)
	if !ok {
		return fmt.Errorf("unexpected scan destination: %T", dest[0])
	}
	*value = r.applied
	return nil
}

type fakeTx struct {
	execFn      func(sql string) error
	commitErr   error
	rollbackErr error
	executed    []string
	committed   bool
	rolledBack  bool
}

func (t *fakeTx) Begin(context.Context) (pgx.Tx, error) {
	return nil, errors.New("nested transactions are not supported")
}

func (t *fakeTx) Commit(context.Context) error {
	t.committed = true
	return t.commitErr
}

func (t *fakeTx) Rollback(context.Context) error {
	t.rolledBack = true
	return t.rollbackErr
}

func (t *fakeTx) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, errors.New("unexpected CopyFrom")
}

func (t *fakeTx) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults { return nil }

func (t *fakeTx) LargeObjects() pgx.LargeObjects { return pgx.LargeObjects{} }

func (t *fakeTx) Prepare(context.Context, string, string) (*pgconn.StatementDescription, error) {
	return nil, errors.New("unexpected Prepare")
}

func (t *fakeTx) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	t.executed = append(t.executed, sql)
	if t.execFn != nil {
		if err := t.execFn(sql); err != nil {
			return pgconn.CommandTag{}, err
		}
	}
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}

func (t *fakeTx) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("unexpected Query")
}

func (t *fakeTx) QueryRow(context.Context, string, ...any) pgx.Row { return fakeRow{} }

func (t *fakeTx) Conn() *pgx.Conn { return nil }

type fakeConn struct {
	execFn    func(sql string, call int) error
	objects   func(sql string) pgx.Row
	beginErr  error
	tx        *fakeTx
	executed  []string
	unlocked  bool
	lockCalls int
}

func (c *fakeConn) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	c.executed = append(c.executed, sql)
	c.lockCalls++
	if strings.Contains(sql, "pg_advisory_unlock") {
		c.unlocked = true
	}
	if c.execFn != nil {
		if err := c.execFn(sql, c.lockCalls); err != nil {
			return pgconn.CommandTag{}, err
		}
	}
	return pgconn.NewCommandTag("SELECT 1"), nil
}

func (c *fakeConn) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	if c.objects != nil {
		return c.objects(sql)
	}
	return fakeRow{}
}

func (c *fakeConn) Begin(context.Context) (pgx.Tx, error) {
	if c.beginErr != nil {
		return nil, c.beginErr
	}
	if c.tx == nil {
		c.tx = &fakeTx{}
	}
	return c.tx, nil
}

func migrationFS(files map[string]string) fstest.MapFS {
	entries := make(fstest.MapFS, len(files)+1)
	entries["migrations"] = &fstest.MapFile{Mode: fs.ModeDir | 0o755}
	for name, body := range files {
		entries["migrations/"+name] = &fstest.MapFile{Data: []byte(body)}
	}
	return entries
}

func TestApplyMigrationsAppliesPendingFilesInOrder(t *testing.T) {
	conn := &fakeConn{}
	migrations := migrationFS(map[string]string{
		"002_second.sql": "CREATE TABLE second (id INT);",
		"001_first.sql":  "CREATE TABLE first (id INT);",
		"notes.txt":      "ignored",
	})
	if err := applyMigrations(context.Background(), conn, "orion-placement", migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(conn.executed[1], "CREATE SCHEMA IF NOT EXISTS orion_placement") {
		t.Fatalf("schema was not created with the normalized name: %s", conn.executed[1])
	}
	if !strings.Contains(conn.executed[2], "orion_placement.schema_migrations") {
		t.Fatalf("migration table was not created: %s", conn.executed[2])
	}
	if len(conn.tx.executed) != 4 {
		t.Fatalf("expected two migrations with two statements each, got %#v", conn.tx.executed)
	}
	if !strings.Contains(conn.tx.executed[0], "CREATE TABLE first") || !strings.Contains(conn.tx.executed[2], "CREATE TABLE second") {
		t.Fatalf("migrations were not applied in lexical order: %#v", conn.tx.executed)
	}
	if !strings.Contains(conn.tx.executed[1], "INSERT INTO orion_placement.schema_migrations") {
		t.Fatalf("migration was not recorded: %s", conn.tx.executed[1])
	}
	if !conn.unlocked {
		t.Fatal("advisory lock was not released")
	}
}

func TestApplyMigrationsSkipsAppliedFiles(t *testing.T) {
	conn := &fakeConn{
		objects: func(sql string) pgx.Row {
			if strings.Contains(sql, "$2") {
				return fakeRow{applied: true}
			}
			return fakeRow{}
		},
	}
	migrations := migrationFS(map[string]string{"001_first.sql": "SELECT 1;"})
	if err := applyMigrations(context.Background(), conn, "placement", migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	if conn.tx != nil && len(conn.tx.executed) != 0 {
		t.Fatalf("applied migration was executed again: %#v", conn.tx.executed)
	}
}

func TestApplyMigrationsWithoutFiles(t *testing.T) {
	conn := &fakeConn{}
	if err := applyMigrations(context.Background(), conn, "placement", migrationFS(nil), "migrations"); err != nil {
		t.Fatal(err)
	}
	if conn.tx != nil {
		t.Fatalf("no transaction should be started: %#v", conn.tx)
	}
}

func TestApplyMigrationsIgnoresUnlockErrors(t *testing.T) {
	conn := &fakeConn{
		execFn: func(sql string, _ int) error {
			if strings.Contains(sql, "pg_advisory_unlock") {
				return errors.New("connection already closed")
			}
			return nil
		},
	}
	if err := applyMigrations(context.Background(), conn, "placement", migrationFS(nil), "migrations"); err != nil {
		t.Fatalf("unlock failures must not fail the migration run: %v", err)
	}
}

type brokenEntry struct{ name string }

func (e brokenEntry) Name() string               { return e.name }
func (e brokenEntry) IsDir() bool                { return false }
func (e brokenEntry) Type() fs.FileMode          { return 0 }
func (e brokenEntry) Info() (fs.FileInfo, error) { return nil, errors.New("no info") }

type brokenFS struct {
	entries []fs.DirEntry
}

func (brokenFS) Open(string) (fs.File, error) { return nil, fs.ErrNotExist }

func (f brokenFS) ReadDir(string) ([]fs.DirEntry, error) { return f.entries, nil }

func TestApplyMigrationsFailures(t *testing.T) {
	sqlErr := errors.New("sql failure")
	cases := []struct {
		name    string
		conn    *fakeConn
		fsys    fs.FS
		wantErr string
		verify  func(t *testing.T, conn *fakeConn)
	}{
		{
			name: "lock failure",
			conn: &fakeConn{execFn: func(_ string, call int) error {
				if call == 1 {
					return sqlErr
				}
				return nil
			}},
			fsys:    migrationFS(nil),
			wantErr: "acquire migration lock",
			verify: func(t *testing.T, conn *fakeConn) {
				if conn.unlocked {
					t.Fatal("lock should not be released when acquisition failed")
				}
			},
		},
		{
			name: "schema creation failure",
			conn: &fakeConn{execFn: func(_ string, call int) error {
				if call == 2 {
					return sqlErr
				}
				return nil
			}},
			fsys:    migrationFS(nil),
			wantErr: "create schema",
		},
		{
			name: "migration table failure",
			conn: &fakeConn{execFn: func(_ string, call int) error {
				if call == 3 {
					return sqlErr
				}
				return nil
			}},
			fsys:    migrationFS(nil),
			wantErr: "ensure schema_migrations",
		},
		{
			name:    "unreadable migrations directory",
			conn:    &fakeConn{},
			fsys:    fstest.MapFS{},
			wantErr: "read migrations",
		},
		{
			name: "lookup failure",
			conn: &fakeConn{objects: func(string) pgx.Row {
				return fakeRow{err: sqlErr}
			}},
			fsys:    migrationFS(map[string]string{"001_first.sql": "SELECT 1;"}),
			wantErr: "migration lookup",
		},
		{
			name:    "unreadable migration body",
			conn:    &fakeConn{},
			fsys:    brokenFS{entries: []fs.DirEntry{brokenEntry{name: "001_first.sql"}}},
			wantErr: "read migration",
		},
		{
			name:    "begin failure",
			conn:    &fakeConn{beginErr: sqlErr},
			fsys:    migrationFS(map[string]string{"001_first.sql": "SELECT 1;"}),
			wantErr: "begin migration",
		},
		{
			name: "migration body failure",
			conn: &fakeConn{tx: &fakeTx{execFn: func(sql string) error {
				if strings.Contains(sql, "SELECT 1") {
					return sqlErr
				}
				return nil
			}}},
			fsys:    migrationFS(map[string]string{"001_first.sql": "SELECT 1;"}),
			wantErr: "execute migration",
			verify: func(t *testing.T, conn *fakeConn) {
				if !conn.tx.rolledBack {
					t.Fatal("failed migration must be rolled back")
				}
			},
		},
		{
			name: "record failure",
			conn: &fakeConn{tx: &fakeTx{execFn: func(sql string) error {
				if strings.Contains(sql, "INSERT INTO") {
					return sqlErr
				}
				return nil
			}}},
			fsys:    migrationFS(map[string]string{"001_first.sql": "SELECT 1;"}),
			wantErr: "record migration",
			verify: func(t *testing.T, conn *fakeConn) {
				if !conn.tx.rolledBack {
					t.Fatal("unrecorded migration must be rolled back")
				}
			},
		},
		{
			name:    "commit failure",
			conn:    &fakeConn{tx: &fakeTx{commitErr: sqlErr}},
			fsys:    migrationFS(map[string]string{"001_first.sql": "SELECT 1;"}),
			wantErr: "commit migration",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := applyMigrations(context.Background(), tc.conn, "placement", tc.fsys, "migrations")
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected %q error, got %v", tc.wantErr, err)
			}
			if tc.verify != nil {
				tc.verify(t, tc.conn)
			}
		})
	}
}
