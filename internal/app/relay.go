package app

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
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
	outbox *events.Outbox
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
		n, err := r.outbox.Send(ctx, relayBatch, r.publish)
		if err != nil || n < relayBatch {
			return err
		}
	}
}

// publish hands events to RabbitMQ, which confirms that it has them all.
func (r *relay) publish(ctx context.Context, waiting []events.Waiting) error {
	const confirms = 30 * time.Second
	ctx, cancel := context.WithTimeout(ctx, confirms)
	defer cancel()
	msgs := make([]broker.Message, len(waiting))
	for i, e := range waiting {
		msgs[i] = eventMessage(e)
	}
	return r.broker.Publish(ctx, msgs...)
}

// eventMessage is an event as it goes to RabbitMQ.
func eventMessage(e events.Waiting) broker.Message {
	env := broker.Envelope{
		ID: e.ID.String(), Type: e.Type, Version: e.Version, OccurredAt: e.At.UTC(), Payload: e.Payload,
		TraceID: e.TraceID,
	}
	if e.TenantID != nil {
		env.TenantID = e.TenantID.String()
	}
	return broker.Message{Exchange: e.Exchange, RoutingKey: e.RoutingKey, Envelope: env}
}

// lag sets the outbox's metrics.
func (r *relay) lag(ctx context.Context) {
	waiting, oldest, err := r.outbox.Lag(ctx)
	if err != nil {
		r.log.WarnContext(ctx, "outbox lag", logger.Err(err))
		return
	}
	metrics.EventOutboxWaiting.Set(float64(waiting))
	metrics.EventOutboxOldest.Set(oldest.Seconds())
}
