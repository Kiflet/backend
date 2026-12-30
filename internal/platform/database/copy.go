package database

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/metrics"
)

// A copy of the database follows the main one, to take over from it
// (docs/deploy.md). Until then it answers what reads a lot and may be a few
// seconds old, the reports and the exports, so that they never slow
// dispatching: see Pool.FromCopy.

const (
	// copyConns is how many reads of the copy a process has at once, each with
	// a connection to Postgres itself, since no PgBouncer runs beside a copy.
	// More wait their turn: they are not worth the main database's time.
	copyConns = 4
	// copyCheck is how often the copy is asked how far it has come, and so
	// how far behind it may be.
	copyCheck = 5 * time.Second
)

// Copy is the copy of the database, while there is one to read.
type Copy struct {
	main, pool *pgxpool.Pool
	log        *slog.Logger
	// current is there while the copy had, at the last check, all that the
	// main database had at the one before.
	current atomic.Pointer[spell]
	// asked is the connection the checks use, which no read keeps from them.
	asked *pgx.Conn
}

// spell is a time the copy is current. The reads of it end with it: one that
// waits for a machine that has gone silent would wait for long.
type spell struct {
	ctx context.Context
	end context.CancelFunc
}

// Copy finds the copy among the addresses d names, or nil when they name one
// database only. It reads nothing until Watch runs.
func (d *Direct) Copy(ctx context.Context, main *pgxpool.Pool, log *slog.Logger) (*Copy, error) {
	if d.Copies() == 0 {
		return nil, nil
	}
	config, err := pgxpool.ParseConfig("")
	if err != nil {
		return nil, err
	}
	config.ConnConfig = d.config.Copy()
	config.ConnConfig.ValidateConnect = pgconn.ValidateConnectTargetSessionAttrsStandby
	config.MaxConns, config.MinConns, config.MaxConnIdleTime = copyConns, 0, time.Minute
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, err
	}
	return &Copy{main: main, pool: pool, log: log}, nil
}

// Watch keeps asking whether the copy is current, until ctx ends.
func (c *Copy) Watch(ctx context.Context) {
	defer c.pool.Close()
	defer c.set(ctx, false)
	defer c.hangUp(ctx)
	tick := time.NewTicker(copyCheck)
	defer tick.Stop()
	var had string // the main database, at the check before
	for {
		now, current, err := c.check(ctx, had)
		if ctx.Err() != nil {
			return
		}
		had = now
		if c.set(ctx, current) {
			if current {
				c.log.InfoContext(ctx, "reports and exports read the copy of the database")
			} else {
				c.log.WarnContext(ctx, "reports and exports read the main database: its copy is away or behind",
					logger.Err(err))
			}
		}
		if err != nil {
			// To connect to a copy again, wherever it is now.
			c.hangUp(ctx)
			c.pool.Reset()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// set says whether the copy is current, and returns whether that is news.
func (c *Copy) set(ctx context.Context, current bool) bool {
	was := c.current.Load()
	switch {
	case current && was == nil:
		lasting, end := context.WithCancel(context.WithoutCancel(ctx))
		c.current.Store(&spell{lasting, end})
	case !current && was != nil:
		c.current.Store(nil)
		was.end()
	default:
		return false
	}
	return true
}

// check says how far the main database has come, and whether the copy has
// come as far as the main one had at the check before.
func (c *Copy) check(ctx context.Context, had string) (now string, current bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, copyCheck)
	defer cancel()
	if err := c.main.QueryRow(ctx, "SELECT pg_current_wal_flush_lsn()::text").Scan(&now); err != nil {
		return "", false, err
	}
	if had == "" {
		had = now
	}
	if c.asked == nil {
		if c.asked, err = pgx.ConnectConfig(ctx, c.pool.Config().ConnConfig); err != nil {
			return now, false, err
		}
	}
	var copies bool
	err = c.asked.QueryRow(ctx, `
		SELECT pg_is_in_recovery(), COALESCE(pg_last_wal_replay_lsn() >= $1::text::pg_lsn, false)`,
		had).Scan(&copies, &current)
	if err == nil && !copies {
		err = errTookOver
	}
	return now, current && copies, err
}

// hangUp closes the connection that the checks use, ctx ended or not.
func (c *Copy) hangUp(ctx context.Context) {
	if c.asked == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	_ = c.asked.Close(ctx) //nolint:errcheck // it is lost, or no longer needed
	c.asked = nil
}

var errTookOver = errors.New("the copy has become the main database")

type fromCopyKey struct{}

// FromCopy runs read, whose queries the copy of the database answers when
// there is a current one: they may miss the last seconds' changes. When read
// fails there it runs again on the main database, so it does nothing but
// read, and starts what it fills in afresh. What isn't a query or a
// read-only transaction goes to the main database either way.
func (p *Pool) FromCopy(ctx context.Context, read func(ctx context.Context) error) error {
	if now := p.copy.now(); now != nil {
		err := now.read(ctx, read)
		if err == nil || ctx.Err() != nil {
			metrics.CopyReads.WithLabelValues("copy").Inc()
			return err
		}
		p.copy.log.WarnContext(ctx, "a read of the copy of the database failed: asking the main one", logger.Err(err))
	}
	metrics.CopyReads.WithLabelValues("main").Inc()
	return read(ctx)
}

// now is the copy's current spell, or nil.
func (c *Copy) now() *spell {
	if c == nil {
		return nil
	}
	return c.current.Load()
}

// read runs read on the copy, no longer than the spell lasts.
func (s *spell) read(ctx context.Context, read func(ctx context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(s.ctx, cancel)() //nolint:contextcheck // the spell's, whose end this waits for
	return read(context.WithValue(ctx, fromCopyKey{}, true))
}

// reading is the connections a query or a read-only transaction uses.
func (p *Pool) reading(ctx context.Context) *pgxpool.Pool {
	if p.copy != nil && ctx.Value(fromCopyKey{}) != nil {
		return p.copy.pool
	}
	return p.pool
}

// beginning is the connections a transaction uses.
func (p *Pool) beginning(ctx context.Context, opts pgx.TxOptions) *pgxpool.Pool {
	if opts.AccessMode == pgx.ReadOnly {
		return p.reading(ctx)
	}
	return p.pool
}
