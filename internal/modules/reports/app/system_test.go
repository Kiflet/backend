package app

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/reports/store"
	"github.com/kiflet/backend/internal/platform/database/databasetest"
	"github.com/kiflet/backend/internal/platform/jobs"
)

// running plays the database and everything that works in the background.
type running struct {
	*databasetest.Postgres

	fails map[string]error
	clock time.Time
}

// schemaVersion is the name that the played Postgres knows the question by, which isn't one
// of the store's.
const schemaVersion = "SELECT"

func newRunning() *running {
	r := &running{Postgres: databasetest.New(), fails: map[string]error{}, clock: now}
	r.Finds["MeasureDatabase"], r.Finds[schemaVersion] = []any{int64(4096)}, []any{int64(20261230)}
	r.Finds["LastBackup"] = []any{new(now.Add(-time.Hour))}
	r.Finds["CountMessages"] = []any{
		store.CountMessagesRow{Channel: "email", Status: "sent", Messages: 7, Oldest: now.Add(-3 * time.Hour)},
		store.CountMessagesRow{Channel: "sms", Status: "queued", Messages: 2, Oldest: now.Add(-time.Minute)},
	}
	return r
}

func (*running) Connections() (open, used int) { return 5, 2 }

func (r *running) Status(context.Context) ([]jobs.Status, error) {
	return []jobs.Status{{Job: jobs.Job{Name: "retention"}, State: jobs.OK}}, r.fails["Status"]
}

func (r *running) Lag(context.Context) (int, time.Duration, error) {
	return 3, time.Minute, r.fails["Lag"]
}

func (r *running) Waiting(context.Context) (int, error) { return 4, r.fails["Waiting"] }

func (r *running) health(t *testing.T, by identity.Actor) (Health, error) {
	t.Helper()
	return NewSystem(SystemDeps{DB: r, Jobs: r, Events: r, Questions: r, Now: func() time.Time {
		r.clock = r.clock.Add(1500 * time.Microsecond) // how long the database takes
		return r.clock
	}}).Health(t.Context(), by)
}

var operator = identity.Actor{UserID: uuid.New(), Name: "Kebede", Role: "platform_admin"}

func TestHealth(t *testing.T) {
	r := newRunning()
	got, err := r.health(t, operator)
	if err != nil {
		t.Fatal(err)
	}
	want := Health{
		Database: Database{Reply: 1500 * time.Microsecond, Size: 4096, Schema: 20261230, Open: 5, Used: 2},
		Events:   3, OldestEvent: time.Minute, Questions: 4, LastBackupAt: new(now.Add(-time.Hour)),
		Jobs: []jobs.Status{{Job: jobs.Job{Name: "retention"}, State: jobs.OK}},
		Messages: []Messages{
			{Channel: "email", Status: "sent", Count: 7, Oldest: now.Add(-3 * time.Hour)},
			{Channel: "sms", Status: "queued", Count: 2, Oldest: now.Add(-time.Minute)},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, want\n%+v", got, want)
	}
	r.Fails["LastBackup"] = pgx.ErrNoRows
	if got, err := r.health(t, operator); err != nil || got.LastBackupAt != nil {
		t.Errorf("before the first backup: %v, %v", got.LastBackupAt, err)
	}
}

// TestHealthRefused: it is for whoever runs Kiflet, and nobody else's to ask.
func TestHealthRefused(t *testing.T) {
	r := newRunning()
	owner := identity.Actor{TenantID: company, UserID: uuid.New(), Name: "Almaz", Role: "admin"}
	if _, err := r.health(t, owner); !errors.Is(err, identity.ErrNotAllowed) || len(r.Ran) != 0 {
		t.Errorf("%v, having run %v", err, r.Ran)
	}
}

func TestHealthWithoutADatabase(t *testing.T) {
	for _, query := range []string{"MeasureDatabase", schemaVersion, "LastBackup", "CountMessages"} {
		r := newRunning()
		r.Fails[query] = errDown
		if _, err := r.health(t, operator); !errors.Is(err, errDown) {
			t.Errorf("without %s: %v", query, err)
		}
	}
	for _, part := range []string{"Status", "Lag", "Waiting"} {
		r := newRunning()
		r.fails[part] = errDown
		if _, err := r.health(t, operator); !errors.Is(err, errDown) {
			t.Errorf("without %s: %v", part, err)
		}
	}
}
