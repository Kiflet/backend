package jobs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/jobs/store"
)

// State is how a job is doing.
type State string

// The states of a job.
const (
	OK      State = "ok"
	Failing State = "failing"
	// NotRunning is one that no process does.
	NotRunning State = "not_running"
)

// States are all of them.
var States = []State{OK, Failing, NotRunning}

// Status is how a job is doing, and how it last went.
type Status struct {
	Job   Job
	State State
	// Last is nil for one that never ran.
	Last *Went
}

// Went is how a job last went, and how often it has run.
type Went struct {
	StartedAt time.Time
	Took      time.Duration
	// Error is nil when it went well, which it last did at LastOK, if it ever did.
	Error    *string
	LastOK   *time.Time
	Runs     int
	Failures int
}

// Status is how each job is doing. One that hasn't started for three times its interval has
// no process that does it.
func (j *Jobs) Status(ctx context.Context) ([]Status, error) {
	const turns = 3
	runs, err := j.runs(ctx)
	if err != nil {
		return nil, err
	}
	now := j.Now()
	out := make([]Status, len(j.List))
	for i, job := range j.List {
		out[i] = Status{Job: job, State: NotRunning}
		r, ran := runs[job.Name]
		if !ran {
			continue
		}
		out[i].Last = &Went{
			StartedAt: r.StartedAt, Took: time.Duration(r.DurationMs) * time.Millisecond,
			Error: r.Error, LastOK: r.LastOkAt, Runs: int(r.Runs), Failures: int(r.Failures),
		}
		switch {
		case now.Sub(r.StartedAt) > turns*job.Every+check:
		case r.Error != nil:
			out[i].State = Failing
		default:
			out[i].State = OK
		}
	}
	return out, nil
}

// LastBackup is when scripts/backup.sh last finished; nil if it never has.
func LastBackup(ctx context.Context, conn database.Conn) (*time.Time, error) {
	at, err := store.New(conn).LastBackup(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // there was none
	}
	if err != nil {
		return nil, fmt.Errorf("the last backup: %w", err)
	}
	return at, nil
}
