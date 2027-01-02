package app

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/work"
)

var (
	now     = time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	errDown = errors.New("the connection was lost")
	company = uuid.New()
	almaz   = identity.Actor{TenantID: company, UserID: uuid.New(), Name: "Almaz", Role: "admin", IP: "10.0.0.1"}
	// hana dispatches, and may change nothing here.
	hana = identity.Actor{TenantID: company, UserID: uuid.New(), Name: "Hana", Role: "dispatcher"}
)

// played plays Postgres, with the rows that each query finds, and the rest of the app.
type played struct {
	pgx.Tx
	// Messages go out several at a time.
	mu    sync.Mutex
	finds map[string][]any
	// batches are what a query finds each time, when that isn't the same.
	batches map[string][][]any
	// fails are the errors of what is asked of anyone, by its name.
	fails map[string]error
	gave  map[string][][]any // what each query was given, each time
	ran   []string           // what was asked, in order

	recorded  []audit.Entry
	given     []uuid.UUID // the messages handed to their sender
	woken     int
	sender    work.Sender
	committed bool
}

func newPlayed() *played {
	return &played{
		finds: map[string][]any{}, batches: map[string][][]any{}, fails: map[string]error{}, gave: map[string][][]any{},
	}
}

func (p *played) keys() *Keys {
	return NewKeys(KeysDeps{
		DB: p, Companies: p, Audit: p, Log: slog.New(slog.DiscardHandler), SupportEmail: "help@kiflet.example",
	})
}

func (p *played) webhooks() *Webhooks {
	return NewWebhooks(WebhooksDeps{
		DB: p, Companies: p, Audit: p, Work: p, Log: slog.New(slog.DiscardHandler),
		Product: "Kiflet", Site: "https://kiflet.example", Now: func() time.Time { return now },
	})
}

// asked notes that something was asked for, and is the error it ends in.
func (p *played) asked(what string) error {
	p.ran = append(p.ran, what)
	return p.fails[what]
}

// The rest of the app.

func (p *played) Hold(_ context.Context, _ *database.Tx, id uuid.UUID) (tenancy.Company, error) {
	return tenancy.Company{ID: id}, p.asked("the company")
}

func (p *played) Write(_ context.Context, _ database.Conn, e audit.Entry) {
	p.recorded = append(p.recorded, e)
}

func (p *played) Give(_ context.Context, k work.Kind, ids []uuid.UUID) {
	if k == work.Webhooks {
		p.given = append(p.given, ids...)
	}
}

func (p *played) Wake(_ context.Context, k work.Kind) {
	if k == work.Webhooks {
		p.woken++
	}
}

func (p *played) Run(_ context.Context, s work.Sender) { p.sender = s }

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

// query notes a query, and is what it finds.
func (p *played) query(sql string, args []any) ([]any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	name, _, _ := strings.Cut(strings.TrimPrefix(sql, "-- name: "), " ")
	p.gave[name] = append(p.gave[name], args)
	found := p.finds[name]
	if next := p.batches[name]; len(next) > 0 {
		found, p.batches[name] = next[0], next[1:]
	}
	return found, p.asked(name)
}

func (p *played) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	_, err := p.query(sql, args)
	return pgconn.CommandTag{}, err
}

func (p *played) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	found, err := p.query(sql, args)
	if err == nil && len(found) == 0 {
		err = pgx.ErrNoRows
	}
	return &rows{of: found, at: 1, err: err}
}

func (p *played) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	found, err := p.query(sql, args)
	return &rows{of: found}, err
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
