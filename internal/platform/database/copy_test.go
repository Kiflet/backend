package database

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kiflet/backend/pkg/logger"
)

// A database without a copy has none to read.
func TestNoCopy(t *testing.T) {
	d, err := NewDirect("postgres://kiflet@10.0.0.5:5432/kiflet", nil)
	if err != nil {
		t.Fatal(err)
	}
	if c, err := d.Copy(t.Context(), nil, logger.Discard()); c != nil || err != nil {
		t.Errorf("a copy of one database: %v, %v", c, err)
	}
}

// Queries and read-only transactions go to the copy inside FromCopy, while
// the copy is current, and again to the main database when they fail there.
func TestFromCopy(t *testing.T) {
	copied := &Copy{pool: &pgxpool.Pool{}, log: logger.Discard()}
	p := &Pool{pool: &pgxpool.Pool{}, copy: copied}
	gone := errors.New("gone")
	asked := func(ctx context.Context, fails int) (from []string, err error) {
		err = p.FromCopy(ctx, func(ctx context.Context) error {
			on := "main"
			if p.reading(ctx) == copied.pool {
				on = "copy"
			}
			if p.beginning(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly}) != p.reading(ctx) {
				t.Errorf("a read-only transaction isn't on the %s", on)
			}
			if p.beginning(ctx, pgx.TxOptions{}) != p.pool {
				t.Error("a transaction that may write isn't on the main database")
			}
			if from = append(from, on); len(from) <= fails {
				return gone
			}
			return nil
		})
		return from, err
	}
	check := func(what string, ctx context.Context, fails int, want []string, wantErr error) {
		t.Helper()
		if from, err := asked(ctx, fails); !slices.Equal(from, want) || !errors.Is(err, wantErr) {
			t.Errorf("%s: asked %v: %v; want %v: %v", what, from, err, want, wantErr)
		}
	}
	check("behind", t.Context(), 0, []string{"main"}, nil)
	check("behind, and failing", t.Context(), 1, []string{"main"}, gone)
	copied.set(t.Context(), true)
	check("current", t.Context(), 0, []string{"copy"}, nil)
	check("failing", t.Context(), 1, []string{"copy", "main"}, nil)
	check("failing on both", t.Context(), 2, []string{"copy", "main"}, gone)
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	check("no one waiting", ended, 1, []string{"copy"}, gone)

	// The copy goes away while it is being read.
	var from []string
	err := p.FromCopy(t.Context(), func(ctx context.Context) error {
		if p.reading(ctx) == p.pool {
			from = append(from, "main")
			return nil
		}
		from = append(from, "copy")
		copied.set(ctx, false)
		<-ctx.Done()
		return ctx.Err()
	})
	if want := []string{"copy", "main"}; !slices.Equal(from, want) || err != nil {
		t.Errorf("gone while reading: asked %v: %v; want %v", from, err, want)
	}
	copied.set(t.Context(), true)
	p.copy = nil
	check("no copy", t.Context(), 0, []string{"main"}, nil)
	if p.reading(t.Context()) != p.pool {
		t.Error("a query outside FromCopy isn't on the main database")
	}
}
