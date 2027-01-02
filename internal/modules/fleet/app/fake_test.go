package app

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/fleet/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
)

var (
	now     = time.Date(2026, 12, 29, 9, 30, 0, 0, time.UTC)
	errLost = errors.New("the connection was lost")
)

const number = "0911234567" // as it is kept

// played plays Postgres, with one driver and one vehicle in it, and the modules
// that the use cases about drivers call.
type played struct {
	pgx.Tx
	// driver is the only one, who has an account; without an ID, there is none.
	account identity.Account
	driver  store.ListDriversRow
	vehicle store.Vehicle
	company tenancy.Company
	// loads are how many the driver has now.
	loads int64
	// full is why the plan has no place, or nil.
	full error
	// fails are the errors of what is asked of anyone, by its name.
	fails map[string]error

	ran       []string // all that was asked, in order
	args      map[string][]any
	saved     identity.Contact
	opened    identity.NewAccount
	active    *bool
	audited   []audit.Entry
	texted    []notify.Text
	committed bool
}

// someone is an active driver, with a vehicle and a licence that runs out in a
// week.
func someone() *played {
	company, id := uuid.New(), uuid.New()
	v := store.Vehicle{ID: uuid.New(), TenantID: company, PlateNumber: "3-A1 AA", IsActive: true}
	licence := time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC)
	return &played{
		account: identity.Account{
			Contact: identity.Contact{Name: "Abebe", Phone: new(number)}, ID: id, TenantID: company, Version: 3,
			Role: identity.RoleDriver, Active: true,
		},
		driver: store.ListDriversRow{
			ID: id, FullName: "Abebe", Phone: new(number), IsActive: true, LicenceExpiresOn: &licence,
			VehicleID: &v.ID, VehiclePlate: &v.PlateNumber,
		},
		vehicle: v,
		company: tenancy.Company{ID: company, Active: true, Settings: tenancy.Settings{Name: "Abay Freight"}},
	}
}

func (p *played) drivers() *Drivers {
	return NewDrivers(DriversDeps{
		DB: p, Accounts: p, Access: p, Details: p, People: p, Companies: p, Places: p, Work: p, Trail: p, Phones: p, Alerts: p,
		Texts: p, Audit: p, Site: "https://kiflet.example", Today: func() time.Time { return now },
	})
}

func (p *played) papers() *Papers {
	return NewPapers(PapersDeps{
		DB: p, Audit: p, Alerts: p, People: p, Companies: p, Texts: p, Today: func() time.Time { return now },
	})
}

// office is who manages the company's fleet.
func (p *played) office() identity.Actor {
	return identity.Actor{UserID: uuid.New(), TenantID: p.company.ID, Name: "Almaz", Role: "admin"}
}

// asked notes that something was asked for, and is the error it ends in.
func (p *played) asked(what string) error {
	p.ran = append(p.ran, what)
	return p.fails[what]
}

func (p *played) has(tenantID, id uuid.UUID) bool {
	return p.account.ID != uuid.Nil && tenantID == p.company.ID && id == p.account.ID
}

func (p *played) InTx(ctx context.Context, fn func(ctx context.Context, tx *database.Tx) error) error {
	return database.Run(ctx, p, fn)
}

func (p *played) Commit(context.Context) error   { p.committed = true; return nil }
func (p *played) Rollback(context.Context) error { return nil }

// query notes a query by its name, and with what it was asked.
func (p *played) query(sql string, args []any) (name string, err error) {
	name, _, _ = strings.Cut(strings.TrimPrefix(sql, "-- name: "), " ")
	if p.args == nil {
		p.args = map[string][]any{}
	}
	p.args[name] = args
	return name, p.asked(name)
}

func (p *played) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	_, err := p.query(sql, args)
	return pgconn.NewCommandTag("UPDATE 1"), err
}

func (p *played) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	name, err := p.query(sql, args)
	switch {
	case err != nil:
		return row{err: err}
	case name != "GetVehicleByID":
		return row{err: errors.New("no such query: " + name)}
	case !slices.Contains(args, any(p.vehicle.ID)) || !slices.Contains(args, any(p.vehicle.TenantID)):
		return row{err: pgx.ErrNoRows}
	}
	return row{of: p.vehicle}
}

func (p *played) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	name, err := p.query(sql, args)
	if err != nil {
		return nil, err
	}
	out := &rows{}
	switch name {
	case "ListDrivers":
		if p.driver.ID != uuid.Nil {
			out.of = []any{p.driver}
		}
	case "ListDriverNames":
		out.of = []any{store.ListDriverNamesRow{ID: p.driver.ID, FullName: p.driver.FullName, IsActive: p.driver.IsActive}}
	case "ListActiveVehiclesByTenant":
		out.of = []any{p.vehicle}
	case "ListVehiclesWithDrivers":
		out.of = []any{store.ListVehiclesWithDriversRow{Vehicle: p.vehicle, DriverNames: "Abebe"}}
	}
	return out, nil
}

// rows are rows of structs.
type rows struct {
	pgx.Rows
	of []any
	at int
}

func (r *rows) Next() bool           { r.at++; return r.at <= len(r.of) }
func (r *rows) Scan(to ...any) error { return row{of: r.of[r.at-1]}.Scan(to...) }
func (r *rows) Close()               {}
func (r *rows) Err() error           { return nil }

