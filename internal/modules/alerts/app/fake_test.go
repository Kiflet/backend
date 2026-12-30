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

	"github.com/kiflet/backend/internal/modules/alerts/domain"
	"github.com/kiflet/backend/internal/modules/alerts/store"
	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/live"
)

var (
	// now is after midnight in Addis Ababa, and the day before in UTC.
	now     = time.Date(2026, 12, 29, 22, 0, 0, 0, time.UTC)
	addis   = time.FixedZone("EAT", 3*60*60)
	errDown = errors.New("the connection was lost")
	company = uuid.New()
	almaz   = identity.Actor{TenantID: company, UserID: uuid.New(), Name: "Almaz", Role: "admin", IP: "10.0.0.1"}
	loadID  = uuid.New()
	kebede  = uuid.New()
	raised  = uuid.New()
)

// played plays Postgres, with the rows that each query finds, and the modules that an
// alert goes through.
type played struct {
	pgx.Tx
	finds map[string][]any
	// changes is how many rows each change finds.
	changes map[string]int
	// fails are the errors of what is asked of anyone, by its name.
	fails map[string]error
	gave  map[string][][]any // what each query was given, each time
	ran   []string           // what was asked, in order

	held      int // how many deliveries wait for the office
	texts     []notify.Text
	emails    []notify.Email
	told      []live.Update
	recorded  []audit.Entry
	committed bool
}

// newPlayed is a database where a new alert is news.
func newPlayed() *played {
	return &played{
		finds:   map[string][]any{"CreateAlert": {raised}},
		changes: map[string]int{}, fails: map[string]error{}, gave: map[string][][]any{},
	}
}

func (p *played) clock() time.Time { return now }

func (p *played) alerts() *Alerts {
	return New(Deps{
		DB: p, Deliveries: p, Texts: p, Emails: emailed{p}, Dashboards: p, Product: "Kiflet",
		Site: "https://kiflet.example", Zone: addis, Now: p.clock,
	})
}

func (p *played) inbox() *Inbox { return NewInbox(p, addis, p.clock) }

func (p *played) settings() *Settings { return NewSettings(p, p, p) }

// within runs fn in a transaction.
func (p *played) within(ctx context.Context, fn func(context.Context, *database.Tx) error) error {
	return database.Run(ctx, p, fn)
}

// asked notes that something was asked for, and is the error it ends in.
func (p *played) asked(what string) error {
	p.ran = append(p.ran, what)
	return p.fails[what]
}

// The other modules.

func (p *played) CountHeld(_ context.Context, _ database.Conn, tenantID, load uuid.UUID) (int, error) {
	p.gave["held"] = append(p.gave["held"], []any{tenantID, load})
	return p.held, p.asked("held")
}

func (p *played) Hold(_ context.Context, _ *database.Tx, id uuid.UUID) (tenancy.Company, error) {
	return tenancy.Company{ID: id}, p.asked("the company")
}

func (p *played) Queue(_ context.Context, _ *database.Tx, m notify.Text) {
	p.texts = append(p.texts, m)
}

func (p *played) Send(_ context.Context, id uuid.UUID, u live.Update) {
	if id == company {
		p.told = append(p.told, u)
	}
}

func (p *played) Write(_ context.Context, _ database.Conn, e audit.Entry) {
	p.recorded = append(p.recorded, e)
}

type emailed struct{ *played }

func (e emailed) Queue(_ context.Context, _ *database.Tx, m notify.Email) {
	e.emails = append(e.emails, m)
}

// raising takes the alerts that the checks find.
type raising struct {
	got []domain.Alert
	err error
}

func (r *raising) Raise(_ context.Context, _ *database.Tx, a domain.Alert) error {
	r.got = append(r.got, a)
	return r.err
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
	name, err := p.query(sql, args)
	if p.changes[name] > 0 {
		return pgconn.NewCommandTag("UPDATE 1"), err
	}
	return pgconn.CommandTag{}, err
}

func (p *played) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	name, err := p.query(sql, args)
	if err == nil && len(p.finds[name]) == 0 {
		err = pgx.ErrNoRows
	}
	return &rows{of: p.finds[name], at: 1, err: err}
}

func (p *played) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	name, err := p.query(sql, args)
	return &rows{of: p.finds[name]}, err
}

// rows are structs, whose fields are the columns, or the only column's values.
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
	if len(to) == 1 {
		reflect.ValueOf(to[0]).Elem().Set(of)
		return nil
	}
	for i, dest := range to {
		reflect.ValueOf(dest).Elem().Set(of.Field(i))
	}
	return nil
}

// ruledBy has the company's rules be these.
func (p *played) ruledBy(r domain.Rules) {
	p.finds["GetAlertRules"] = []any{store.AlertRule{
		TenantID: company, ProblemsOn: r.ProblemsOn, LateOn: r.LateOn, LateMinutes: int32(r.LateMinutes),
		OfflineOn: r.OfflineOn, OfflineMinutes: int32(r.OfflineMinutes), StopOn: r.StopOn,
		StopMinutes: int32(r.StopMinutes), RouteOn: r.RouteOn, RouteKm: int32(r.RouteKm), Version: 4,
	}}
}
