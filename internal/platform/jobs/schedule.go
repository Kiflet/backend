package jobs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kiflet/backend/internal/platform/jobs/store"
	"github.com/kiflet/backend/pkg/logger"
)

// Publish names a job for the workers to do.
type Publish func(ctx context.Context, job Job) error

// Schedule publishes the jobs as they fall due, until ctx ends. Every scheduler runs it, and
// the one that holds the lock publishes. A job is due when it last started and was last
// published at least its interval ago, so that one still waiting in the queue isn't
// published again, and a scheduler that takes over carries on where the last one stopped.
func (j *Jobs) Schedule(ctx context.Context, publish Publish) {
	const pause = 10 * time.Second
	for {
		if err := j.lead(ctx, publish); err != nil && ctx.Err() == nil {
			j.Log.WarnContext(ctx, "scheduler stopped", logger.Err(err))
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}

// lead holds the scheduler's lock and publishes what is due each minute. It returns nil when
// another scheduler holds it.
func (j *Jobs) lead(ctx context.Context, publish Publish) error {
	const answers = 10 * time.Second
	// The connection holds the lock: closing it lets go.
	conn, err := j.Direct.Open(ctx)
	if err != nil {
		return fmt.Errorf("open the scheduler's connection: %w", err)
	}
	defer conn.Close(context.WithoutCancel(ctx)) //nolint:errcheck // it lets go either way
	leader, err := store.New(conn).Lead(ctx, scheduleLock)
	if err != nil {
		return fmt.Errorf("take the scheduler's lock: %w", err)
	}
	if !leader {
		return nil
	}
	j.Log.InfoContext(ctx, "scheduler leading")
	published := map[string]time.Time{}
	tick := time.NewTicker(check)
	defer tick.Stop()
	for {
		// The lock lives as long as the connection: once that has gone, another may lead.
		alive, cancel := context.WithTimeout(ctx, answers)
		err := conn.Ping(alive)
		cancel()
		if err != nil {
			return fmt.Errorf("the scheduler's connection: %w", err)
		}
		if err := j.publishDue(ctx, publish, published); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// publishDue publishes what is due. published is when this scheduler last published each;
// one that can't be is tried again in a minute.
func (j *Jobs) publishDue(ctx context.Context, publish Publish, published map[string]time.Time) error {
	runs, err := j.runs(ctx)
	if err != nil {
		return err
	}
	now := j.Now()
	var errs []error
	for _, job := range j.List {
		if !job.due(runs[job.Name].StartedAt, now) || !job.due(published[job.Name], now) {
			continue
		}
		if err := publish(ctx, job); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", job.Name, err))
			continue
		}
		published[job.Name] = now
	}
	if err := errors.Join(errs...); err != nil && ctx.Err() == nil {
		j.Log.WarnContext(ctx, "publish jobs", logger.Err(err))
	}
	return nil
}

// runs are how each job last went, by its name.
func (j *Jobs) runs(ctx context.Context) (map[string]store.JobRun, error) {
	rows, err := store.New(j.DB).ListJobRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("how the jobs last went: %w", err)
	}
	runs := make(map[string]store.JobRun, len(rows))
	for _, r := range rows {
		runs[r.Name] = r
	}
	return runs, nil
}
