package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	dataapp "github.com/kiflet/backend/internal/modules/data/app"
	fleetapp "github.com/kiflet/backend/internal/modules/fleet/app"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/internal/platform/idempotency"
	"github.com/kiflet/backend/internal/platform/jobs"
	"github.com/kiflet/backend/pkg/metrics"
)

const day = 24 * time.Hour

// How long what isn't a company's own record is kept.
const (
	keepPositions = 90 * day
	// keepSentEvents is long enough to look into a delivery, and keepHandled well past the
	// longest that RabbitMQ takes to send a message again.
	keepSentEvents = 3 * day
	keepHandled    = 7 * day
	keepTexts      = 180 * day
	// A delivery report that no text has claimed in a day never will be.
	keepUnclaimedReports = day
	keepEmail            = 180 * day
	keepLinks            = 30 * day
)

// partitionsAhead is how many days of positions have their table made before they come, so
// that a run that is missed leaves a week.
const partitionsAhead = 7

// upkeep is what the jobs do that no one module does alone.
type upkeep struct {
	mods    modules
	papers  *fleetapp.Papers
	keeping *dataapp.Keeping
	outbox  *events.Outbox
	keys    *idempotency.Keys
	conns   *connections
	// keepCustomers is how long a finished load keeps its customer's details.
	keepCustomers time.Duration
	now           func() time.Time
	log           *slog.Logger
}

// jobs are what runs on time, in the order that it runs. The rule on jobs that have stopped
// (deployments/grafana) names those of each minute.
func (u upkeep) jobs() jobs.List {
	checks, billing, pushes := u.mods.alerts.checks, u.mods.billing.jobs, u.mods.pushes
	// These count every company's texts this month, or look at every paper.
	const sometimes = 10 * time.Minute
	return jobs.List{
		{Name: "driver_check", Label: "Drivers gone quiet", Every: time.Minute, Do: checks.Drivers},
		{Name: "eta_check", Label: "Shipments past their due time", Every: time.Minute, Do: checks.ETAs},
		{Name: "pickup_check", Label: "Late pickups", Every: time.Minute, Do: checks.Pickups},
		{Name: "route_check", Label: "Trucks heading away from the destination", Every: time.Minute, Do: checks.Routes},
		{Name: "stop_check", Label: "Long stops outside a town", Every: time.Minute, Do: checks.Stops},
		{Name: "recording_check", Label: "Trips no phone is recording", Every: time.Minute, Do: checks.Recording},
		{Name: "outbox_requeue", Label: "Stuck texts and emails", Every: time.Minute, Do: u.requeue},
		{
			Name: "push_receipts", Label: "Phones that no longer have the app",
			Every: time.Minute, Do: pushes.CheckReceipts,
		},
		{Name: "billing", Label: "Renewals, reminders and read-only", Every: time.Minute, Do: billing.Run},
		{Name: "plan_limits", Label: "Plan limits", Every: sometimes, Do: billing.CheckUsage},
		{
			Name: "papers_check", Label: "Licences, insurance and inspections running out", Every: sometimes,
			Do: u.papers.Check,
		},
		{Name: "tracking_partitions", Label: "Days of GPS positions made ahead", Every: time.Hour, Do: u.partitions},
		{Name: "retention", Label: "Data retention", Every: time.Hour, Do: u.retention},
	}
}

// requeue queues again what a worker that died was sending, and measures what waits.
func (u upkeep) requeue(ctx context.Context) error {
	err := errors.Join(
		u.mods.texts.RequeueStuck(ctx), u.mods.emails.RequeueStuck(ctx), u.mods.webhooks.RequeueStuck(ctx),
	)
	if err != nil {
		return err
	}
	return errors.Join(u.measureMessages(ctx), u.measureDatabase(ctx))
}