// row is one row: a struct's fields in order.
type row struct {
	of  any
	err error
}

func (r row) Scan(to ...any) error {
	if r.err != nil {
		return r.err
	}
	columns := columnsOf(r.of)
	for i, dest := range to {
		reflect.ValueOf(dest).Elem().Set(columns[i])
	}
	return nil
}

// columnsOf are a struct's fields, and those of a vehicle within it.
func columnsOf(row any) []reflect.Value {
	var columns []reflect.Value
	for _, v := range reflect.ValueOf(row).Fields() {
		if vehicle, ok := v.Interface().(store.Vehicle); ok {
			columns = append(columns, columnsOf(vehicle)...)
			continue
		}
		columns = append(columns, v)
	}
	return columns
}

// The identity module.

func (p *played) Open(_ context.Context, _ *database.Tx, n identity.NewAccount) (identity.Added, error) {
	p.opened = n
	return identity.Added{
		Account:   identity.Account{Contact: n.Contact, ID: p.account.ID, TenantID: n.TenantID, Role: n.Role, Active: true},
		Temporary: identity.Temporary{Value: "2580"},
	}, p.asked("Open")
}

func (p *played) Hold(_ context.Context, _ *database.Tx, company, id uuid.UUID) (identity.Account, error) {
	if err := p.asked("Hold"); err != nil {
		return identity.Account{}, err
	}
	if !p.has(company, id) {
		return identity.Account{}, identity.ErrNoUser
	}
	return p.account, nil
}

func (p *played) Save(
	_ context.Context, _ *database.Tx, was identity.Account, c identity.Contact,
) (identity.Account, error) {
	p.saved = c
	was.Contact = c
	return was, p.asked("Save")
}

func (p *played) SetActive(_ context.Context, _ *database.Tx, _, _ uuid.UUID, active bool) error {
	p.active = &active
	return p.asked("SetActive")
}

func (p *played) GiveTemporary(context.Context, identity.Actor, uuid.UUID) (identity.Temporary, error) {
	return identity.Temporary{Value: "1470", Texted: true}, p.asked("GiveTemporary")
}

func (p *played) AnonymisePerson(context.Context, identity.Actor, uuid.UUID) error {
	return p.asked("AnonymisePerson")
}

func (p *played) Account(_ context.Context, _ database.Conn, tenantID, id uuid.UUID) (identity.Account, error) {
	if err := p.asked("Account"); err != nil {
		return identity.Account{}, err
	}
	if !p.has(tenantID, id) {
		return identity.Account{}, identity.ErrNoUser
	}
	return p.account, nil
}

// The tenancy module, and billing.

func (p *played) Get(context.Context, database.Conn, uuid.UUID) (tenancy.Company, error) {
	return p.company, p.asked("Company")
}

func (p *played) DriverPlaces(context.Context, database.Conn, uuid.UUID) (fleet.Places, error) {
	return fleet.Places{Used: 1, Allowed: 10, Plan: "Starter"}, p.asked("DriverPlaces")
}

func (p *played) RequirePlace(context.Context, *database.Tx, uuid.UUID) error {
	return errors.Join(p.asked("RequirePlace"), p.full)
}

// Shipments and tracking.

func (p *played) DriverLoads(_ context.Context, _, _ uuid.UUID, limit int32) ([]fleet.Load, error) {
	return make([]fleet.Load, min(limit, 1)), p.asked("DriverLoads")
}

func (p *played) DriverRecord(_ context.Context, _, _ uuid.UUID, since time.Time) (fleet.DriverRecord, error) {
	if !since.Equal(now.AddDate(0, 0, -30)) {
		return fleet.DriverRecord{}, errors.New("not the last 30 days")
	}
	return fleet.DriverRecord{Active: p.loads}, p.asked("DriverRecord")
}

func (p *played) CountDriverLoads(context.Context, database.Conn, uuid.UUID, uuid.UUID) (int64, error) {
	return p.loads, p.asked("CountDriverLoads")
}

func (p *played) LastPosition(context.Context, uuid.UUID, uuid.UUID) (*fleet.Position, error) {
	return &fleet.Position{Lat: 9}, p.asked("LastPosition")
}

// The driversync module.

func (p *played) List(context.Context, uuid.UUID, uuid.UUID) ([]driversync.Device, error) {
	return make([]driversync.Device, 1), p.asked("Phones")
}

func (p *played) ListDiagnostics(context.Context, uuid.UUID, uuid.UUID) ([]driversync.Diagnostics, error) {
	return make([]driversync.Diagnostics, 1), p.asked("Reports")
}

func (p *played) Diagnostics(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (json.RawMessage, error) {
	return json.RawMessage(`{}`), p.asked("Report")
}

// Alerts, the notify module's texts and the audit log.

func (p *played) PaperDue(context.Context, *database.Tx, fleet.PaperReminder) error {
	return p.asked("PaperDue")
}

func (p *played) PaperRenewed(_ context.Context, _ database.Conn, _ uuid.UUID, d domain.Paper, _ uuid.UUID) error {
	return p.asked("PaperRenewed " + string(d))
}

func (p *played) Queue(_ context.Context, _ *database.Tx, m notify.Text) {
	p.texted = append(p.texted, m)
}

func (p *played) Write(_ context.Context, _ database.Conn, e audit.Entry) {
	p.audited = append(p.audited, e)
}
