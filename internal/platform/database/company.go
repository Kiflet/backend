package database

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Every query names its company (sqlc's tests check). This is the wall behind
// that, for the query that names the wrong one or joins without it: work done
// for a company runs as the database role kiflet_company, which row-level
// security shows that company's rows and no others
// (migrations/20261227000100_company_wall.up.sql).
//
// Whose work it is comes with the context, from whoever authenticated it, and
// not from the query. Work that is for no one company, such as signing in,
// the queues' senders and the platform's own pages, says so.

// companyRole is the role a company's work runs as.
const companyRole = "kiflet_company"

// ErrNoCompany is the refusal of a query whose context doesn't say whose work
// it is: it is a mistake in the code, better refused than answered with
// nothing or with everything.
var ErrNoCompany = errors.New("the context doesn't say which company this is for: " +
	"database.ForCompany or database.ForEveryCompany")

type scopeKey struct{}

// scope is whose rows a query may see: one company's, or everyone's.
type scope struct {
	company uuid.UUID
	every   bool
}

func (s scope) said() bool { return s.every || s.company != uuid.Nil }

func scopeOf(ctx context.Context) scope {
	s, _ := ctx.Value(scopeKey{}).(scope)
	return s
}

// ForCompany is ctx for one company's work: its queries see and change that
// company's rows only.
func ForCompany(ctx context.Context, id uuid.UUID) context.Context {
	return context.WithValue(ctx, scopeKey{}, scope{company: id})
}

// ForEveryCompany is ctx for work that isn't one company's.
func ForEveryCompany(ctx context.Context) context.Context {
	return context.WithValue(ctx, scopeKey{}, scope{every: true})
}

// Pool is the app's connections, each query and transaction confined to the
// company its context names.
type Pool struct {
	pool *pgxpool.Pool
	copy *Copy
}

// Guard confines a pool's queries, and those of the copy of the database
// (Pool.FromCopy), which is nil when there is none.
func Guard(pool *pgxpool.Pool, copied *Copy) *Pool { return &Pool{pool: pool, copy: copied} }

// enter confines what follows it in the transaction. A role of 'none' is the
// one the connection signed in as.
const enter = "SELECT set_config('role', $1, true), set_config('kiflet.company', $2, true)"

func (s scope) args() []any {
	if s.every {
		return []any{"none", ""}
	}
	return []any{companyRole, s.company.String()}
}

func refuse(sql string) error {
	name := "a query"
	if rest, ok := strings.CutPrefix(sql, "-- name: "); ok {
		name, _, _ = strings.Cut(rest, " ")
	}
	return fmt.Errorf("%s: %w", name, ErrNoCompany)
}

// Exec runs a statement.
func (p *Pool) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	s := scopeOf(ctx)
	if !s.said() {
		return pgconn.CommandTag{}, refuse(sql)
	}
	if s.every {
		return p.pool.Exec(ctx, sql, args...)
	}
	sent, err := p.send(ctx, p.pool, s, sql, args)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	tag, err := sent.Exec()
	return tag, first(err, sent.Close())
}

// Query runs a query that returns rows.
func (p *Pool) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	s := scopeOf(ctx)
	if !s.said() {
		return nil, refuse(sql)
	}
	if s.every {
		return p.reading(ctx).Query(ctx, sql, args...)
	}
	sent, err := p.send(ctx, p.reading(ctx), s, sql, args)
	if err != nil {
		return nil, err
	}
	rows, err := sent.Query()
	if err != nil {
		rows.Close()
		return nil, first(err, sent.Close())
	}
	return &sentRows{Rows: rows, sent: sent}, nil
}

// QueryRow runs a query for one row.
func (p *Pool) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if scopeOf(ctx).every {
		return p.reading(ctx).QueryRow(ctx, sql, args...)
	}
	rows, err := p.Query(ctx, sql, args...)
	return sentRow{rows: rows, err: err}
}

// send sends the query with what confines it in front, in one message:
// Postgres runs them as one transaction, whose end takes the role off the
// connection again, and neither waits for the other's answer. A transaction
// around each query would cost two more round trips.
func (p *Pool) send(
	ctx context.Context, on *pgxpool.Pool, s scope, sql string, args []any,
) (pgx.BatchResults, error) {
	b := &pgx.Batch{}
	b.Queue(enter, s.args()...)
	b.Queue(sql, args...)
	sent := on.SendBatch(ctx, b)
	if _, err := sent.Exec(); err != nil {
		return nil, first(err, sent.Close())
	}
	return sent, nil
}

