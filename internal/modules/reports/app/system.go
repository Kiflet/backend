package app

import (
	"context"
	"fmt"
	"time"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/reports/store"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/jobs"
)

// systemDB is database.Pool, which knows its own connections.
type systemDB interface {
	database.Conn
	Connections() (open, used int)
}

// jobStates are how the timed jobs are doing (jobs.Jobs).
type jobStates interface {
	Status(ctx context.Context) ([]jobs.Status, error)
}

// outbox are the changes that wait for RabbitMQ (events.Outbox).
type outbox interface {
	Lag(ctx context.Context) (events int, oldest time.Duration, err error)
}

// questions are the companies' to Kiflet (support/app.Tickets).
type questions interface {
	Waiting(ctx context.Context) (int, error)
}

// System is how Kiflet runs, for whoever runs it (AC-049.6).
type System struct{ SystemDeps }

// SystemDeps are what System needs.
type SystemDeps struct {
	DB        systemDB
	Jobs      jobStates
	Events    outbox
	Questions questions
	Now       func() time.Time
}

// NewSystem makes System.
func NewSystem(d SystemDeps) *System { return &System{d} }

// Health is how the system runs at a moment.
type Health struct {
	Database Database
	// Events are the changes still to be published, the oldest of them for so long.
	Events       int
	OldestEvent  time.Duration
	Jobs         []jobs.Status
	Messages     []Messages
	Questions    int
	LastBackupAt *time.Time
}

// Database is how the database answers.
type Database struct {
	// Reply is how long it took to answer the simplest of questions.
	Reply time.Duration
	Size  int64
	// Schema is the newest migration that it has.
	Schema int64
	// Open and Used are this process's connections.
	Open, Used int
}

// Messages are the texts or the email in one state: those that wait, and those of the last
// day.
type Messages struct {
	Channel, Status string
	Count           int
	Oldest          time.Time
}

// Health measures the database, and reads how everything that works in the background does.
func (s *System) Health(ctx context.Context, by identity.Actor) (Health, error) {
	if !by.IsPlatformAdmin() {
		return Health{}, identity.ErrNotAllowed
	}
	var out Health
	var err error
	if out.Database, err = s.database(ctx); err != nil {
		return Health{}, err
	}
	if out.Jobs, err = s.Jobs.Status(ctx); err != nil {
		return Health{}, err
	}
	if out.Events, out.OldestEvent, err = s.Events.Lag(ctx); err != nil {
		return Health{}, err
	}
	if out.LastBackupAt, err = jobs.LastBackup(ctx, s.DB); err != nil {
		return Health{}, err
	}
	if out.Questions, err = s.Questions.Waiting(ctx); err != nil {
		return Health{}, err
	}
	rows, err := store.New(s.DB).CountMessages(ctx)
	if err != nil {
		return Health{}, fmt.Errorf("count the texts and the email: %w", err)
	}
	for _, r := range rows {
		out.Messages = append(out.Messages, Messages{
			Channel: r.Channel, Status: r.Status, Count: int(r.Messages), Oldest: r.Oldest,
		})
	}
	return out, nil
}

func (s *System) database(ctx context.Context) (Database, error) {
	asked := s.Now()
	if _, err := s.DB.Exec(ctx, "SELECT 1"); err != nil {
		return Database{}, fmt.Errorf("ask the database: %w", err)
	}
	out := Database{Reply: s.Now().Sub(asked)}
	var err error
	if out.Size, err = store.New(s.DB).MeasureDatabase(ctx); err != nil {
		return Database{}, fmt.Errorf("measure the database: %w", err)
	}
	if out.Schema, err = database.SchemaVersion(ctx, s.DB); err != nil {
		return Database{}, err
	}
	out.Open, out.Used = s.DB.Connections()
	return out, nil
}
