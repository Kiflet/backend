package databasetest

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/platform/database"
)

type truck struct {
	Plate string
	Note  *string
}

// load is a row with a table embedded in it.
type load struct {
	Number int64
	Truck  truck
}

func TestQueries(t *testing.T) {
	p, ctx := New(), t.Context()
	p.Finds["ListLoads"] = []any{load{Number: 7, Truck: truck{Plate: "3-A1"}}, load{Number: 8, Truck: truck{Plate: "3-A2"}}}
	p.Finds["CountLoads"] = []any{int64(2)}
	p.Makes["BookLoad"] = func(args []any) any { return As[int64](args) + 1 }

	found, err := p.Query(ctx, "-- name: ListLoads :many\nSELECT", "3-A%", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer found.Close()
	var got []load
	for found.Next() {
		var l load
		if err := found.Scan(&l.Number, &l.Truck.Plate, &l.Truck.Note); err != nil {
			t.Fatal(err)
		}
		got = append(got, l)
	}
	if err := found.Err(); err != nil || !slices.Equal(got, []load{{7, truck{Plate: "3-A1"}}, {8, truck{Plate: "3-A2"}}}) {
		t.Errorf("found %+v, %v", got, err)
	}
	if asked := Last[truck](t, p, "ListLoads"); asked != (truck{Plate: "3-A%"}) {
		t.Errorf("asked for %+v", asked)
	}

	var n int64
	if err := p.QueryRow(ctx, "-- name: CountLoads :one\n").Scan(&n); err != nil || n != 2 {
		t.Errorf("counted %d, %v", n, err)
	}
	if err := p.QueryRow(ctx, "-- name: BookLoad :one\n", int64(40)).Scan(&n); err != nil || n != 41 {
		t.Errorf("booked %d, %v", n, err)
	}
	if err := p.QueryRow(ctx, "-- name: GetLoad :one\n").Scan(&n); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("a load that isn't there: %v", err)
	}
	if !slices.Equal(p.Ran, []string{"ListLoads", "CountLoads", "BookLoad", "GetLoad"}) || p.Did("DropLoads") {
		t.Errorf("ran %v", p.Ran)
	}
}

func TestChanges(t *testing.T) {
	p := New()
	p.Changes["Gone"] = 0
	for name, want := range map[string]int64{"Gone": 0, "There": 1} {
		if tag, err := p.Exec(t.Context(), "-- name: "+name+" :execrows\n"); err != nil || tag.RowsAffected() != want {
			t.Errorf("%s: %d rows, %v; want %d", name, tag.RowsAffected(), err, want)
		}
	}
}

func TestTransactions(t *testing.T) {
	down := errors.New("the connection was lost")
	for name, c := range map[string]struct {
		fails string
		kept  bool
	}{"nothing fails": {kept: true}, "a query fails": {fails: "Change"}, "the end fails": {fails: End}} {
		p := New()
		if c.fails != "" {
			p.Fails[c.fails] = down
		}
		err := p.InTx(t.Context(), func(ctx context.Context, tx *database.Tx) error {
			_, err := tx.Exec(ctx, "-- name: Change :exec\n")
			return err
		})
		if errors.Is(err, down) == c.kept || p.Kept("Change") != c.kept {
			t.Errorf("%s: %v, kept %v", name, err, p.Kept("Change"))
		}
	}
	p, read := New(), 0
	err := errors.Join(
		p.Snapshot(t.Context(), func(context.Context, database.Conn) error { read++; return nil }),
		p.FromCopy(t.Context(), func(context.Context) error { read++; return nil }),
	)
	if err != nil || read != 2 || p.Committed {
		t.Errorf("read %d times, %v", read, err)
	}
}
