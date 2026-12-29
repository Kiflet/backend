package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// What the queries do is tested on Postgres (tests/integration). Here is which
// of them a use case runs, and with what.

var now = time.Date(2026, time.November, 19, 12, 0, 0, 0, time.UTC)

func clock() time.Time { return now }

// run is a query that was run, by its name, and what it was given.
type run struct {
	query string
	args  []any
}

// given says whether a query was given a value, or a pointer to it.
func (r run) given(want any) bool {
	return slices.ContainsFunc(r.args, func(a any) bool {
		switch p := a.(type) {
		case *string:
			return p != nil && *p == want
		case *time.Time:
			return p != nil && *p == want
		}
		return a == want
	})
}

// fakeDB plays Postgres for a store. It remembers what was run and has no rows
// but the answer to whether a phone opted out.
type fakeDB struct {
	runs     []run
	optedOut bool
	// fails are the errors of queries, each the first time it is run.
	fails map[string]error
}

func (d *fakeDB) take(sql string, args []any) error {
	name, _, _ := strings.Cut(strings.TrimPrefix(sql, "-- name: "), " ")
	err := d.fails[name]
	delete(d.fails, name)
	d.runs = append(d.runs, run{name, args})
	return err
}

// ran are the names of the queries run.
func (d *fakeDB) ran() []string {
	names := make([]string, len(d.runs))
	for i, r := range d.runs {
		names[i] = r.query
	}
	return names
}

func (d *fakeDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, d.take(sql, args)
}

func (d *fakeDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("the database is down")
}

func (d *fakeDB) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	return row{d.optedOut, d.take(sql, args)}
}

type row struct {
	optedOut bool
	err      error
}

func (r row) Scan(to ...any) error {
	if out, ok := to[0].(*bool); ok && r.err == nil {
		*out = r.optedOut
	}
	return r.err
}
