package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/horizon/orion/libs/go/kit/authn"
	"github.com/horizon/orion/services/orion-identity/internal/domain"
	"github.com/horizon/orion/services/orion-identity/internal/ports"
)

type fakeRows struct {
	rows [][]any
	err  error
	idx  int
}

func (r *fakeRows) Close() {}

func (r *fakeRows) Err() error { return r.err }

func (r *fakeRows) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }

func (r *fakeRows) FieldDescriptions() []pgconn.FieldDescription { return nil }

func (r *fakeRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.idx == 0 || r.idx > len(r.rows) {
		return errors.New("scan called without a current row")
	}
	return assignValues(dest, r.rows[r.idx-1])
}

func (r *fakeRows) Values() ([]any, error) {
	if r.idx == 0 || r.idx > len(r.rows) {
		return nil, errors.New("values called without a current row")
	}
	return r.rows[r.idx-1], nil
}

func (r *fakeRows) RawValues() [][]byte { return nil }

func (r *fakeRows) Conn() *pgx.Conn { return nil }

type fakeRow struct {
	values []any
	err    error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	return assignValues(dest, r.values)
}

func assignValues(dest []any, values []any) error {
	if len(dest) != len(values) {
		return fmt.Errorf("scan destination count %d does not match value count %d", len(dest), len(values))
	}
	for i, target := range dest {
		pointer := reflect.ValueOf(target)
		if pointer.Kind() != reflect.Ptr || pointer.IsNil() {
			return fmt.Errorf("destination %d is not a pointer", i)
		}
		value := reflect.ValueOf(values[i])
		if !value.IsValid() {
			pointer.Elem().Set(reflect.Zero(pointer.Elem().Type()))
			continue
		}
		if value.Type().AssignableTo(pointer.Elem().Type()) {
			pointer.Elem().Set(value)
			continue
		}
		if value.Type().ConvertibleTo(pointer.Elem().Type()) {
			pointer.Elem().Set(value.Convert(pointer.Elem().Type()))
			continue
		}
		return fmt.Errorf("cannot assign %T to %T", values[i], target)
	}
	return nil
}

type fakeQueryResult struct {
	rows [][]any
	err  error
}

type fakeExecResult struct {
	tag pgconn.CommandTag
	err error
}

type fakeExecCall struct {
	sql  string
	args []any
}

type fakePool struct {
	queries       []fakeQueryResult
	queryCalls    []string
	queryRowQueue []fakeRow
	queryRowCalls []string
	execs         []fakeExecResult
	execCalls     []fakeExecCall
}

func (p *fakePool) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	p.queryCalls = append(p.queryCalls, sql)
	if len(p.queries) == 0 {
		return nil, errors.New("unexpected query")
	}
	result := p.queries[0]
	p.queries = p.queries[1:]
	if result.err != nil {
		return nil, result.err
	}
	return &fakeRows{rows: result.rows}, nil
}

func (p *fakePool) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	p.queryRowCalls = append(p.queryRowCalls, sql)
	if len(p.queryRowQueue) == 0 {
		return fakeRow{err: errors.New("unexpected query row")}
	}
	row := p.queryRowQueue[0]
	p.queryRowQueue = p.queryRowQueue[1:]
	return row
}

func (p *fakePool) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	p.execCalls = append(p.execCalls, fakeExecCall{sql: sql, args: args})
	if len(p.execs) == 0 {
		return pgconn.CommandTag{}, errors.New("unexpected exec")
	}
	result := p.execs[0]
	p.execs = p.execs[1:]
	return result.tag, result.err
}

func newFakeStore() (*Store, *fakePool) {
	pool := &fakePool{}
	return &Store{pool: pool, schema: "orion_identity"}, pool
}

func TestQueryQualifiesTable(t *testing.T) {
	store, _ := newFakeStore()
	if got := store.q("identity_users"); got != "orion_identity.identity_users" {
		t.Fatalf("q = %q", got)
	}
}

