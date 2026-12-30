package jobs

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/platform/database/databasetest"
	"github.com/kiflet/backend/internal/platform/jobs/store"
)

var (
	now     = time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	errDown = errors.New("the connection was lost")
)

// played plays Postgres, and keeps which jobs were done.
type played struct {
	*databasetest.Postgres

	at   time.Time
	done []string
	// broken are the jobs that fail.
	broken map[string]error
}

func newPlayed() *played {
	p := &played{Postgres: databasetest.New(), at: now, broken: map[string]error{}}
	p.Finds["HoldTurn"], p.Finds["LeaseJob"] = []any{true}, []any{true}
	return p
}

// Open is an address that nobody answers at.
func (*played) Open(context.Context) (*pgx.Conn, error) { return nil, errDown }

// jobs are three: two each minute and one each hour. Doing one takes a second.
func (p *played) jobs() *Jobs {
	job := func(name string, every time.Duration) Job {
		return Job{Name: name, Label: "The " + name, Every: every, Do: func(context.Context) error {
			p.done = append(p.done, name)
			p.at = p.at.Add(time.Second)
			return p.broken[name]
		}}
	}
	return New(Deps{
		List: List{job("drivers", time.Minute), job("texts", time.Minute), job("retention", time.Hour)},
		DB:   p, Direct: p, Now: func() time.Time { return p.at }, Log: slog.New(slog.DiscardHandler),
	})
}

// did are the jobs done since it was last asked.
func (p *played) did(t *testing.T, when string, want ...string) {
	t.Helper()
	if !slices.Equal(p.done, want) {
		t.Errorf("%s: did %v, want %v", when, p.done, want)
	}
	p.done = nil
}

// TestTurn: each job runs at its own interval, and one that fails holds up neither the
// others nor its own next turn.
func TestTurn(t *testing.T) {
	p := newPlayed()
	p.broken["drivers"] = errDown
	j, last := p.jobs(), map[string]time.Time{}
	if err := j.turn(t.Context(), last); !errors.Is(err, errDown) || !strings.Contains(err.Error(), "drivers") {
		t.Errorf("a job that failed: %v", err)
	}
	p.did(t, "at the start", "drivers", "texts", "retention")

	clear(p.broken)
	p.at = now.Add(30 * time.Second)
	if err := j.turn(t.Context(), last); err != nil {
		t.Fatal(err)
	}
	p.did(t, "half a minute later")
	p.at = now.Add(time.Minute)
	if err := j.turn(t.Context(), last); err != nil {
		t.Fatal(err)
	}
	p.did(t, "a minute later", "drivers", "texts")
	p.at = now.Add(time.Hour)
	if err := j.turn(t.Context(), last); err != nil {
		t.Fatal(err)
	}
	p.did(t, "an hour later", "drivers", "texts", "retention")
}

// TestTurnOfAnother: while another process is at it, this one does nothing, and is still due.
func TestTurnOfAnother(t *testing.T) {
	p := newPlayed()
	p.Finds["HoldTurn"] = []any{false}
	j, last := p.jobs(), map[string]time.Time{}
	if err := j.turn(t.Context(), last); err != nil {
		t.Fatal(err)
	}
	p.did(t, "while another is at it")
	p.Finds["HoldTurn"] = []any{true}
	if err := j.turn(t.Context(), last); err != nil {
		t.Fatal(err)
	}
	p.did(t, "once it has the turn", "drivers", "texts", "retention")
	if key := databasetest.Last[int64](t, p.Postgres, "HoldTurn"); key != turnLock {
		t.Errorf("held %d", key)
	}
	p.Fails["HoldTurn"] = errDown
	if err := j.turn(t.Context(), last); !errors.Is(err, errDown) {
		t.Errorf("without a database: %v", err)
	}
}

// TestRun: it starts at once, and ends with its context.
func TestRun(t *testing.T) {
	for name, fails := range map[string]error{"with a database": nil, "without one": errDown} {
		t.Run(name, func(t *testing.T) {
			p := newPlayed()
			p.Fails["HoldTurn"] = fails
			ctx, stop := context.WithCancel(t.Context())
			j := p.jobs()
			j.List = append(j.List, Job{Name: "last", Every: time.Minute, Do: func(context.Context) error {
				stop()
				return nil
			}})
			if fails != nil {
				time.AfterFunc(20*time.Millisecond, stop)
			}
			j.Run(ctx)
			if ran := len(p.done) == 3; ran != (fails == nil) {
				t.Errorf("did %v", p.done)
			}
		})
	}
}

// TestDo: a worker does the job that it was named, and only while it holds its lease.
func TestDo(t *testing.T) {
	p := newPlayed()
	if err := p.jobs().Do(t.Context(), "texts"); err != nil {
		t.Fatal(err)
	}
	p.did(t, "named", "texts")
	if want := []string{"LeaseJob", "RecordJobRun", "ReleaseJob"}; !slices.Equal(p.Ran, want) {
		t.Errorf("ran %v, want %v", p.Ran, want)
	}
	lease := databasetest.Last[store.LeaseJobParams](t, p.Postgres, "LeaseJob")
	if lease.Name != "texts" || lease.Seconds != 660 {
		t.Errorf("the lease: %+v", lease)
	}

	p.Finds["LeaseJob"] = nil
	if err := p.jobs().Do(t.Context(), "texts"); err != nil {
		t.Errorf("one that another worker does: %v", err)
	}
	p.did(t, "leased by another")
	p.Fails["LeaseJob"] = errDown
	if err := p.jobs().Do(t.Context(), "texts"); !errors.Is(err, errDown) {
		t.Errorf("without a database: %v", err)
	}
	p.did(t, "without a database")
	if err := p.jobs().Do(t.Context(), "coffee"); err != nil {
		t.Errorf("a job of an older version: %v", err)
	}
}

