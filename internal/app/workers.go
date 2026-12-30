package app

import (
	"context"
	"log/slog"

	"github.com/google/uuid"

	integrationsapp "github.com/kiflet/backend/internal/modules/integrations/app"
	notifyapp "github.com/kiflet/backend/internal/modules/notify/app"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/internal/platform/jobs"
	"github.com/kiflet/backend/internal/platform/work"
)

// loop is background work that runs until its context ends, and returns once
// it has finished what it had in hand.
type loop func(context.Context)

// workers are what the background loops work with.
type workers struct {
	cfg    *config.Config
	conns  *connections
	live   liveUpdates
	queues queues
	work   *work.Handoff
	// tell sends the drivers' pushes, nil when no loop of this process does.
	tell     loop
	texts    *notifyapp.Texts
	emails   *notifyapp.Emails
	webhooks *integrationsapp.Webhooks
	// jobs run on time.
	jobs *jobs.Jobs
	// tracking stores the positions, and tells the dashboards of them.
	tracking trackingModule
	// noJobs leaves out the scheduler (Options).
	noJobs bool
	log    *slog.Logger
}

// loops are those of the process's roles.
func (w workers) loops() []loop {
	roles := w.cfg.Roles
	var out []loop
	if w.conns.copied != nil {
		out = append(out, w.conns.copied.Watch)
	}
	if w.tell != nil {
		out = append(out, w.tell)
	}
	if roles.Has("web") {
		out = append(out, w.live.Run)
	}
	// Positions are stored by the workers, or by the web processes when
	// RabbitMQ can't take them.
	if roles.Has("web") || roles.Has("worker") {
		out = append(out, w.tracking.live.Run)
	}
	if roles.Has("worker") {
		out = append(out, w.senders()...)
		out = append(out, w.consumers()...)
	}
	if roles.Has("scheduler") && !w.noJobs {
		out = append(out, w.scheduler())
	}
	if roles.Has("relay") && w.conns.broker != nil {
		r := &relay{
			outbox: events.NewOutbox(w.conns.pool), direct: w.conns.direct, broker: w.conns.broker,
			log: component(w.log, "relay"),
		}
		out = append(out, r.Run)
	}
	return out
}

// senders send the texts, email and webhooks waiting in Postgres, woken when
// another process queues one.
func (w workers) senders() []loop {
	listener := &workListener{direct: w.conns.direct, work: w.work, log: component(w.log, "work")}
	return []loop{w.texts.Run, w.emails.Run, w.webhooks.Run, listener.Run}
}

// consumers take from RabbitMQ the work the settings send through it.
func (w workers) consumers() []loop {
	b := w.conns.broker
	var out []loop
	if w.queues.positions != nil {
		out = append(out, func(ctx context.Context) {
			b.Consume(ctx, "tracking.ingest", trackingPrefetch, storePositions(w.tracking.positions))
		})
	}
	for kind, deliver := range map[work.Kind]func(context.Context, []uuid.UUID) error{
		work.Texts:    w.texts.Deliver,
		work.Codes:    w.texts.Deliver,
		work.Mail:     w.emails.Deliver,
		work.Webhooks: w.webhooks.Deliver,
	} {
		if w.queues.senders[kind] {
			out = append(out, func(ctx context.Context) {
				b.Consume(ctx, senderQueues[kind], senderPrefetch, deliverWork(deliver))
			})
		}
	}
	if w.cfg.Queues.Jobs == config.Queue {
		out = append(out, func(ctx context.Context) {
			b.Consume(ctx, "jobs.scheduled", jobsPrefetch, runJobs(w.jobs))
		})
	}
	return out
}

// scheduler names the timed jobs on their queue for a worker to run, or runs
// them itself without one.
func (w workers) scheduler() loop {
	if w.cfg.Queues.Jobs != config.Queue {
		return w.jobs.Run
	}
	queue := brokerJobs{w.conns.broker}
	return func(ctx context.Context) { w.jobs.Schedule(ctx, queue.Publish) }
}
