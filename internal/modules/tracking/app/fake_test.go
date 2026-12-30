package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/modules/tracking"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/live"
)

var (
	now     = time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	errDown = errors.New("the connection was lost")
)

// played plays Postgres, with the rows that each query finds, the queue to the tracking
// workers, the companies' settings, and the dashboards.
type played struct {
	pgx.Tx
	finds map[string][]any
	// fails are the errors of what is asked of anyone, by its name.
	fails map[string]error
	// refuses, when set, is asked of each query too.
	refuses func(name string, args []any) error
	gave    map[string][][]any // what each query was given, each time

	queued  []tracking.Batch
	copied  bool                         // a query was run on the copy of the database
	told    map[uuid.UUID][]liveLocation // what each company's dashboards were told
	log     bytes.Buffer
	commits int
}

// liveLocation is a "locations" message, as a dashboard reads it.
type liveLocation struct {
	Type string
	Data struct{ Drivers []Truck }
	size int
}

// nothing is a database without rows, where nothing fails.
func nothing() *played {
	return &played{
		finds: map[string][]any{}, fails: map[string]error{}, gave: map[string][][]any{}, told: map[uuid.UUID][]liveLocation{},
	}
}

func (p *played) clock() time.Time { return now }

func (p *played) logger() *slog.Logger { return slog.New(slog.NewTextHandler(&p.log, nil)) }

func (p *played) live() *Live { return NewLive(live.New(p, p.logger())) }

// positions stores what it is given, with a queue to the workers or without one.
func (p *played) positions(l *Live, queue Queue) *Positions {
	return NewPositions(PositionsDeps{DB: p, Queue: queue, Live: l, Now: p.clock, Log: p.logger()})
}

// The dashboards.

func (p *played) BroadcastToTenant(tenantID string, message []byte) {
	m := liveLocation{size: len(message)}
	if err := json.Unmarshal(message, &m); err != nil {
		m.Type = err.Error()
	}
	id := uuid.MustParse(tenantID)
	p.told[id] = append(p.told[id], m)
}

// The queue, to the tracking workers.

func (p *played) Enqueue(_ context.Context, b tracking.Batch) error {
	if err := p.fails["Enqueue"]; err != nil {
		return err
	}
	p.queued = append(p.queued, b)
	return nil
}

// The tenancy module.

func (p *played) Get(_ context.Context, _ database.Conn, id uuid.UUID) (tenancy.Company, error) {
	return tenancy.Company{ID: id, Settings: tenancy.Settings{RegionCity: "Adama"}}, p.fails["Get"]
}

// Postgres.

func (p *played) InTx(ctx context.Context, fn func(context.Context, *database.Tx) error) error {
	return database.Run(ctx, p, fn)
}

func (p *played) FromCopy(ctx context.Context, read func(context.Context) error) error {
	p.copied = true
	return read(ctx)
}

func (p *played) Commit(context.Context) error {
	p.commits++
	return p.fails["Commit"]
}
func (p *played) Rollback(context.Context) error { return nil }

// asked notes that a query was run, and is the error it ends in.
func (p *played) asked(sql string, args []any) (name string, err error) {
	name, _, _ = strings.Cut(strings.TrimPrefix(sql, "-- name: "), " ")
	p.gave[name] = append(p.gave[name], args)
	if err := p.fails[name]; err != nil {
		return name, err
	}
	if p.refuses != nil {
		return name, p.refuses(name, args)
	}
	return name, nil
}

func (p *played) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	_, err := p.asked(sql, args)
	return pgconn.CommandTag{}, err
}

func (p *played) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	name, err := p.asked(sql, args)
	if err == nil && len(p.finds[name]) == 0 {
		err = pgx.ErrNoRows
	}
	return &rows{of: p.finds[name], at: 1, err: err}
}

func (p *played) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	name, err := p.asked(sql, args)
	return &rows{of: p.finds[name]}, err
}

// rows are structs, whose fields are the columns.
type rows struct {
	pgx.Rows
	of  []any
	at  int
	err error
}

func (r *rows) Next() bool { r.at++; return r.at <= len(r.of) }
func (r *rows) Close()     {}
func (r *rows) Err() error { return r.err }
func (r *rows) Scan(to ...any) error {
	if r.err != nil {
		return r.err
	}
	of := reflect.ValueOf(r.of[r.at-1])
	for i, dest := range to {
		reflect.ValueOf(dest).Elem().Set(of.Field(i))
	}
	return nil
}
