package database

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
)

// recorded is a transaction that keeps what happened to it.
type recorded struct {
	pgx.Tx
	did    []string
	commit error
}

func (r *recorded) Commit(context.Context) error {
	r.did = append(r.did, "commit")
	return r.commit
}

func (r *recorded) Rollback(context.Context) error {
	r.did = append(r.did, "rollback")
	return nil
}

func (r *recorded) step(name string) { r.did = append(r.did, name) }

func TestRun(t *testing.T) {
	no := errors.New("no")
	for _, c := range []struct {
		name               string
		fn, before, commit error
		want               []string
	}{
		{"commits", nil, nil, nil, []string{"fn", "before", "added", "commit", "after 1", "after 2", "rollback"}},
		{"fn fails", no, nil, nil, []string{"fn", "rollback"}},
		{"what comes before the commit fails", nil, no, nil, []string{"fn", "before", "rollback"}},
		{"the commit fails", nil, nil, no, []string{"fn", "before", "added", "commit", "rollback"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := &recorded{commit: c.commit}
			err := Run(t.Context(), r, func(_ context.Context, tx *Tx) error {
				r.step("fn")
				tx.AfterCommit(func() { r.step("after 1") })
				tx.AfterCommit(func() { r.step("after 2") })
				tx.BeforeCommit(func(context.Context) error {
					r.step("before")
					tx.BeforeCommit(func(context.Context) error { r.step("added"); return nil })
					return c.before
				})
				return c.fn
			})
			if want := errors.Join(c.fn, c.before, c.commit); (err != nil) != (want != nil) || err != nil && !errors.Is(err, no) {
				t.Errorf("error %v, want %v", err, want)
			}
			if !slices.Equal(r.did, c.want) {
				t.Errorf("it did %v, want %v", r.did, c.want)
			}
		})
	}
}

func TestOnce(t *testing.T) {
	type key string
	asked := 0
	next := func() int { asked++; return asked }
	tx := &Tx{}
	if a, b := Once(tx, key("a"), next), Once(tx, key("a"), next); a != 1 || b != 1 {
		t.Errorf("asked twice for one key: %d and %d, want 1 and 1", a, b)
	}
	if b := Once(tx, key("b"), next); b != 2 {
		t.Errorf("another key gives %d, want 2", b)
	}
	if again := Once(&Tx{}, key("a"), next); again != 3 {
		t.Errorf("another transaction gives %d, want 3", again)
	}
}