// first is the first of two errors: the statement's, or else the one of its
// transaction ending.
func first(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

// sentRows gives the connection back once the rows are read.
type sentRows struct {
	pgx.Rows
	sent   pgx.BatchResults
	closed bool
	err    error
}

func (r *sentRows) Next() bool {
	if r.Rows.Next() {
		return true
	}
	r.Close()
	return false
}

func (r *sentRows) Close() {
	r.Rows.Close()
	if !r.closed {
		r.closed = true
		r.err = r.sent.Close()
	}
}

func (r *sentRows) Err() error { return first(r.Rows.Err(), r.err) }

// sentRow is the first of the rows, as pgx's QueryRow gives it.
type sentRow struct {
	rows pgx.Rows
	err  error
}

func (r sentRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	defer r.rows.Close()
	if !r.rows.Next() {
		return first(r.rows.Err(), pgx.ErrNoRows)
	}
	err := r.rows.Scan(dest...)
	r.rows.Close()
	return first(err, r.rows.Err())
}

// Begin starts a transaction.
func (p *Pool) Begin(ctx context.Context) (pgx.Tx, error) { return p.BeginTx(ctx, pgx.TxOptions{}) }

// BeginTx starts a transaction confined to the company its context names.
func (p *Pool) BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error) {
	s := scopeOf(ctx)
	if !s.said() {
		return nil, refuse("-- name: begin ")
	}
	if !s.every {
		// With the BEGIN, for no round trip more. A UUID in its own format
		// needs no quoting.
		opts.BeginQuery = fmt.Sprintf("%s; SET LOCAL ROLE %s; SET LOCAL kiflet.company = '%s'",
			begin(opts), companyRole, s.company)
	}
	t, err := p.beginning(ctx, opts).BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &confinedTx{Tx: t, home: s, scope: s}, nil
}

// begin is the statement pgx makes of the options.
func begin(o pgx.TxOptions) string {
	q := "BEGIN"
	if o.IsoLevel != "" {
		q += " ISOLATION LEVEL " + string(o.IsoLevel)
	}
	if o.AccessMode != "" {
		q += " " + string(o.AccessMode)
	}
	if o.DeferrableMode != "" {
		q += " " + string(o.DeferrableMode)
	}
	return q
}

// confinedTx is a transaction confined to a scope. A statement whose context
// names another scope than the one it is in runs in that one: a company's
// work that must look past it, as for whether a phone number is anyone's yet,
// says so for that query alone.
type confinedTx struct {
	pgx.Tx
	// home is the scope it began in, which a context that names none has.
	home, scope scope
}

func (t *confinedTx) enter(ctx context.Context) error {
	s := scopeOf(ctx)
	if !s.said() {
		s = t.home
	}
	if s == t.scope {
		return nil
	}
	if _, err := t.Tx.Exec(ctx, enter, s.args()...); err != nil {
		return err
	}
	t.scope = s
	return nil
}

func (t *confinedTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if err := t.enter(ctx); err != nil {
		return pgconn.CommandTag{}, err
	}
	return t.Tx.Exec(ctx, sql, args...)
}

func (t *confinedTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if err := t.enter(ctx); err != nil {
		return nil, err
	}
	return t.Tx.Query(ctx, sql, args...)
}

func (t *confinedTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if err := t.enter(ctx); err != nil {
		return sentRow{err: err}
	}
	return t.Tx.QueryRow(ctx, sql, args...)
}

// CopyFrom is for work for every company: Postgres refuses COPY to a role that
// row-level security holds back.
func (t *confinedTx) CopyFrom(
	ctx context.Context, table pgx.Identifier, columns []string, rows pgx.CopyFromSource,
) (int64, error) {
	if err := t.enter(ctx); err != nil {
		return 0, err
	}
	return t.Tx.CopyFrom(ctx, table, columns, rows)
}

func (t *confinedTx) SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults {
	_ = t.enter(ctx) //nolint:errcheck // a failure has ended the transaction, and the batch says so
	return t.Tx.SendBatch(ctx, b)
}

// Begin is refused: a savepoint takes the role and the company back with it,
// or leaves its own behind, and this one wouldn't know.
func (t *confinedTx) Begin(context.Context) (pgx.Tx, error) {
	return nil, errors.New("a transaction within a company's transaction")
}

// Stat is how the pool's connections are used.
func (p *Pool) Stat() *pgxpool.Stat { return p.pool.Stat() }

// Ping tells whether the database answers.
func (p *Pool) Ping(ctx context.Context) error { return p.pool.Ping(ctx) }
