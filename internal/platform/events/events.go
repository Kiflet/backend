// Package events is how a module tells others of a change without calling
// them (docs/architecture.md, section 4; docs/migration.md, section 5). A
// module publishes an Event in the transaction of the change; the modules
// that react subscribe to its type.
//
// Subscribers are of two kinds. Within runs in the publisher's
// transaction, so what it writes (a webhook to deliver, a text to send, an
// alert) commits with the change or not at all, as it did when those were
// called directly. After runs once the transaction has committed, for what
// may be lost and done again: live updates, waking a worker. Every event
// is also written to event_outbox, when the outbox is on, for the relay to
// publish to RabbitMQ's kiflet.events.
package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events/store"
	"github.com/kiflet/backend/pkg/tracing"
)

// Event is a change others may react to.
type Event struct {
	// Type is the module and what happened: "shipment.assigned".
	Type     string
	TenantID uuid.UUID
	// Payload is the event's content. The outbox and the broker carry it as
	// JSON, so only fields with a JSON name go out: a field tagged
	// `json:"-"` is for the subscribers in this process alone.
	Payload any
}

// Handler reacts to an event within the publisher's transaction.
type Handler func(ctx context.Context, tx *database.Tx, e Event) error

// Bus publishes events and runs their subscribers.
type Bus interface {
	// Publish records an event in tx and runs its Within subscribers.
	Publish(ctx context.Context, tx *database.Tx, e Event) error
	// Within subscribes h to events of a type ("shipment.assigned") or a
	// family ("shipment.*"), in the publisher's transaction.
	Within(pattern string, h Handler)
	// After subscribes h to events of a type or family, once the
	// publisher's transaction has committed.
	After(pattern string, h func(ctx context.Context, e Event))
}

// InProcess is a Bus whose subscribers run in this process.
type InProcess struct {
	outbox bool
	now    func() time.Time
	log    *slog.Logger

	mu     sync.RWMutex
	within []sub[Handler]
	after  []sub[func(context.Context, Event)]
}

type sub[H any] struct {
	pattern string
	h       H
}

var _ Bus = (*InProcess)(nil)

// New is a bus. With outbox, every event is written to event_outbox.
func New(outbox bool, now func() time.Time, log *slog.Logger) *InProcess {
	return &InProcess{outbox: outbox, now: now, log: log}
}

// Within is Bus's.
func (b *InProcess) Within(pattern string, h Handler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.within = append(b.within, sub[Handler]{pattern, h})
}

// After is Bus's.
func (b *InProcess) After(pattern string, h func(context.Context, Event)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.after = append(b.after, sub[func(context.Context, Event)]{pattern, h})
}

// Publish is Bus's.
func (b *InProcess) Publish(ctx context.Context, tx *database.Tx, e Event) error {
	var errs []error
	if b.outbox {
		if err := b.write(ctx, tx, e); err != nil {
			// The transaction is spoilt, so the change fails with it: no
			// change goes in without its event.
			errs = append(errs, err)
		}
	}
	b.mu.RLock()
	within := matching(b.within, e.Type)
	after := matching(b.after, e.Type)
	b.mu.RUnlock()
	for _, s := range within {
		if err := s.h(ctx, tx, e); err != nil {
			errs = append(errs, fmt.Errorf("%s, subscriber of %s: %w", e.Type, s.pattern, err))
		}
	}
	if len(after) > 0 {
		tx.AfterCommit(func() {
			ctx := context.WithoutCancel(ctx)
			for _, s := range after {
				s.h(ctx, e)
			}
		})
	}
	return errors.Join(errs...)
}

// Matches says whether an event type is of a pattern: the type itself, or
// its family ("shipment.*").
func Matches(pattern, typ string) bool {
	if family, ok := strings.CutSuffix(pattern, ".*"); ok {
		return strings.HasPrefix(typ, family+".")
	}
	return pattern == typ
}

func matching[H any](subs []sub[H], typ string) []sub[H] {
	var out []sub[H]
	for _, s := range subs {
		if Matches(s.pattern, typ) {
			out = append(out, s)
		}
	}
	return out
}

// write records an event in event_outbox for the relay (version 1, on
// kiflet.events, routed by its type).
func (b *InProcess) write(ctx context.Context, conn database.Conn, e Event) error {
	raw, err := json.Marshal(e.Payload)
	if err != nil {
		return fmt.Errorf("event %s: %w", e.Type, err)
	}
	err = store.New(conn).WriteEvent(ctx, store.WriteEventParams{
		ID: uuid.New(), TenantID: database.OrNull(e.TenantID), Type: e.Type, Payload: raw,
		CreatedAt: b.now(), TraceID: database.OrNull(tracing.Carrier(ctx)),
	})
	if err != nil {
		return fmt.Errorf("write event %s to the outbox: %w", e.Type, err)
	}
	return nil
}
