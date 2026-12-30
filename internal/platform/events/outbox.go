package events

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events/store"
)

// outboxDB is the database (database.Pool).
type outboxDB interface {
	database.Conn
	InTx(ctx context.Context, fn func(ctx context.Context, tx *database.Tx) error) error
}

// Outbox is what was published in the database and waits to go to RabbitMQ.
type Outbox struct{ db outboxDB }

// NewOutbox makes an Outbox.
func NewOutbox(db outboxDB) *Outbox { return &Outbox{db: db} }

// Waiting is an event that waits.
type Waiting struct {
	ID uuid.UUID
	// TenantID is nil for an event of the platform's.
	TenantID             *uuid.UUID
	Type                 string
	Version              int
	Exchange, RoutingKey string
	Payload              []byte
	// TraceID is empty for a change that nobody traced.
	TraceID string
	At      time.Time
}

// Send publishes the events that have waited longest, and says how many there were. They
// stay claimed until publish has them all, and are marked sent in the same transaction: a
// process that stops between the two publishes them again on its next start. Those that
// publish refuses are tried again after a pause that grows with the attempts.
func (o *Outbox) Send(
	ctx context.Context, most int32, publish func(ctx context.Context, events []Waiting) error,
) (sent int, err error) {
	var refused error
	err = o.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		q := store.New(tx)
		rows, err := q.ClaimEvents(ctx, most)
		if err != nil {
			return fmt.Errorf("claim events: %w", err)
		}
		if len(rows) == 0 {
			return nil
		}
		events, ids := make([]Waiting, len(rows)), make([]uuid.UUID, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
			events[i] = Waiting{
				ID: r.ID, TenantID: r.TenantID, Type: r.Type, Version: int(r.Version),
				Exchange: r.Exchange, RoutingKey: r.RoutingKey, Payload: r.Payload,
				TraceID: database.OrZero(r.TraceID), At: r.CreatedAt,
			}
		}
		if refused = publish(ctx, events); refused != nil {
			err = q.MarkEventsFailed(ctx, store.MarkEventsFailedParams{
				LastError: new(refused.Error()), DelaySeconds: pause(rows[0].Attempts).Seconds(), Ids: ids,
			})
		} else {
			sent, err = len(rows), q.MarkEventsSent(ctx, ids)
		}
		if err != nil {
			return fmt.Errorf("mark events: %w", err)
		}
		return nil
	})
	if err == nil && refused != nil {
		err = fmt.Errorf("publish events: %w", refused)
	}
	if err != nil {
		return 0, err
	}
	return sent, nil
}

// pause is how long events wait after an attempt: twice as long after each, up to a minute.
func pause(attempts int32) time.Duration {
	const longest = 6
	return min(time.Second<<min(attempts, longest), time.Minute)
}

// Lag is how many events wait, and for how long the oldest has.
func (o *Outbox) Lag(ctx context.Context) (events int, oldest time.Duration, err error) {
	row, err := store.New(o.db).CountWaitingEvents(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("count the events that wait: %w", err)
	}
	return int(row.Waiting), time.Duration(row.OldestSeconds * float64(time.Second)), nil
}

// DeleteSent forgets the events that were sent before a time.
func (o *Outbox) DeleteSent(ctx context.Context, before time.Time) error {
	if err := store.New(o.db).DeleteSentEvents(ctx, before); err != nil {
		return fmt.Errorf("delete the events sent: %w", err)
	}
	return nil
}

// DeleteHandled forgets which messages the consumers had handled before a time, which must
// be past the longest that RabbitMQ takes to send one again.
func (o *Outbox) DeleteHandled(ctx context.Context, before time.Time) error {
	if err := store.New(o.db).DeleteHandledMessages(ctx, before); err != nil {
		return fmt.Errorf("delete the messages handled: %w", err)
	}
	return nil
}
