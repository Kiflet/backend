package broker

import (
	"context"
	"log/slog"
	"strings"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/retry"
)

// liveTTL is how long a live update waits for a dashboard's instance to
// take it: a page that missed one catches up at its next fetch.
const liveTTL = 10 * time.Second

// liveMost is how many of them wait for an instance.
const liveMost = 10_000

// livePrefix begins the routing key of a company's updates.
const livePrefix = "live.tenant."

func liveKey(tenantID string) string { return livePrefix + tenantID }

// PublishLive sends a live update for a company's dashboards to every
// instance. It is best-effort: no confirm is waited for.
func (b *Broker) PublishLive(ctx context.Context, tenantID string, body []byte) error {
	ch, err := b.channel()
	if err != nil {
		return err
	}
	// On a confirm channel every publish is confirmed; this one's confirm
	// is not waited for.
	_, err = ch.PublishWithDeferredConfirmWithContext(ctx, Live, liveKey(tenantID), false, false, amqp.Publishing{
		ContentType: "application/json", Body: body, Expiration: expiration(liveTTL),
	})
	return err
}

// liveUnbindEvery is how often an instance stops asking for the updates of
// companies that have no dashboard open on it: not at once, since going from
// one page to the next closes a dashboard for a moment.
const liveUnbindEvery = time.Minute

// Watched says which companies an instance's dashboards belong to, and is told whose
// updates it is sent.
type Watched interface {
	Tenants() []string
	// Changed receives when Tenants has changed.
	Changed() <-chan struct{}
	// Heard says that a company's updates are sent from now on.
	Heard(tenantID string)
	// Drop asks whether to stop sending a company's: false when it has a dashboard after
	// all. After a yes they aren't sent, until Heard says so again.
	Drop(tenantID string) bool
	// Lost says that nobody's are.
	Lost()
}

// SubscribeLive hands the live updates of the watched companies to fn until
// ctx ends, through a queue of this instance's own that goes when the
// instance does. Updates sent while it is reconnecting are missed.
func (b *Broker) SubscribeLive(ctx context.Context, watched Watched, fn func(tenantID string, body []byte)) {
	retry.Keep(ctx, func(ctx context.Context) error { return b.subscribeLive(ctx, watched, fn) },
		func(err error, wait time.Duration) {
			b.log.WarnContext(ctx, "rabbitmq: live updates lost", logger.Err(err), slog.Duration("retry_in", wait))
		})
}

// subscribeLive hands them to fn for as long as its connection lasts.
func (b *Broker) subscribeLive(ctx context.Context, watched Watched, fn func(tenantID string, body []byte)) error {
	conn, ch, err := b.open("kiflet live")
	if err != nil {
		return err
	}
	defer conn.Close()
	defer watched.Lost()
	q, err := ch.QueueDeclare("", false, true, true, false, amqp.Table{
		"x-message-ttl": liveTTL.Milliseconds(),
		// A slow instance drops the oldest rather than piling them up.
		"x-max-length": liveMost,
	})
	if err != nil {
		return err
	}
	sub := subscription{ch: ch, queue: q.Name, watched: watched, bound: map[string]bool{}}
	if err := sub.bind(); err != nil {
		return err
	}
	deliveries, err := ch.ConsumeWithContext(ctx, q.Name, "", true, true, false, false, nil)
	if err != nil {
		return err
	}
	sweep := time.NewTicker(liveUnbindEvery)
	defer sweep.Stop()
	closed := conn.NotifyClose(make(chan *amqp.Error, 1))
	for err == nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case why := <-closed:
			return lost(why)
		case <-watched.Changed():
			err = sub.bind()
		case <-sweep.C:
			err = sub.unbind()
		case d, ok := <-deliveries:
			if !ok {
				return errDeliveries
			}
			if tenant, found := strings.CutPrefix(d.RoutingKey, livePrefix); found {
				fn(tenant, d.Body)
			}
		}
	}
	return err
}

// subscription is which companies' updates an instance's queue is sent.
type subscription struct {
	ch      *amqp.Channel
	queue   string
	watched Watched
	bound   map[string]bool
}

// bind asks for the updates of the companies watched since it was last called.
func (s subscription) bind() error {
	for _, t := range s.watched.Tenants() {
		if s.bound[t] {
			continue
		}
		if err := s.ch.QueueBind(s.queue, liveKey(t), Live, false, nil); err != nil {
			return err
		}
		s.bound[t] = true
		s.watched.Heard(t)
	}
	return nil
}

// unbind asks for no more of those that aren't watched any longer.
func (s subscription) unbind() error {
	for t := range s.bound {
		if !s.watched.Drop(t) {
			continue
		}
		if err := s.ch.QueueUnbind(s.queue, liveKey(t), Live, nil); err != nil {
			return err
		}
		delete(s.bound, t)
	}
	return nil
}
