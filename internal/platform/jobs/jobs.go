// Package jobs runs what is due on time rather than when someone asks: the scheduler's
// checks, renewals, retention. What the jobs are is internal/app's to say; here is when each
// runs, that none runs twice at once however many processes there are, and how each last went.
//
// Without RabbitMQ a process runs them itself (Run). With it, one scheduler names them as
// they fall due (Schedule) and the workers do them (Do).
package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/jobs/store"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/metrics"
	"github.com/kiflet/backend/pkg/tracing"
)

const (
	// The advisory locks. The application's others are cmd/server's migrateLockKey
	// (7_311_043) and the relay's relayLock: each must differ, or a leader that holds its own
	// for good would keep another process waiting.
	turnLock     = 7_311_042
	scheduleLock = 7_311_044

	// check is how often the jobs are looked through for what is due, and early how long
	// before its time one is run: one that started a moment after its minute is due again in
	// the next.
	check = time.Minute
	early = 10 * time.Second
	// leaseSpare is how long past its interval a job's lease lasts: the most that a worker
	// which dies meanwhile keeps the job waiting.
	leaseSpare = 10 * time.Minute
)

// Job is something that is done on time.
type Job struct {
	// Name is what it is kept and counted by, and Label what the operator's page calls it.
	Name  string
	Label string
	Every time.Duration
	Do    func(ctx context.Context) error
}

// due says whether a job that last ran at a time is to run again.
func (j Job) due(last, now time.Time) bool { return now.Sub(last) >= j.Every-early }

// List are the jobs, in the order that they run.
type List []Job

// Find is a job by its name.
func (l List) Find(name string) (Job, bool) {
	i := slices.IndexFunc(l, func(j Job) bool { return j.Name == name })
	if i < 0 {
		return Job{}, false
	}
	return l[i], true
}

// db is the database (database.Pool).
type db interface {
	database.Conn
	InTx(ctx context.Context, fn func(ctx context.Context, tx *database.Tx) error) error
}

// direct opens connections past PgBouncer (database.Direct).
type direct interface {
	Open(ctx context.Context) (*pgx.Conn, error)
}

// Jobs runs a List.
type Jobs struct{ Deps }

// Deps are what Jobs needs.
type Deps struct {
	List   List
	DB     db
	Direct direct
	Now    func() time.Time
	Log    *slog.Logger
}

// New makes Jobs.
func New(d Deps) *Jobs { return &Jobs{d} }

// Run runs the jobs in this process as they fall due, until ctx ends. Of several processes
// that run them, one at a time does.
func (j *Jobs) Run(ctx context.Context) {
	last := map[string]time.Time{}
	tick := time.NewTicker(check)
	defer tick.Stop()
	for {
		if err := j.turn(ctx, last); err != nil && ctx.Err() == nil {
			j.Log.ErrorContext(ctx, "periodic jobs", logger.Err(err))
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// turn runs what is due, unless another process is at it. last is when this one last ran
// each. One that fails doesn't hold up the others, and runs again when it is next due: the
// operator's page shows its error meanwhile.
func (j *Jobs) turn(ctx context.Context, last map[string]time.Time) error {
	return j.DB.InTx(ctx, func(held context.Context, tx *database.Tx) error {
		mine, err := store.New(tx).HoldTurn(held, turnLock)
		if err != nil {
			return fmt.Errorf("take the turn: %w", err)
		}
		if !mine {
			return nil
		}
		var errs []error
		for _, job := range j.List {
			now := j.Now()
			if !job.due(last[job.Name], now) {
				continue
			}
			last[job.Name] = now
			if err := j.record(ctx, job); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", job.Name, err))
			}
		}
		return errors.Join(errs...)
	})
}

// Do does one job, as a worker does when the scheduler names it. It holds the job's lease
// meanwhile, so that no job is done twice at once while different ones run on different
// workers. A job that fails is recorded and runs again at its next turn: only a failure to
// do it at all is an error.
func (j *Jobs) Do(ctx context.Context, name string) error {
	job, ok := j.List.Find(name)
	if !ok {
		j.Log.WarnContext(ctx, "no such job", slog.String("job", name))
		return nil
	}
	q := store.New(j.DB)
	_, err := q.LeaseJob(ctx, store.LeaseJobParams{Name: name, Seconds: (job.Every + leaseSpare).Seconds()})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // it is being done elsewhere
	}
	if err != nil {
		return fmt.Errorf("lease the job %s: %w", name, err)
	}
	defer func() {
		if err := q.ReleaseJob(context.WithoutCancel(ctx), name); err != nil {
			j.Log.WarnContext(ctx, "release job", logger.Err(err), slog.String("job", name))
		}
	}()
	ctx, span := tracing.Start(ctx, "job "+name)
	err = j.record(ctx, job)
	tracing.End(span, err)
	if err != nil && ctx.Err() == nil {
		j.Log.ErrorContext(ctx, "job", logger.Err(err), slog.String("job", name))
	}
	return nil
}

// record does a job and keeps how it went, for the operator's page and the metrics.
func (j *Jobs) record(ctx context.Context, job Job) error {
	started := j.Now()
	err := job.Do(ctx)
	took := j.Now().Sub(started)
	metrics.JobDuration.WithLabelValues(job.Name).Observe(took.Seconds())
	run := store.RecordJobRunParams{
		Name: job.Name, StartedAt: started,
		DurationMs: int32(min(took.Milliseconds(), 1<<31-1)), //nolint:gosec // it fits
	}
	if err != nil {
		run.Error = new(shortened(err.Error()))
		metrics.JobFailures.WithLabelValues(job.Name).Inc()
	} else {
		metrics.JobLastSuccess.WithLabelValues(job.Name).SetToCurrentTime()
	}
	if kept := store.New(j.DB).RecordJobRun(ctx, run); kept != nil && ctx.Err() == nil {
		j.Log.ErrorContext(ctx, "record job run", logger.Err(kept), slog.String("job", job.Name))
	}
	return err
}

// shortened is an error as it is kept: its first 500 letters.
func shortened(said string) string {
	const most = 500
	letters := []rune(said)
	return string(letters[:min(len(letters), most)])
}
