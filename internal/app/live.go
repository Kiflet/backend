package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/live"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/retry"
)

// liveChannel is the Postgres channel live updates cross between
// instances on.
const liveChannel = "live_updates"

// maxNotify is the most a NOTIFY may carry, a little under Postgres's 8000
// bytes. A live update is a few hundred.
const maxNotify = 7900

// liveUpdates carry changes to the dashboards connected to every instance.
// Every role publishes them; the web processes, where dashboards connect,
// run it to listen.
type liveUpdates interface {
	live.Carrier
	Run(ctx context.Context)
}

// newLive is through RabbitMQ or Postgres, as the settings say.
func newLive(cfg config.Queues, conns *connections, hub watchedHub, log *slog.Logger) liveUpdates {
	if cfg.Live == config.Queue {
		hub.Lost() // until Run asks RabbitMQ for them
		return &brokerLive{broker: conns.broker, hub: hub, log: log}
	}
	return &liveRelay{pool: conns.raw, direct: conns.direct, hub: hub, log: log}
}

// localHub is where an instance's own dashboards are connected.
type localHub interface {
	BroadcastToTenant(tenantID string, message []byte)
}

// liveRelay sends live updates through Postgres, so that a change made on
// one instance reaches the dashboards connected to every other (audit
// O4). Each instance listens, and hands what it hears to its own hub; it
// hears its own updates too, so it sends nothing to the hub directly.
type liveRelay struct {
	pool   *pgxpool.Pool
	direct *database.Direct
	hub    localHub
	log    *slog.Logger
}

type liveNote struct {
	Tenant  string          `json:"t"`
	Message json.RawMessage `json:"m"`
}

// BroadcastToTenant publishes an update for every instance's dashboards
// of a company. It is called after a change commits, so it waits on the
// database a moment at most; if Postgres can't take it, this instance's
// own dashboards still get it.
func (l *liveRelay) BroadcastToTenant(tenantID string, message []byte) {
	payload, err := json.Marshal(liveNote{Tenant: tenantID, Message: message})
	if err != nil || len(payload) > maxNotify {
		l.log.Warn("live update too large to share between instances", slog.Int("bytes", len(payload)))
		l.hub.BroadcastToTenant(tenantID, message)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := l.pool.Exec(ctx, "SELECT pg_notify($1, $2)", liveChannel, string(payload)); err != nil {
		l.log.WarnContext(ctx, "publish live update", logger.Err(err))
		l.hub.BroadcastToTenant(tenantID, message)
	}
}

// Run listens for live updates until ctx ends, on a connection of its
// own, reconnecting when it is lost. Updates published while it is away
// are missed: an open page catches up at its next change, or when its own
// WebSocket reconnects.
func (l *liveRelay) Run(ctx context.Context) {
	retry.Keep(ctx, l.listen, func(err error, wait time.Duration) {
		l.log.WarnContext(ctx, "live updates: listener lost", logger.Err(err), slog.Duration("retry_in", wait))
	})
}

func (l *liveRelay) listen(ctx context.Context) error {
	conn, err := l.direct.Open(ctx)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background()) // closing a connection we are done with
	if _, err := conn.Exec(ctx, "LISTEN "+liveChannel); err != nil {
		return err
	}
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		var note liveNote
		if err := json.Unmarshal([]byte(n.Payload), &note); err != nil || note.Tenant == "" {
			l.log.WarnContext(ctx, "live updates: a notification that isn't one")
			continue
		}
		l.hub.BroadcastToTenant(note.Tenant, note.Message)
	}
}
