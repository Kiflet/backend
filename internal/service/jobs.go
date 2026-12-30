package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/kiflet/backend/internal/platform/idempotency"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/metrics"
)

// Jobs are what runs on time: the alerts module's checks, billing, and data
// retention. Each run takes a Postgres advisory lock, so
// running several replicas does not raise every alert several times.
type Jobs struct {
	*core
	billing *BillingService
	data    *DataService
	keys    *idempotency.Keys
	checks  Checks

	// CheckPapers is the fleet module's daily check of the papers that run
	// out. internal/app sets it, since that module is made with ForFleet.
	CheckPapers func(context.Context) error
}

const (
	jobsLockKey = 7_311_042 // arbitrary, unique to this application; see schedulerLockKey

	retainTracking = 90 * 24 * time.Hour
	// partitionsAhead is how many days of tracking_events partitions are
	// made before they are needed.
	partitionsAhead = 7
	// retainOutbox is how long a published event is kept, to look into a
	// delivery; retainProcessed how long consumers remember the messages
	// they handled, well past RabbitMQ's longest redelivery.
	retainOutbox    = 3 * 24 * time.Hour
	retainProcessed = 7 * 24 * time.Hour
	retainSMS       = 180 * 24 * time.Hour //nolint:staticcheck // SMS, not milliseconds
	// A delivery report no text has claimed in a day never will be.
	retainEarlySMSReports = 24 * time.Hour
	retainEmail           = 180 * 24 * time.Hour
	retainLinks           = 30 * 24 * time.Hour

	// usageEvery spaces out the plan-limit checks, which count every
	// company's texts this month.
	usageEvery = 10 * time.Minute
)

