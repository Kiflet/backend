package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/broker"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/metrics"
	"github.com/kiflet/backend/pkg/retry"
)

// relayLock is the advisory lock that makes one relay the leader, so
// events leave in the order they were written.
const relayLock = 0x6b69666c6574 // "kiflet"

const (
	relayBatch = 500
	// relayPoll is how often the relay looks without being woken: for
	// events whose retry delay has passed, and the lag metrics.
	relayPoll = 5 * time.Second
)

// relay publishes event_outbox to RabbitMQ (docs/architecture.md, section
// 6): woken by NOTIFY when a transaction writes events, it takes the
// oldest unsent with FOR UPDATE SKIP LOCKED, publishes them with confirms,
// and marks them sent in the same transaction. An event is published at
// least once: a relay that stops between the confirm and the commit
// publishes it again on its next start, and consumers ignore repeats.
type relay struct {
	pool   *database.Pool
	direct *database.Direct
	broker *broker.Broker
	log    *slog.Logger
}

// Run relays until ctx ends. Every instance runs one; the one holding the
// lock works, and the others wait to take over.
func (r *relay) Run(ctx context.Context) {
	retry.Keep(ctx, func(ctx context.Context) error {
		for {
			if err := r.lead(ctx); err != nil || ctx.Err() != nil {
				return err
			}
			// Another has the lock.
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(time.Second):
			}
		}
	}, func(err error, wait time.Duration) {
		r.log.WarnContext(ctx, "outbox relay stopped", logger.Err(err), slog.Duration("retry_in", wait))
	})
}

// lead takes the lock and relays while it holds it. It returns nil when
// another relay holds the lock.
func (r *relay) lead(ctx context.Context) error {
	// The connection holds the lock and the LISTEN, and closing it lets go
	// of both.
	conn, err := r.direct.Open(ctx)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	var leader bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", int64(relayLock)).Scan(&leader); err != nil {
		return err
	}
	if !leader {
		// Another instance relays; look again in a while.
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
		}
		return nil
	}
	if _, err := conn.Exec(ctx, "LISTEN event_outbox"); err != nil {
		return err
	}
	r.log.InfoContext(ctx, "outbox relay leading")
	for {
		if err := r.drain(ctx); err != nil {
			return err
		}
		r.lag(ctx)
		wait, cancel := context.WithTimeout(ctx, relayPoll)
		_, err := conn.WaitForNotification(wait)
		cancel()
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil && !errors.Is(err, context.DeadlineExceeded):
			return err
		}
	}
}

// drain publishes batches until none is full.
func (r *relay) drain(ctx context.Context) error {
	for {
		n, err := r.batch(ctx)
		if err != nil || n < relayBatch {
			return err
		}
	}
}

// batch publishes the events that have waited longest, and says how many
// there were. They stay claimed until RabbitMQ has them all.
func (r *relay) batch(ctx context.Context) (n int, err error) {
	var refused error
	err = r.pool.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		q := db.New(tx)
		rows, err := q.ClaimOutboxEvents(ctx, relayBatch)
		if err != nil || len(rows) == 0 {
			return err
		}
		msgs, ids := make([]broker.Message, len(rows)), make([]uuid.UUID, len(rows))
		for i, e := range rows {
			msgs[i], ids[i] = eventMessage(e), e.ID
		}
		if refused = r.publish(ctx, msgs); refused != nil {
			// Tried again after a pause that grows with the attempts, up to
			// a minute.
			delay := min(float64(int(1)<<min(rows[0].Attempts, 6)), 60)
			return q.MarkOutboxFailed(ctx, db.MarkOutboxFailedParams{
				LastError: new(refused.Error()), DelaySeconds: delay, Ids: ids,
			})
		}
		n = len(rows)
		return q.MarkOutboxSent(ctx, ids)
	})
	switch {
	case err != nil:
		return 0, err
	case refused != nil:
		return 0, fmt.Errorf("publish events: %w", refused)
	}
	return n, nil
}

func (r *relay) publish(ctx context.Context, msgs []broker.Message) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return r.broker.Publish(ctx, msgs...)
}

// eventMessage is an event as it waits in event_outbox, for RabbitMQ.
func eventMessage(e db.ClaimOutboxEventsRow) broker.Message {
	env := broker.Envelope{
		ID: e.ID.String(), Type: e.Type, Version: int(e.Version), OccurredAt: e.CreatedAt.UTC(), Payload: e.Payload,
	}
	if e.TenantID != nil {
		env.TenantID = e.TenantID.String()
	}
	if e.TraceID != nil {
		env.TraceID = *e.TraceID
	}
	return broker.Message{Exchange: e.Exchange, RoutingKey: e.RoutingKey, Envelope: env}
}

// lag sets the outbox's metrics.
func (r *relay) lag(ctx context.Context) {
	l, err := db.New(r.pool).OutboxLag(ctx)
	if err != nil {
		return
	}
	metrics.EventOutboxWaiting.Set(float64(l.Waiting))
	metrics.EventOutboxOldest.Set(l.OldestSeconds)
}