func TestFindUserByUsername(t *testing.T) {
	store, pool := newFakeStore()
	pool.queryRowQueue = []fakeRow{{values: []any{"usr_1", "alice", "$2a$hash"}}}
	pool.queries = []fakeQueryResult{
		{rows: [][]any{
			{"proj_1", "admin", "one"},
			{"proj_1", "member", "one"},
			{"proj_2", "reader", "two"},
		}},
		{rows: [][]any{{"admin"}, {"member"}}},
	}

	user, data, ok := store.FindUserByUsername(context.Background(), "alice")
	if !ok {
		t.Fatal("user not found")
	}
	if user.ID != "usr_1" || user.Username != "alice" || user.Password != "$2a$hash" {
		t.Fatalf("user = %#v", user)
	}
	if len(data.UserRolesByProject["proj_1"]) != 2 || len(data.UserRolesByProject["proj_2"]) != 1 {
		t.Fatalf("roles = %#v", data.UserRolesByProject)
	}
	if data.Projects["proj_1"].Name != "one" || data.Projects["proj_2"].ID != "proj_2" {
		t.Fatalf("projects = %#v", data.Projects)
	}
	if len(data.SystemRoles) != 2 || data.SystemRoles[0] != authn.RoleAdmin {
		t.Fatalf("system roles = %#v", data.SystemRoles)
	}
}

func TestFindUserByUsernameFailures(t *testing.T) {
	ctx := context.Background()

	t.Run("user query", func(t *testing.T) {
		store, pool := newFakeStore()
		pool.queryRowQueue = []fakeRow{{err: pgx.ErrNoRows}}
		if _, _, ok := store.FindUserByUsername(ctx, "alice"); ok {
			t.Fatal("expected not found")
		}
	})

	t.Run("project roles query", func(t *testing.T) {
		store, pool := newFakeStore()
		pool.queryRowQueue = []fakeRow{{values: []any{"usr_1", "alice", "hash"}}}
		pool.queries = []fakeQueryResult{{err: errors.New("query failed")}}
		if _, _, ok := store.FindUserByUsername(ctx, "alice"); ok {
			t.Fatal("expected not found")
		}
	})

	t.Run("project role scan", func(t *testing.T) {
		store, pool := newFakeStore()
		pool.queryRowQueue = []fakeRow{{values: []any{"usr_1", "alice", "hash"}}}
		pool.queries = []fakeQueryResult{{rows: [][]any{{struct{}{}, "admin", "one"}}}}
		if _, _, ok := store.FindUserByUsername(ctx, "alice"); ok {
			t.Fatal("expected not found")
		}
	})

	t.Run("project roles iteration", func(t *testing.T) {
		store, pool := newFakeStore()
		pool.queryRowQueue = []fakeRow{{values: []any{"usr_1", "alice", "hash"}}}
		pool.queries = []fakeQueryResult{{rows: [][]any{}, err: errors.New("iteration failed")}}
		if _, _, ok := store.FindUserByUsername(ctx, "alice"); ok {
			t.Fatal("expected not found")
		}
	})

	t.Run("system roles query", func(t *testing.T) {
		store, pool := newFakeStore()
		pool.queryRowQueue = []fakeRow{{values: []any{"usr_1", "alice", "hash"}}}
		pool.queries = []fakeQueryResult{{rows: [][]any{}}, {err: errors.New("query failed")}}
		if _, _, ok := store.FindUserByUsername(ctx, "alice"); ok {
			t.Fatal("expected not found")
		}
	})

	t.Run("system role scan", func(t *testing.T) {
		store, pool := newFakeStore()
		pool.queryRowQueue = []fakeRow{{values: []any{"usr_1", "alice", "hash"}}}
		pool.queries = []fakeQueryResult{{rows: [][]any{}}, {rows: [][]any{{struct{}{}}}}}
		if _, _, ok := store.FindUserByUsername(ctx, "alice"); ok {
			t.Fatal("expected not found")
		}
	})
}