// TestDoFails: a job that fails isn't tried again before its next turn, whatever else goes
// wrong, so its message isn't refused.
func TestDoFails(t *testing.T) {
	p := newPlayed()
	p.broken["texts"] = errors.New(strings.Repeat("ሀ", 600))
	p.Fails["ReleaseJob"] = errDown
	if err := p.jobs().Do(t.Context(), "texts"); err != nil {
		t.Error(err)
	}
	p.did(t, "failing", "texts")
	run := databasetest.Last[store.RecordJobRunParams](t, p.Postgres, "RecordJobRun")
	if run.Error == nil || *run.Error != strings.Repeat("ሀ", 500) {
		t.Errorf("kept the error as %v", run.Error)
	}
}

func TestRecord(t *testing.T) {
	p := newPlayed()
	j := p.jobs()
	texts, _ := j.List.Find("texts")
	if err := j.record(t.Context(), texts); err != nil {
		t.Fatal(err)
	}
	want := store.RecordJobRunParams{Name: "texts", StartedAt: now, DurationMs: 1000}
	if got := databasetest.Last[store.RecordJobRunParams](t, p.Postgres, "RecordJobRun"); !reflect.DeepEqual(got, want) {
		t.Errorf("kept %+v, want %+v", got, want)
	}
	p.Fails["RecordJobRun"] = errDown
	if err := j.record(t.Context(), texts); err != nil {
		t.Errorf("a job that was done but not kept: %v", err)
	}
}

// TestPublishDue: what neither ran nor was published for its interval is published, and what
// can't be is tried again.
func TestPublishDue(t *testing.T) {
	p := newPlayed()
	p.Finds["ListJobRuns"] = []any{
		store.JobRun{Name: "drivers", StartedAt: now.Add(-20 * time.Second)},
		store.JobRun{Name: "texts", StartedAt: now.Add(-55 * time.Second)},
	}
	j, published := p.jobs(), map[string]time.Time{}
	var named []string
	refuses := ""
	publish := func(_ context.Context, job Job) error {
		if job.Name == refuses {
			return errDown
		}
		named = append(named, job.Name)
		return nil
	}
	named = nil
	turn := func(when string, want ...string) {
		t.Helper()
		if err := j.publishDue(t.Context(), publish, published); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(named, want) {
			t.Errorf("%s: published %v, want %v", when, named, want)
		}
		named = nil
	}
	refuses = "texts"
	turn("at first", "retention")
	refuses = ""
	turn("a moment later", "texts")
	turn("while both wait in the queue")
	p.at = now.Add(time.Minute)
	turn("a minute later", "drivers", "texts")

	p.Fails["ListJobRuns"] = errDown
	if err := j.publishDue(t.Context(), publish, published); !errors.Is(err, errDown) {
		t.Errorf("without a database: %v", err)
	}
}

// TestScheduleWithoutADatabase: it tries again until its context ends.
func TestScheduleWithoutADatabase(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer stop()
	newPlayed().jobs().Schedule(ctx, func(context.Context, Job) error {
		t.Error("published without the lock")
		return nil
	})
	if ctx.Err() == nil {
		t.Error("it gave up")
	}
}

func TestStatus(t *testing.T) {
	p := newPlayed()
	ok := now.Add(-time.Hour)
	p.Finds["ListJobRuns"] = []any{
		store.JobRun{Name: "backup", StartedAt: now},
		store.JobRun{
			Name: "drivers", StartedAt: now.Add(-4 * time.Minute), DurationMs: 1500, LastOkAt: &ok,
			Error: new("no route"), Runs: 7, Failures: 2,
		},
		store.JobRun{Name: "texts", StartedAt: now.Add(-4*time.Minute - time.Second)},
	}
	got, err := p.jobs().Status(t.Context())
	if err != nil || len(got) != 3 {
		t.Fatalf("%+v, %v", got, err)
	}
	for i, want := range []State{Failing, NotRunning, NotRunning} {
		if got[i].State != want {
			t.Errorf("%s is %s, want %s", got[i].Job.Name, got[i].State, want)
		}
	}
	want := Went{
		StartedAt: now.Add(-4 * time.Minute), Took: 1500 * time.Millisecond, Error: new("no route"), LastOK: &ok,
		Runs: 7, Failures: 2,
	}
	if !reflect.DeepEqual(*got[0].Last, want) {
		t.Errorf("how it went: %+v, want %+v", *got[0].Last, want)
	}
	if got[2].Last != nil {
		t.Errorf("one that never ran went %+v", got[2].Last)
	}

	p.Finds["ListJobRuns"] = []any{store.JobRun{Name: "drivers", StartedAt: now}}
	if got, err = p.jobs().Status(t.Context()); err != nil || got[0].State != OK {
		t.Errorf("one that just ran: %+v, %v", got, err)
	}
	p.Fails["ListJobRuns"] = errDown
	if _, err = p.jobs().Status(t.Context()); !errors.Is(err, errDown) {
		t.Errorf("without a database: %v", err)
	}
}

func TestLastBackup(t *testing.T) {
	p := newPlayed()
	if at, err := LastBackup(t.Context(), p); at != nil || err != nil {
		t.Errorf("before the first: %v, %v", at, err)
	}
	p.Finds["LastBackup"] = []any{&now}
	if at, err := LastBackup(t.Context(), p); err != nil || at == nil || !at.Equal(now) {
		t.Errorf("after one: %v, %v", at, err)
	}
	p.Fails["LastBackup"] = errDown
	if _, err := LastBackup(t.Context(), p); !errors.Is(err, errDown) {
		t.Errorf("without a database: %v", err)
	}
}
