package app

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/messaging/store"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
)

var (
	now     = time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	errDown = errors.New("the connection was lost")
	almaz   = identity.Actor{TenantID: uuid.New(), UserID: uuid.New(), Name: "Almaz", IP: "10.0.0.1"}
	message = uuid.New()
)

// played plays Postgres, with the rows that each query finds, and the modules that a
// message to every driver goes through.
type played struct {
	pgx.Tx
	finds map[string][]any
	// fails are the errors of what is asked of anyone, by its name.
	fails map[string]error
	gave  map[string][][]any // what each query was given, each time
	ran   []string           // what was asked, in order

	texts     []notify.Text
	published []events.Event
	recorded  []audit.Entry
	committed bool
}

// onTheRoadNow is a database where these drivers have loads.
func onTheRoadNow(drivers ...store.ListDriversOnTheRoadRow) *played {
	p := &played{finds: map[string][]any{}, fails: map[string]error{}, gave: map[string][][]any{}}
	for _, d := range drivers {
		p.finds["ListDriversOnTheRoad"] = append(p.finds["ListDriversOnTheRoad"], d)
	}
	p.finds["CreateBroadcast"] = []any{store.Broadcast{ID: message, CreatedAt: now}}
	return p
}

func (p *played) broadcasts() *Broadcasts {
	return NewBroadcasts(Deps{
		DB: p, Companies: p, Texts: p, Bus: p, Audit: p, Now: func() time.Time { return now },
	})
}

// asked notes that something was asked for, and is the error it ends in.
func (p *played) asked(what string) error {
	p.ran = append(p.ran, what)
	return p.fails[what]
}

// The other modules.

func (p *played) Get(_ context.Context, _ database.Conn, id uuid.UUID) (tenancy.Company, error) {
	return tenancy.Company{ID: id, Settings: tenancy.Settings{Name: "Abyssinia"}}, p.asked("the company")
}

func (p *played) Queue(_ context.Context, _ *database.Tx, m notify.Text) {
	p.texts = append(p.texts, m)
}

func (p *played) Publish(_ context.Context, _ *database.Tx, e events.Event) error {
	p.published = append(p.published, e)
	return p.asked("the bus")
}

func (p *played) Write(_ context.Context, _ database.Conn, e audit.Entry) {
	p.recorded = append(p.recorded, e)
}

// Postgres.

func (p *played) InTx(ctx context.Context, fn func(context.Context, *database.Tx) error) error {
	return database.Run(ctx, p, fn)
}

func (p *played) Commit(context.Context) error {
	err := p.asked("the end")
	p.committed = err == nil
	return err
}
func (p *played) Rollback(context.Context) error { return nil }

func (p *played) query(sql string, args []any) (name string, err error) {
	name, _, _ = strings.Cut(strings.TrimPrefix(sql, "-- name: "), " ")
	p.gave[name] = append(p.gave[name], args)
	return name, p.asked(name)
}

func (p *played) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	_, err := p.query(sql, args)
	return pgconn.CommandTag{}, err
}

func (p *played) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	name, err := p.query(sql, args)
	return &rows{of: p.finds[name], at: 1, err: err}
}

func (p *played) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	name, err := p.query(sql, args)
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