func TestSaveToken(t *testing.T) {
	store, pool := newFakeStore()
	expires := time.Now().UTC().Add(time.Hour)
	record := domain.TokenRecord{Token: authn.Token{
		Value:     "tok_1",
		Actor:     authn.Actor{UserID: "usr_1"},
		IssuedAt:  expires.Add(-time.Hour),
		ExpiresAt: expires,
	}}
	pool.execs = []fakeExecResult{{tag: pgconn.NewCommandTag("INSERT 0 1")}}

	if err := store.SaveToken(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	if len(pool.execCalls) != 1 {
		t.Fatalf("exec calls = %d", len(pool.execCalls))
	}
	args := pool.execCalls[0].args
	if args[0] != "tok_1" || args[1] != "usr_1" {
		t.Fatalf("args = %#v", args)
	}
	var payload authn.Token
	if err := json.Unmarshal(args[2].([]byte), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Value != "tok_1" {
		t.Fatalf("payload = %#v", payload)
	}

	pool.execs = []fakeExecResult{{err: errors.New("insert failed")}}
	if err := store.SaveToken(context.Background(), record); err == nil {
		t.Fatal("exec error not propagated")
	}
}

func TestFindToken(t *testing.T) {
	store, pool := newFakeStore()
	payload, err := json.Marshal(authn.Token{Value: "tok_1", Actor: authn.Actor{UserID: "usr_1"}})
	if err != nil {
		t.Fatal(err)
	}
	pool.queryRowQueue = []fakeRow{{values: []any{payload, time.Now().Add(time.Hour)}}}

	record, ok := store.FindToken(context.Background(), "tok_1")
	if !ok || record.Token.Value != "tok_1" {
		t.Fatalf("record = %#v ok = %v", record, ok)
	}

	pool.queryRowQueue = []fakeRow{{values: []any{payload, time.Now().Add(-time.Hour)}}}
	if _, ok := store.FindToken(context.Background(), "tok_1"); ok {
		t.Fatal("expired token must not be found")
	}

	pool.queryRowQueue = []fakeRow{{values: []any{[]byte("{"), time.Now().Add(time.Hour)}}}
	if _, ok := store.FindToken(context.Background(), "tok_bad"); ok {
		t.Fatal("invalid payload must not be found")
	}

	pool.queryRowQueue = []fakeRow{{err: pgx.ErrNoRows}}
	if _, ok := store.FindToken(context.Background(), "tok_missing"); ok {
		t.Fatal("missing token must not be found")
	}
}

func TestAppendAuditDefaultsAndFailure(t *testing.T) {
	store, pool := newFakeStore()
	pool.execs = []fakeExecResult{{tag: pgconn.NewCommandTag("INSERT 0 1")}}

	record := AuditRecord{ActorID: "usr_1", Operation: "test"}
	if err := store.AppendAudit(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	args := pool.execCalls[0].args
	for _, index := range []int{10, 11, 12} {
		if string(args[index].(json.RawMessage)) != "{}" {
			t.Fatalf("arg %d = %q, want {}", index, args[index])
		}
	}

	record.Metadata = []byte(`{"k":"v"}`)
	record.BeforeState = []byte(`{"a":1}`)
	record.AfterState = []byte(`{"b":2}`)
	pool.execs = []fakeExecResult{{tag: pgconn.NewCommandTag("INSERT 0 1")}}
	if err := store.AppendAudit(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	args = pool.execCalls[1].args
	if string(args[10].(json.RawMessage)) != `{"k":"v"}` {
		t.Fatalf("metadata = %q", args[10])
	}

	pool.execs = []fakeExecResult{{err: errors.New("insert failed")}}
	if err := store.AppendAudit(context.Background(), record); err == nil {
		t.Fatal("exec error not propagated")
	}
}

func TestListUsers(t *testing.T) {
	store, pool := newFakeStore()
	pool.queries = []fakeQueryResult{{rows: [][]any{{"usr_1", "alice", "hash"}, {"usr_2", "bob", "hash2"}}}}

	users, err := store.ListUsers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 2 || users[1].Username != "bob" {
		t.Fatalf("users = %#v", users)
	}

	pool.queries = []fakeQueryResult{{err: errors.New("query failed")}}
	if _, err := store.ListUsers(context.Background()); err == nil {
		t.Fatal("query error not propagated")
	}

	pool.queries = []fakeQueryResult{{rows: [][]any{{"usr_1", struct{}{}, "hash"}}}}
	if _, err := store.ListUsers(context.Background()); err == nil {
		t.Fatal("scan error not propagated")
	}

	pool.queries = []fakeQueryResult{{rows: [][]any{}, err: errors.New("iteration failed")}}
	if _, err := store.ListUsers(context.Background()); err == nil {
		t.Fatal("iteration error not propagated")
	}
}

func TestGetUserByID(t *testing.T) {
	store, pool := newFakeStore()
	pool.queryRowQueue = []fakeRow{{values: []any{"usr_1", "alice", "hash"}}}

	user, err := store.GetUserByID(context.Background(), "usr_1")
	if err != nil || user.Username != "alice" {
		t.Fatalf("user = %#v err = %v", user, err)
	}

	pool.queryRowQueue = []fakeRow{{err: pgx.ErrNoRows}}
	if _, err := store.GetUserByID(context.Background(), "usr_missing"); !errors.Is(err, ports.ErrUserRecordNotFound) {
		t.Fatalf("error = %v, want ErrUserRecordNotFound", err)
	}

	pool.queryRowQueue = []fakeRow{{err: errors.New("query failed")}}
	if _, err := store.GetUserByID(context.Background(), "usr_1"); err == nil {
		t.Fatal("query error not propagated")
	}
}

func TestSaveUser(t *testing.T) {
	store, pool := newFakeStore()
	pool.execs = []fakeExecResult{{tag: pgconn.NewCommandTag("INSERT 0 1")}}
	if err := store.SaveUser(context.Background(), domain.User{ID: "usr_1", Username: "alice", Password: "hash"}); err != nil {
		t.Fatal(err)
	}
	if args := pool.execCalls[0].args; args[0] != "usr_1" || args[1] != "alice" || args[2] != "hash" {
		t.Fatalf("args = %#v", args)
	}

	pool.execs = []fakeExecResult{{err: errors.New("insert failed")}}
	if err := store.SaveUser(context.Background(), domain.User{ID: "usr_2"}); err == nil {
		t.Fatal("exec error not propagated")
	}
}

func TestDeleteUser(t *testing.T) {
	store, pool := newFakeStore()

	pool.execs = []fakeExecResult{{tag: pgconn.NewCommandTag("DELETE 1")}}
	if err := store.DeleteUser(context.Background(), "usr_1"); err != nil {
		t.Fatal(err)
	}

	pool.execs = []fakeExecResult{{tag: pgconn.NewCommandTag("DELETE 0")}}
	if err := store.DeleteUser(context.Background(), "usr_missing"); !errors.Is(err, ports.ErrUserRecordNotFound) {
		t.Fatalf("error = %v, want ErrUserRecordNotFound", err)
	}

	pool.execs = []fakeExecResult{{err: errors.New("delete failed")}}
	if err := store.DeleteUser(context.Background(), "usr_1"); err == nil {
		t.Fatal("exec error not propagated")
	}
}

func TestListProjects(t *testing.T) {
	store, pool := newFakeStore()
	pool.queries = []fakeQueryResult{{rows: [][]any{{"proj_1", "one"}, {"proj_2", "two"}}}}

	projects, err := store.ListProjects(context.Background())
	if err != nil || len(projects) != 2 || projects[0].Name != "one" {
		t.Fatalf("projects = %#v err = %v", projects, err)
	}

	pool.queries = []fakeQueryResult{{err: errors.New("query failed")}}
	if _, err := store.ListProjects(context.Background()); err == nil {
		t.Fatal("query error not propagated")
	}

	pool.queries = []fakeQueryResult{{rows: [][]any{{struct{}{}, "one"}}}}
	if _, err := store.ListProjects(context.Background()); err == nil {
		t.Fatal("scan error not propagated")
	}

	pool.queries = []fakeQueryResult{{rows: [][]any{}, err: errors.New("iteration failed")}}
	if _, err := store.ListProjects(context.Background()); err == nil {
		t.Fatal("iteration error not propagated")
	}
}

func TestGetProject(t *testing.T) {
	store, pool := newFakeStore()
	pool.queryRowQueue = []fakeRow{{values: []any{"proj_1", "one"}}}
	project, err := store.GetProject(context.Background(), "proj_1")
	if err != nil || project.Name != "one" {
		t.Fatalf("project = %#v err = %v", project, err)
	}

	pool.queryRowQueue = []fakeRow{{err: pgx.ErrNoRows}}
	if _, err := store.GetProject(context.Background(), "proj_missing"); !errors.Is(err, ports.ErrProjectRecordNotFound) {
		t.Fatalf("error = %v, want ErrProjectRecordNotFound", err)
	}

	pool.queryRowQueue = []fakeRow{{err: errors.New("query failed")}}
	if _, err := store.GetProject(context.Background(), "proj_1"); err == nil {
		t.Fatal("query error not propagated")
	}
}

func TestSaveProject(t *testing.T) {
	store, pool := newFakeStore()
	pool.execs = []fakeExecResult{{tag: pgconn.NewCommandTag("INSERT 0 1")}}
	if err := store.SaveProject(context.Background(), domain.Project{ID: "proj_1", Name: "one"}); err != nil {
		t.Fatal(err)
	}
	if args := pool.execCalls[0].args; args[0] != "proj_1" || args[1] != "one" {
		t.Fatalf("args = %#v", args)
	}

	pool.execs = []fakeExecResult{{err: errors.New("insert failed")}}
	if err := store.SaveProject(context.Background(), domain.Project{ID: "proj_2"}); err == nil {
		t.Fatal("exec error not propagated")
	}
}

func TestDeleteProject(t *testing.T) {
	store, pool := newFakeStore()
	pool.execs = []fakeExecResult{{tag: pgconn.NewCommandTag("DELETE 1")}}
	if err := store.DeleteProject(context.Background(), "proj_1"); err != nil {
		t.Fatal(err)
	}

	pool.execs = []fakeExecResult{{tag: pgconn.NewCommandTag("DELETE 0")}}
	if err := store.DeleteProject(context.Background(), "proj_missing"); !errors.Is(err, ports.ErrProjectRecordNotFound) {
		t.Fatalf("error = %v, want ErrProjectRecordNotFound", err)
	}

	pool.execs = []fakeExecResult{{err: errors.New("delete failed")}}
	if err := store.DeleteProject(context.Background(), "proj_1"); err == nil {
		t.Fatal("exec error not propagated")
	}
}

func TestAssignProjectRole(t *testing.T) {
	store, pool := newFakeStore()
	assignment := domain.ProjectRoleAssignment{UserID: "usr_1", ProjectID: "proj_1", Role: authn.RoleMember}
	pool.execs = []fakeExecResult{{tag: pgconn.NewCommandTag("INSERT 0 1")}}

	if err := store.AssignProjectRole(context.Background(), assignment); err != nil {
		t.Fatal(err)
	}
	if args := pool.execCalls[0].args; args[0] != "usr_1" || args[1] != "proj_1" || args[2] != authn.RoleMember {
		t.Fatalf("args = %#v", args)
	}

	pool.execs = []fakeExecResult{{err: errors.New("insert failed")}}
	if err := store.AssignProjectRole(context.Background(), assignment); err == nil {
		t.Fatal("exec error not propagated")
	}
}
