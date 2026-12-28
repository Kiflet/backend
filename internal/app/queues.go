package app

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/service"
	"github.com/kiflet/backend/pkg/broker"
	"github.com/kiflet/backend/pkg/logger"
)

// queues hand work to other processes through RabbitMQ. What the settings
// keep in process goes through Postgres: its queue is nil, or its sender
// false.
type queues struct {
	positions service.PositionQueue
	work      service.WorkQueue
	senders   map[string]bool
}

func newQueues(cfg config.Queues, b *broker.Broker) queues {
	q := queues{senders: map[string]bool{
		service.WorkSMS:      cfg.SMS == config.Queue,
		service.WorkCodes:    cfg.SMS == config.Queue,
		service.WorkMail:     cfg.Mail == config.Queue,
		service.WorkWebhooks: cfg.Webhooks == config.Queue,
	}}
	if cfg.Tracking == config.Queue {
		q.positions = brokerPositions{b}
	}
	for _, on := range q.senders {
		if on {
			q.work = brokerWork{b: b, kinds: q.senders}
		}
	}
	return q
}

// trackingPrefetch is how many syncs' fixes a tracking worker takes at a
// time, to write together: the more are waiting, the fewer transactions
// each of them costs.
const trackingPrefetch = 500

// brokerPositions hands GPS fixes to the tracking workers through
// tracking.ingest. The phone is told they are stored once RabbitMQ has
// confirmed it holds them.
type brokerPositions struct{ b *broker.Broker }

func (p brokerPositions) Enqueue(ctx context.Context, b service.PositionBatch) error {
	env, err := broker.NewEnvelope("tracking.positions", b.TenantID.String(), b)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return p.b.Publish(ctx, broker.Message{Exchange: broker.Commands, RoutingKey: "tracking.positions", Envelope: env})
}

// storePositions is the tracking worker: it writes the syncs it is given
// together, and those that fail are tried again.
func storePositions(t *service.TrackingService) broker.Handler {
	return func(ctx context.Context, batch []broker.Delivery) error {
		errs := make(broker.Errors, len(batch))
		syncs := make([]service.PositionBatch, 0, len(batch))
		at := make([]int, 0, len(batch)) // where each sync is in the batch
		for i, d := range batch {
			var b service.PositionBatch
			if errs[i] = json.Unmarshal(d.Envelope.Payload, &b); errs[i] == nil {
				syncs, at = append(syncs, b), append(at, i)
			}
		}
		for i, err := range t.StorePositions(ctx, syncs) {
			errs[at[i]] = err
		}
		return errs.Err()
	}
}

// watchedHub is the hub, which also says whose dashboards it holds.
type watchedHub interface {
	localHub
	broker.Watched
}

// brokerLive carries live updates between instances through RabbitMQ's
// kiflet.live exchange, in place of Postgres's NOTIFY (liveRelay).
type brokerLive struct {
	broker *broker.Broker
	hub    watchedHub
	log    *slog.Logger
}

// BroadcastToTenant publishes an update for every instance's dashboards of
// a company; if RabbitMQ can't take it, this instance's own still get it.
func (l *brokerLive) BroadcastToTenant(tenantID string, message []byte) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := l.broker.PublishLive(ctx, tenantID, message); err != nil {
		l.log.WarnContext(ctx, "publish live update", logger.Err(err))
		l.hub.BroadcastToTenant(tenantID, message)
	}
}

// Run hands the updates any instance publishes for this one's dashboards'
// companies to them.
func (l *brokerLive) Run(ctx context.Context) {
	l.broker.SubscribeLive(ctx, l.hub, l.hub.BroadcastToTenant)
}

// senderQueues are the queues of the senders whose work goes through
// RabbitMQ (service.WorkQueue), by sender.
var senderQueues = map[string]string{
	service.WorkSMS:      "notify.sms",
	service.WorkCodes:    "notify.code",
	service.WorkMail:     "notify.email",
	service.WorkWebhooks: "webhook.deliver",
}

// senderPrefetch is how many messages (of up to workChunk rows) a
// sender's consumer holds at a time, one of them being sent.
const senderPrefetch = 5

// workChunk is the most rows one message names: a worker claims a
// message's rows as it comes to it, so its lease starts then.
const workChunk = 20

// brokerWork is service.WorkQueue on RabbitMQ.
type brokerWork struct {
	b     *broker.Broker
	kinds map[string]bool
}

// workMessage is what notify.code, notify.sms, notify.email and
// webhook.deliver carry.
type workMessage struct {
	IDs []uuid.UUID `json:"ids"`
}

func (w brokerWork) Has(kind string) bool { return w.kinds[kind] }

func (w brokerWork) Publish(ctx context.Context, kind string, ids []uuid.UUID) error {
	queue := senderQueues[kind]
	var msgs []broker.Message
	for chunk := range slices.Chunk(ids, workChunk) {
		env, err := broker.NewEnvelope(queue, "", workMessage{IDs: chunk})
		if err != nil {
			return err
		}
		msgs = append(msgs, broker.Message{Exchange: broker.Commands, RoutingKey: queue, Envelope: env})
	}
	return w.b.Publish(ctx, msgs...)
}

func (w brokerWork) Ready(ctx context.Context, kind string) (int, error) {
	return w.b.Waiting(ctx, senderQueues[kind])
}

// deliverWork is a sender's consumer: each message's rows are claimed and
// sent in turn.
func deliverWork(deliver func(context.Context, []uuid.UUID) error) broker.Handler {
	return func(ctx context.Context, batch []broker.Delivery) error {
		for _, d := range batch {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			var m workMessage
			if err := json.Unmarshal(d.Envelope.Payload, &m); err != nil {
				return err
			}
			if err := deliver(ctx, m.IDs); err != nil {
				return err
			}
		}
		return nil
	}
}

// jobsPrefetch is how many jobs a worker runs at once.
const jobsPrefetch = 4

// brokerJobs publishes the jobs the scheduler names.
type brokerJobs struct{ b *broker.Broker }

// jobMessage is what jobs.scheduled carries.
type jobMessage struct {
	Job string `json:"job"`
}

func (j brokerJobs) Publish(ctx context.Context, name string) error {
	env, err := broker.NewEnvelope("jobs.scheduled", "", jobMessage{Job: name})
	if err != nil {
		return err
	}
	// A job not taken before its next turn would only run twice in a row.
	every, _ := service.JobEvery(name)
	return j.b.Publish(ctx, broker.Message{
		Exchange: broker.Jobs, RoutingKey: "jobs.scheduled", Envelope: env, Expires: every,
	})
}

// runJobs is the consumer of jobs.scheduled: the jobs in a batch run side
// by side.
func runJobs(jobs *service.Jobs) broker.Handler {
	return func(ctx context.Context, batch []broker.Delivery) error {
		errs := make([]error, len(batch))
		var wg sync.WaitGroup
		for i, d := range batch {
			wg.Go(func() {
				var m jobMessage
				if errs[i] = json.Unmarshal(d.Envelope.Payload, &m); errs[i] == nil {
					errs[i] = jobs.RunJob(ctx, m.Job)
				}
			})
		}
		wg.Wait()
		return errors.Join(errs...)
	}
}
