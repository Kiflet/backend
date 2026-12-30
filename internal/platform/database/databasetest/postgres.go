// Package databasetest plays Postgres for the unit tests of what runs queries. Each query,
// by its name in the queries' file, finds what the test says; what it was given is kept for
// the test to look at. What a query does to real rows is for the integration tests.
package databasetest

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/platform/database"
)

// End is what the end of a transaction is called in Fails.
const End = "the end"

// Postgres is the database, and a transaction on it.
type Postgres struct {
	pgx.Tx
	// Finds are the rows that a query finds: each a struct with a field for each column, or
	// the value itself of a query for one column.
	Finds map[string][]any
	// Makes answer a query with one row, made of what it was given.
	Makes map[string]func(args []any) any
	// Changes are how many rows a query changes; one, unless it says.
	Changes map[string]int
	// Fails are the errors of the queries, by their names, and of the transaction's End.
	Fails map[string]error
	// Gave is what each query was given, each time that it ran.
	Gave map[string][][]any
	// Ran are the queries that ran, in order.
	Ran []string
	// Committed says whether the last transaction was kept.
	Committed bool
}

// New makes a Postgres that finds nothing.
func New() *Postgres {
	return &Postgres{
		Finds: map[string][]any{}, Makes: map[string]func([]any) any{}, Changes: map[string]int{},
		Fails: map[string]error{}, Gave: map[string][][]any{},
	}
}

// Did says whether a query ran.
func (p *Postgres) Did(query string) bool { return slices.Contains(p.Ran, query) }

// Kept says whether a query ran and what it was part of was kept.
func (p *Postgres) Kept(query string) bool { return p.Did(query) && p.Committed }

// Last is what a query was given the last time that it ran, as the store's type for it.
func Last[T any](t testing.TB, p *Postgres, query string) T {
	t.Helper()
	gave := p.Gave[query]
	if len(gave) == 0 {
		t.Fatalf("%s never ran: %v", query, p.Ran)
	}
	return As[T](gave[len(gave)-1])
}

// As is a query's parameters again, from what the store passed on: a struct with a field for
// each, or the only one.
func As[T any](args []any) T {
	var out T
	to := reflect.ValueOf(&out).Elem()
	if len(args) == 1 && reflect.TypeOf(args[0]) == to.Type() {
		to.Set(reflect.ValueOf(args[0]))
		return out
	}
	for i, a := range args {
		if a != nil {
			to.Field(i).Set(reflect.ValueOf(a))
		}
	}
	return out
}

// InTx is database.Pool's.
func (p *Postgres) InTx(ctx context.Context, fn func(context.Context, *database.Tx) error) error {
	p.Committed = false
	return database.Run(ctx, p, fn)
}

// Snapshot is database.Pool's.
func (p *Postgres) Snapshot(ctx context.Context, read func(context.Context, database.Conn) error) error {
	return read(ctx, p)
}

// FromCopy is database.Pool's.
func (*Postgres) FromCopy(ctx context.Context, read func(context.Context) error) error {
	return read(ctx)
}

// Commit keeps the transaction.
func (p *Postgres) Commit(context.Context) error {
	p.Committed = p.Fails[End] == nil
	return p.Fails[End]
}

// Rollback does nothing: what wasn't committed isn't Kept.
func (*Postgres) Rollback(context.Context) error { return nil }

// query notes that one ran, and is what it finds.
func (p *Postgres) query(sql string, args []any) (name string, found []any, err error) {
	name, _, _ = strings.Cut(strings.TrimPrefix(sql, "-- name: "), " ")
	p.Ran, p.Gave[name] = append(p.Ran, name), append(p.Gave[name], args)
	if answer := p.Makes[name]; answer != nil {
		return name, []any{answer(args)}, p.Fails[name]
	}
	return name, p.Finds[name], p.Fails[name]
}

// Exec runs a query that finds nothing.
func (p *Postgres) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	name, _, err := p.query(sql, args)
	if n, ok := p.Changes[name]; ok && n == 0 {
		return pgconn.NewCommandTag("UPDATE 0"), err
	}
	return pgconn.NewCommandTag("UPDATE 1"), err
}

// QueryRow runs a query for one row.
func (p *Postgres) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	_, found, err := p.query(sql, args)
	if err == nil && len(found) == 0 {
		err = pgx.ErrNoRows
	}
	return &rows{of: found, at: 1, err: err}
}

// Query runs a query for any number of rows.
func (p *Postgres) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	_, found, err := p.query(sql, args)
	return &rows{of: found}, err
}

// rows are what a query found.
type rows struct {
	pgx.Rows
	of  []any
	at  int
	err error
}

func (r *rows) Next() bool { r.at++; return r.at <= len(r.of) }
func (*rows) Close()       {}
func (*rows) Err() error   { return nil }

func (r *rows) Scan(to ...any) error {
	if r.err != nil {
		return r.err
	}
	columns := []reflect.Value{reflect.ValueOf(r.of[r.at-1])}
	if len(to) > 1 {
		columns = columnsOf(columns[0])
	}
	for i, dest := range to {
		if columns[i].IsValid() {
			reflect.ValueOf(dest).Elem().Set(columns[i])
		}
	}
	return nil
}

// columnsOf are a row's columns, with those of a table that is embedded in it (sqlc.embed).
func columnsOf(row reflect.Value) []reflect.Value {
	var out []reflect.Value
	for i := range row.NumField() {
		f := row.Field(i)
		if f.Kind() == reflect.Struct && f.Type().PkgPath() == row.Type().PkgPath() {
			out = append(out, columnsOf(f)...)
			continue
		}
		out = append(out, f)
	}
	return out
}
