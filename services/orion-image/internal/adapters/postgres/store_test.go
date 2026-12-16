package postgres

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/horizon/orion/services/orion-image/internal/domain"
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
	return &Store{pool: pool, schema: "orion_image"}, pool
}

func imageColumns(id, name string) []any {
	return []any{id, name, "active", "qcow2", "bare", "public", "x86_64", 1, int64(42), "checksum", "/tmp/" + id}
}

func TestQueryQualifiesTable(t *testing.T) {
	store, _ := newFakeStore()
	if got := store.q("images"); got != "orion_image.images" {
		t.Fatalf("q = %q", got)
	}
}

func TestListImages(t *testing.T) {
	store, pool := newFakeStore()
	pool.queries = []fakeQueryResult{{rows: [][]any{imageColumns("img_1", "one"), imageColumns("img_2", "two")}}}

	images, err := store.ListImages(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 2 || images[0].ID != "img_1" || images[1].Name != "two" {
		t.Fatalf("images = %#v", images)
	}

	pool.queries = []fakeQueryResult{{err: errors.New("query failed")}}
	if _, err := store.ListImages(context.Background()); err == nil {
		t.Fatal("query error not propagated")
	}

	pool.queries = []fakeQueryResult{{rows: [][]any{{struct{}{}}}}}
	if _, err := store.ListImages(context.Background()); err == nil {
		t.Fatal("scan error not propagated")
	}

	pool.queries = []fakeQueryResult{{rows: [][]any{}, err: errors.New("iteration failed")}}
	if _, err := store.ListImages(context.Background()); err == nil {
		t.Fatal("iteration error not propagated")
	}
}

func TestGetImage(t *testing.T) {
	store, pool := newFakeStore()
	pool.queryRowQueue = []fakeRow{{values: imageColumns("img_1", "one")}}

	img, err := store.GetImage(context.Background(), "img_1")
	if err != nil || img.Name != "one" || img.ChecksumSHA256 != "checksum" {
		t.Fatalf("image = %#v err = %v", img, err)
	}

	pool.queryRowQueue = []fakeRow{{err: pgx.ErrNoRows}}
	if _, err := store.GetImage(context.Background(), "img_missing"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("error = %v, want ErrNoRows", err)
	}

	pool.queryRowQueue = []fakeRow{{err: errors.New("query failed")}}
	if _, err := store.GetImage(context.Background(), "img_1"); err == nil {
		t.Fatal("query error not propagated")
	}
}

func TestSaveImage(t *testing.T) {
	store, pool := newFakeStore()
	pool.execs = []fakeExecResult{{tag: pgconn.NewCommandTag("INSERT 0 1")}}
	img := domain.Image{ID: "img_1", Name: "one", Status: "active", Path: "/tmp/img_1"}

	if err := store.SaveImage(context.Background(), img); err != nil {
		t.Fatal(err)
	}
	if len(pool.execCalls) != 1 {
		t.Fatalf("exec calls = %d", len(pool.execCalls))
	}
	if args := pool.execCalls[0].args; args[0] != "img_1" || args[1] != "one" || args[10] != "/tmp/img_1" {
		t.Fatalf("args = %#v", args)
	}

	pool.execs = []fakeExecResult{{err: errors.New("insert failed")}}
	if err := store.SaveImage(context.Background(), img); err == nil {
		t.Fatal("exec error not propagated")
	}
}

func TestDeleteImage(t *testing.T) {
	store, pool := newFakeStore()
	pool.execs = []fakeExecResult{{tag: pgconn.NewCommandTag("DELETE 1")}}
	if err := store.DeleteImage(context.Background(), "img_1"); err != nil {
		t.Fatal(err)
	}
	if args := pool.execCalls[0].args; args[0] != "img_1" {
		t.Fatalf("args = %#v", args)
	}

	pool.execs = []fakeExecResult{{err: errors.New("delete failed")}}
	if err := store.DeleteImage(context.Background(), "img_1"); err == nil {
		t.Fatal("exec error not propagated")
	}
}