// measureMessages says on /metrics how many texts and how much email wait, and for how long.
func (u upkeep) measureMessages(ctx context.Context) error {
	for channel, waiting := range map[string]func(context.Context) (int, time.Duration, error){
		"sms": u.mods.texts.Waiting, "email": u.mods.emails.Waiting,
	} {
		n, oldest, err := waiting(ctx)
		if err != nil {
			return err
		}
		metrics.OutboxWaiting.WithLabelValues(channel).Set(float64(n))
		metrics.OutboxOldest.WithLabelValues(channel).Set(oldest.Seconds())
	}
	return nil
}

// measureDatabase says on /metrics how close Postgres is to the connections it allows, how
// its copies follow it, and when the last backup finished.
func (u upkeep) measureDatabase(ctx context.Context) error {
	now, err := database.StateOf(ctx, u.conns.pool)
	if err != nil {
		return err
	}
	metrics.DatabaseConnections.Set(now.Used)
	metrics.DatabaseCopiesMissing.Set(float64(max(u.conns.direct.Copies()-now.Following, 0)))
	metrics.DatabaseCopyLag.Set(now.Lag.Seconds())
	last, err := jobs.LastBackup(ctx, u.conns.pool)
	if err != nil {
		return err
	}
	if last != nil {
		metrics.BackupLastSuccess.Set(float64(last.Unix()))
	}
	return nil
}

// partitions makes the coming days' tables of positions, and those of recent days whose
// positions came before their table was made.
func (u upkeep) partitions(ctx context.Context) error {
	made, err := u.mods.tracking.partitions.Make(ctx, partitionsAhead, keepPositions)
	if err != nil {
		return err
	}
	if made > 0 {
		u.log.InfoContext(ctx, "made tracking partitions", slog.Int("partitions", made))
	}
	return nil
}

// retention deletes what is past its keeping, and removes the customers' details from the
// loads that finished long ago (FR-041). A part that fails doesn't keep the others from
// their work.
func (u upkeep) retention(ctx context.Context) error {
	m, now := u.mods, u.now()
	before := func(keep time.Duration) time.Time { return now.Add(-keep) }
	var errs []error
	part := func(what string, err error) {
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", what, err))
		}
	}
	// counted is part for one that says how much it did.
	counted := func(what string, n int, err error) {
		part(what, err)
		if err == nil && n > 0 {
			u.log.InfoContext(ctx, "retention", slog.String("removed", what), slog.Int("count", n))
		}
	}

	loads, err := u.keeping.ForgetCustomers(ctx, before(u.keepCustomers))
	counted("customer details of old shipments", loads, err)
	days, err := m.tracking.partitions.Drop(ctx, before(keepPositions))
	counted("days of positions", days, err)
	part("sent events", u.outbox.DeleteSent(ctx, before(keepSentEvents)))
	part("messages handled", u.outbox.DeleteHandled(ctx, before(keepHandled)))
	part("alerts", m.alerts.alerts.DeleteOld(ctx))
	part("idempotency keys", u.keys.Prune(ctx))
	part("texts", m.texts.DeleteOld(ctx, before(keepTexts), before(keepUnclaimedReports)))
	part("email", m.emails.DeleteOld(ctx, before(keepEmail)))
	part("webhook deliveries", m.webhooks.DeleteOld(ctx))
	part("email links", m.access.DeleteOldLinks(ctx, before(keepLinks)))
	changes, err := m.feed.DeleteOld(ctx)
	counted("drivers' change feeds", int(changes), err)
	part("phones and their reports", m.phones.DeleteOld(ctx))
	files, err := m.uploads.Expire(ctx)
	counted("uploads no delivery used", files, err)
	part("broadcasts", m.broadcasts.DeleteOld(ctx))
	part("sign-ups", m.access.DeleteOldSignUps(ctx, now))
	part("sessions", m.sessions.DeleteExpired(ctx))
	part("codes", m.codes.DeleteExpired(ctx))
	return errors.Join(errs...)
}
