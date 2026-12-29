// Package work gets rows that wait in Postgres to whoever sends them: texts,
// email and webhooks (docs/architecture.md, section 6). The rows are the
// record, with their leases and retries. What passes through here only says
// that some are waiting, so one that is lost costs time and one that is
// repeated changes nothing.
//
// A sender works in one of two ways. Without RabbitMQ it looks for due rows
// itself, when woken and every few seconds. With RabbitMQ a message names the
// rows for any worker to take, and the sender only publishes those that came
// due since, such as retries.
package work

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
)

// Kind is a kind of work. Each has a sender of its own.
type Kind string

// The kinds of work.
const (
	Texts Kind = "sms"
	// Codes are the texts someone is waiting for: codes and passwords.
	Codes    Kind = "codes"
	Mail     Kind = "mail"
	Webhooks Kind = "webhooks"
)

const (
	// Channel is the Postgres channel that wakes the senders in the worker
	// processes. Its payload is the kind.
	Channel = "kiflet_work"

	publishTimeout = 5 * time.Second
	wakeTimeout    = 2 * time.Second

	// sweepBatch is the most rows a sweep publishes at once.
	sweepBatch = 500
)

// Queue carries work to the workers through RabbitMQ.
type Queue interface {
	// Has says whether a kind of work goes through RabbitMQ. The others are
	// sent in process (WORKER_SMS, WORKER_MAIL, WORKER_WEBHOOKS).
	Has(k Kind) bool
	// Publish names rows that are due.
	Publish(ctx context.Context, k Kind, ids []uuid.UUID) error
	// Ready is how many messages wait that no worker has taken.
	Ready(ctx context.Context, k Kind) (int, error)
}

// notifier runs the NOTIFY that wakes other processes (database.Pool).
type notifier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Handoff gets work to its senders. Every process has one.
type Handoff struct {
	queue  Queue
	others notifier
	woken  map[Kind]chan struct{}
	log    *slog.Logger
}

// New makes a Handoff. queue is nil without RabbitMQ. others is the database
// when the senders run in other processes, to wake them through, and nil when
// they run in this one.
func New(queue Queue, others notifier, log *slog.Logger) *Handoff {
	h := &Handoff{queue: queue, others: others, woken: map[Kind]chan struct{}{}, log: log}
	for _, k := range []Kind{Texts, Codes, Mail, Webhooks} {
		h.woken[k] = make(chan struct{}, 1)
	}
	return h
}

// Give passes rows that have been committed to their sender. It is seen
// through even when whoever asked has gone.
func (h *Handoff) Give(ctx context.Context, k Kind, ids []uuid.UUID) {
	if h.queued(k) && len(ids) > 0 {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), publishTimeout)
		defer cancel()
		err := h.queue.Publish(ctx, k, ids)
		if err == nil {
			return
		}
		h.log.WarnContext(ctx, "publish queued work; the sweeper will",
			logger.Err(err), slog.String("sender", string(k)))
	}
	h.Wake(ctx, k)
}

// Wake has a sender look for due rows now, here or in the worker processes.
// If the word is lost, the sender finds them at its next look.
func (h *Handoff) Wake(ctx context.Context, k Kind) {
	h.WakeHere(k)
	if h.others == nil {
		return
	}
	ctx, cancel := context.WithTimeout(database.ForEveryCompany(context.WithoutCancel(ctx)), wakeTimeout)
	defer cancel()
	if _, err := h.others.Exec(ctx, "SELECT pg_notify($1, $2)", Channel, string(k)); err != nil {
		h.log.WarnContext(ctx, "wake the workers", logger.Err(err), slog.String("sender", string(k)))
	}
}

// WakeHere wakes this process's sender of a kind, as a worker does when told
// through Channel.
func (h *Handoff) WakeHere(k Kind) {
	select {
	case h.woken[k] <- struct{}{}:
	default: // it has been woken already, or there is no such kind
	}
}

// WakeAllHere wakes every one of this process's senders.
func (h *Handoff) WakeAllHere() {
	for k := range h.woken {
		h.WakeHere(k)
	}
}

// queued says whether a kind of work goes through RabbitMQ.
func (h *Handoff) queued(k Kind) bool { return h.queue != nil && h.queue.Has(k) }

// Sender is how one kind of work is found and sent.
type Sender struct {
	Kind Kind
	// Every is how often it looks for due rows when nothing wakes it.
	Every time.Duration
	// Send sends what is due, until nothing is or ctx ends.
	Send func(ctx context.Context)
	// Due are the first rows that are due, at most so many, for RabbitMQ.
	Due func(ctx context.Context, most int32) ([]uuid.UUID, error)
}

// Run keeps a sender at work until ctx ends.
func (h *Handoff) Run(ctx context.Context, s Sender) {
	look := s.Send
	if h.queued(s.Kind) {
		look = func(ctx context.Context) { h.sweep(ctx, s) }
	}
	tick := time.NewTicker(s.Every)
	defer tick.Stop()
	for {
		look(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-h.woken[s.Kind]:
		}
	}
}

// sweep publishes the rows that are due, unless some wait in the queue
// already: retries whose time has come, and any whose message was lost. Told
// to stop, it says nothing of what that cut short.
func (h *Handoff) sweep(ctx context.Context, s Sender) {
	waiting, err := h.queue.Ready(ctx, s.Kind)
	if err != nil {
		if ctx.Err() == nil {
			h.log.WarnContext(ctx, "sweep: queue depth", logger.Err(err), slog.String("sender", string(s.Kind)))
		}
		return
	}
	if waiting > 0 {
		return
	}
	ids, err := s.Due(ctx, sweepBatch)
	if err == nil && len(ids) > 0 {
		err = h.queue.Publish(ctx, s.Kind, ids)
	}
	if err != nil && ctx.Err() == nil {
		h.log.WarnContext(ctx, "sweep", logger.Err(err), slog.String("sender", string(s.Kind)))
	}
}