// Run performs the checks every minute, the plan-limit checks every ten
// minutes and retention every hour until ctx ends.
func (j *Jobs) Run(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	var lastRetention, lastUsage time.Time
	for {
		retention := time.Since(lastRetention) > time.Hour
		usage := time.Since(lastUsage) > usageEvery
		ran, err := j.once(ctx, retention, usage)
		if err != nil && ctx.Err() == nil {
			j.log.ErrorContext(ctx, "periodic jobs", logger.Err(err))
		}
		// A failed run is retried at its next turn, not every minute: the
		// health panel shows the error meanwhile.
		if ran && retention {
			lastRetention = time.Now()
		}
		if ran && usage {
			lastUsage = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// once runs every job due, each on its own: one failing doesn't hold up the
// others. ran is false when another replica holds the lock.
func (j *Jobs) once(ctx context.Context, retention, usage bool) (ran bool, err error) {
	tx, err := j.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // releases the lock
	var got bool
	if err := tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock($1)", jobsLockKey).Scan(&got); err != nil {
		return false, err
	}
	if !got {
		return false, nil
	}

	var errs []error
	jobs := j.jobs()
	for _, s := range jobSchedule {
		switch {
		case s.Every >= time.Hour && !retention, s.Every == usageEvery && !usage:
			continue
		}
		if err := j.record(ctx, s.Name, jobs[s.Name]); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", s.Name, err))
		}
	}
	return true, errors.Join(errs...)
}

// jobs are what each job in jobSchedule runs.
func (j *Jobs) jobs() map[string]func(context.Context) error {
	return map[string]func(context.Context) error{
		"driver_check":    j.checks.Drivers,
		"eta_check":       j.checks.ETAs,
		"pickup_check":    j.checks.Pickups,
		"route_check":     j.checks.Routes,
		"stop_check":      j.checks.Stops,
		"recording_check": j.checks.Recording,
		"outbox_requeue": func(ctx context.Context) error {
			if err := errors.Join(j.texts.RequeueStuck(ctx), j.emails.RequeueStuck(ctx), j.q.RequeueStuckWebhooks(ctx)); err != nil {
				return err
			}
			return errors.Join(j.observeOutbox(ctx), j.observeDatabase(ctx))
		},
		"push_receipts":       j.pushes.CheckReceipts,
		"billing":             j.billing.Run,
		"plan_limits":         j.billing.CheckUsage,
		"papers_check":        j.CheckPapers,
		"tracking_partitions": j.TrackingPartitions,
		"retention":           j.Retention,
	}
}

// observeOutbox publishes how many texts and emails are waiting to be sent,
// and for how long, for /metrics.
func (j *Jobs) observeOutbox(ctx context.Context) error {
	rows, err := j.q.OutboxWaiting(ctx)
	if err != nil {
		return err
	}
	for _, r := range rows {
		metrics.OutboxWaiting.WithLabelValues(r.Channel).Set(float64(r.Waiting))
		var age float64
		if !r.Oldest.IsZero() {
			age = time.Since(r.Oldest).Seconds()
		}
		metrics.OutboxOldest.WithLabelValues(r.Channel).Set(age)
	}
	return nil
}

// observeDatabase publishes how close Postgres is to the connections it
// allows, and when the last backup finished, for /metrics.
func (j *Jobs) observeDatabase(ctx context.Context) error {
	var used float64
	if err := j.pool.QueryRow(ctx, `
		SELECT count(*)::float8 / (current_setting('max_connections')::int - current_setting('superuser_reserved_connections')::int)
		FROM pg_stat_activity WHERE backend_type = 'client backend'`).Scan(&used); err != nil {
		return err
	}
	metrics.DatabaseConnections.Set(used)
	var following int
	var lag float64
	if err := j.pool.QueryRow(ctx, `SELECT count(DISTINCT client_addr), COALESCE(max(EXTRACT(EPOCH FROM replay_lag)), 0)::float8
		FROM pg_stat_replication WHERE state = 'streaming' AND application_name = 'walreceiver'`).Scan(&following, &lag); err != nil {
		return err
	}
	metrics.DatabaseCopiesMissing.Set(float64(max(j.direct.Copies()-following, 0)))
	metrics.DatabaseCopyLag.Set(lag)
	last, err := j.q.LastBackup(ctx)
	if err != nil && !isNoRows(err) {
		return err
	}
	var at float64
	if last != nil {
		at = float64(last.Unix())
	}
	metrics.BackupLastSuccess.Set(at)
	return nil
}

// Retention deletes data past its keeping period and removes customers'
// details from shipments finished more than a year ago (FR-041). A part
// that fails doesn't keep the others from their work.
func (j *Jobs) Retention(ctx context.Context) error {
	now := j.now()
	before := func(keep time.Duration) time.Time { return now.Add(-keep) }
	var errs []error
	part := func(what string, err error) {
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", what, err))
		}
	}
	// some is part for one that says how many it did.
	some := func(what string, n int64, err error) {
		part(what, err)
		if err == nil && n > 0 {
			j.log.InfoContext(ctx, "retention", slog.String("removed", what), slog.Int64("count", n))
		}
	}

	shipments, err := j.data.AnonymiseFinished(ctx, now.Add(-j.cfg.RetainShipments))
	some("customer details of old shipments", int64(shipments), err)
	days, err := j.partitions.Drop(ctx, before(retainTracking))
	some("days of positions", int64(days), err)
	part("sent events", j.q.DeleteSentOutboxEvents(ctx, new(before(retainOutbox))))
	part("messages handled", j.q.DeleteOldProcessedMessages(ctx, before(retainProcessed)))
	part("alerts", j.alerts.DeleteOld(ctx))
	part("idempotency keys", j.keys.Prune(ctx))
	part("texts", j.texts.DeleteOld(ctx, before(retainSMS), before(retainEarlySMSReports)))
	part("email", j.emails.DeleteOld(ctx, before(retainEmail)))
	part("webhook deliveries", j.q.DeleteOldWebhookDeliveries(ctx, before(retainWebhooks)))
	part("email links", j.access.DeleteOldLinks(ctx, now.Add(-retainLinks)))
	drivers, err := j.feed.DeleteOld(ctx)
	some("drivers' change feeds", drivers, err)
	part("phones and their reports", j.phones.DeleteOld(ctx))
	files, err := j.uploads.Expire(ctx)
	some("uploads no delivery used", int64(files), err)
	part("broadcasts", j.broadcasts.DeleteOld(ctx))
	part("sign-ups", j.access.DeleteOldSignUps(ctx, now))
	part("sessions", j.sessions.DeleteExpired(ctx))
	part("codes", j.codes.DeleteExpired(ctx))
	return errors.Join(errs...)
}

// TrackingPartitions makes the coming week's partitions of
// tracking_events, and those of recent days whose positions arrived before
// their partition existed. It runs hourly with retention, so a missed run
// leaves a week of margin.
func (j *Jobs) TrackingPartitions(ctx context.Context) error {
	made, err := j.partitions.Make(ctx, partitionsAhead, retainTracking)
	if err != nil {
		return err
	}
	if made > 0 {
		j.log.InfoContext(ctx, "made tracking partitions", slog.Int("partitions", made))
	}
	return nil
}
