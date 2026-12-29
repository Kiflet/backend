package app

import (
	"context"
	"reflect"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/tenancy/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// What the queries do is tested on Postgres (tests/integration). Here is what
// a use case does with a company, and when it does nothing.

// played plays Postgres, with one company in it.
type played struct {
	pgx.Tx
	company store.Tenant
	// taken is how many of the next addresses are somebody else's.
	taken int
	// fails are the errors of queries, by their name.
	fails map[string]error
	// lost is what goes wrong while the rows of a list are read.
	lost lostRows

	ran       []string
	addresses []string
	committed bool
}

func (p *played) InTx(ctx context.Context, fn func(ctx context.Context, tx *database.Tx) error) error {
	return database.Run(ctx, p, fn)
}

func (p *played) Commit(context.Context) error   { p.committed = true; return nil }
func (p *played) Rollback(context.Context) error { return nil }

func (p *played) run(sql string) (name string, err error) {
	name, _, _ = strings.Cut(strings.TrimPrefix(sql, "-- name: "), " ")
	p.ran = append(p.ran, name)
	return name, p.fails[name]
}

func (p *played) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	name, err := p.run(sql)
	if name == "SetTenantActive" && err == nil {
		p.company.IsActive, _ = args[1].(bool)
	}
	return pgconn.CommandTag{}, err
}

func (p *played) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	if _, err := p.run(sql); err != nil {
		return nil, err
	}
	return &p.lost, nil
}

// lostRows are rows whose connection breaks: at the first row, or after it
// said that there are no more.
type lostRows struct {
	pgx.Rows
	scan, end error
}

func (r *lostRows) Next() bool        { return r.scan != nil }
func (r *lostRows) Scan(...any) error { return r.scan }
func (r *lostRows) Err() error        { return r.end }
func (r *lostRows) Close()            {}

func (p *played) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	name, err := p.run(sql)
	if err != nil {
		return row{err: err}
	}
	switch name {
	case "CreateTenant":
		address, _ := args[1].(string)
		p.addresses = append(p.addresses, address)
		if p.taken > 0 {
			p.taken--
			return row{err: pgx.ErrNoRows}
		}
		p.company = store.Tenant{ID: uuid.New(), Slug: address, IsActive: true}
		p.company.Name, _ = args[0].(string)
	case "UpdateTenantSettings":
		p.company.Name, _ = args[1].(string)
		p.company.CustomerLanguage, _ = args[15].(string)
		p.company.Version++
	default:
		if args[0] != p.company.ID {
			return row{err: pgx.ErrNoRows}
		}
	}
	return row{company: p.company}
}

// row is a company as a query reads it: its columns in order.
type row struct {
	company store.Tenant
	err     error
}

func (r row) Scan(to ...any) error {
	if r.err != nil {
		return r.err
	}
	columns := reflect.ValueOf(r.company)
	for i, dest := range to {
		reflect.ValueOf(dest).Elem().Set(columns.Field(i))
	}
	return nil
}

// recorded is the audit log.
type recorded []audit.Entry

func (r *recorded) Write(_ context.Context, _ database.Conn, e audit.Entry) { *r = append(*r, e) }
