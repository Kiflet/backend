//go:build integration

package integration

import (
	"context"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
)

// TestNoCopyToRead (operations): two addresses are named, as with a copy of
// the database, and neither is one that follows the main database: reports
// read the main one. scripts/machines-check.sh has a real copy.
func TestNoCopyToRead(t *testing.T) {
	u, err := url.Parse(directURL)
	if err != nil {
		t.Fatal(err)
	}
	u.Host = "127.0.0.1:" + u.Port() + ",localhost:" + u.Port()
	direct, err := database.NewDirect(u.String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(database.ForEveryCompany(context.Background()))
	defer cancel()
	raw, err := pgxpool.New(ctx, directURL)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	copied, err := direct.Copy(ctx, raw, logger.Discard())
	if err != nil || copied == nil {
		t.Fatalf("no copy among two addresses: %v", err)
	}
	stopped := make(chan struct{})
	go func() { defer close(stopped); copied.Watch(ctx) }()
	pool := database.Guard(raw, copied)

	var reads []bool
	for range 5 {
		time.Sleep(100 * time.Millisecond)
		err := pool.FromCopy(ctx, func(ctx context.Context) error {
			tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
			if err != nil {
				return err
			}
			defer tx.Rollback(ctx) //nolint:errcheck // read only
			var isCopy bool
			err = tx.QueryRow(ctx, "SELECT pg_is_in_recovery()").Scan(&isCopy)
			reads = append(reads, isCopy)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(reads, make([]bool, 5)) {
		t.Errorf("read a copy, or read twice: %v", reads)
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Error("it doesn't stop watching")
	}
}
