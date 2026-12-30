package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
)

// ErrPooled is the refusal of an address that leads to a connection
// pooler instead of to Postgres.
var ErrPooled = errors.New("the direct database address leads to a connection pooler: " +
	"set DATABASE_DIRECT_URL to Postgres itself")

// directTimeout is how long opening a connection may take, so that a
// database that has gone away is given up on and tried again.
const directTimeout = 10 * time.Second

// Direct opens connections to Postgres itself, past PgBouncer, for what
// lasts as long as its session: the locks that choose a leader, LISTEN,
// and migrations. In PgBouncer's transaction mode each statement may run
// in another session, where a lock is held by nobody in particular, and
// two processes could lead at once with no error. Locks that end with
// their transaction (pg_advisory_xact_lock), NOTIFY and everything else
// belong on the pool.
type Direct struct {
	config *pgx.ConnConfig
}

// NewDirect opens connections to url, or, when it is empty, to where the
// pool's go: without PgBouncer both are Postgres.
func NewDirect(url string, pool *pgxpool.Pool) (*Direct, error) {
	if url == "" {
		return &Direct{config: pool.Config().ConnConfig}, nil
	}
	config, err := pgx.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("DATABASE_DIRECT_URL: %w", err)
	}
	watch(config)
	return &Direct{config: config}, nil
}

// Open returns a connection of the caller's own, to close when done:
// closing it lets go of its locks. It fails with ErrPooled when a pooler
// answers.
func (d *Direct) Open(ctx context.Context) (*pgx.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, directTimeout)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, d.config.Copy())
	if err != nil {
		return nil, err
	}
	// Postgres tells a client which process serves it as they connect. A
	// pooler answers for itself, with a number of its own.
	var serving uint32
	err = conn.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&serving)
	if err == nil && serving != conn.PgConn().PID() {
		err = ErrPooled
	}
	if err != nil {
		return nil, errors.Join(err, conn.Close(context.WithoutCancel(ctx)))
	}
	return conn, nil
}

// Copies is how many copies of the database there should be: the addresses
// beside the main one's.
func (d *Direct) Copies() int {
	hosts := map[string]bool{d.config.Host: true}
	for _, f := range d.config.Fallbacks {
		hosts[f.Host] = true
	}
	return len(hosts) - 1
}

// DB is the same address for goose, which works on a database/sql handle.
// The caller closes it.
func (d *Direct) DB() *sql.DB {
	return stdlib.OpenDB(*d.config)
}
