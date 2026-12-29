package app

import (
	"context"
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
)

// now is already tomorrow where the companies are.
var (
	now     = time.Date(2026, 12, 29, 22, 30, 0, 0, time.UTC)
	zone    = time.FixedZone("EAT", 3*60*60)
	errLost = errors.New("the connection was lost")
	unpaid  = apperror.Forbidden("Your subscription has lapsed.")
)

// played plays Postgres, with one load, one driver and one vehicle in it, and the
// modules that the use cases call.
type played struct {
	pgx.Tx
	events.Bus
	load    store.Shipment
	driver  fleet.Driver
	vehicle fleet.Vehicle
	company tenancy.Company
	// loads are how many the driver has now, and aboard is what is in the vehicle.
	loads  int64
	aboard store.GetVehicleLoadRow
	// hours are how long the company's last trips took.
	hours []float64
	// sent is what the history has of a move that the driver's app sent before, if
	// it did, and refused whether the move was.
	sent, refused bool
	// texted says that the load was last changed by the driver's own texts, and
	// told is the one that told of the move being made, if one did.
	texted bool
	told   *store.ShipmentEvent
	// standing is why the company may not take on work, or nil.
	standing error
	// fails are the errors of what is asked of anyone, by its name.
	fails map[string]error

	looked    int              // at the clock, which moves on each time
	ran       []string         // all that was asked, in order
	gave      map[string][]any // what each query was last given
	happened  []shipments.Change
	audited   []audit.Entry
	committed bool
}

// waiting is a load without a driver, in a company with one who can take it.
func waiting() *played {
	company, truck := uuid.New(), uuid.New()
	licence := time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC)
	vehicle := fleet.Vehicle{ID: truck}
	vehicle.Plate, vehicle.CapacityKg, vehicle.InService = "3-A1 AA", 10_000, true
	return &played{
		load: store.Shipment{
			ID: uuid.New(), TenantID: company, TrackingNumber: "ET-20261201-AAAAAAAAAA", Version: 3,
			Status: domain.StatusPending, Priority: domain.PriorityNormal,
			OriginCity: new("Addis Ababa"), OriginAddress: "Kality, gate 3", OriginLat: new(8.9806), OriginLng: new(38.7578),
			DestinationCity: new("Adama"), DestinationAddress: "Industrial zone",
			DestinationLat: new(8.54), DestinationLng: new(39.27),
			CustomerName: "Abyssinia Traders", CustomerPhone: "0911223344",
			CargoDescription: new("Cement"), CargoWeight: new(4000.0), CargoValueSantim: 125_050,
			EstimatedDelivery: new(now.Add(30 * time.Hour)),
		},
		driver:  fleet.Driver{ID: uuid.New(), Name: "Abebe", Active: true, LicenceUntil: &licence, VehicleID: &truck},
		vehicle: vehicle,
		company: tenancy.Company{ID: company, Active: true, Settings: tenancy.Settings{MaxActivePerDriver: 2}},
	}
}

// given is a load that its driver has, and carries when status says so.
func given(status string) *played {
	p := waiting()
	p.load.Status, p.load.DriverID, p.load.VehicleID, p.loads = status, &p.driver.ID, &p.vehicle.ID, 1
	return p
}

func (p *played) dispatch() *Dispatch {
	return NewDispatch(DispatchDeps{
		DB: p, Loads: New(p), Companies: p, Standing: p, Fleet: p, Audit: p,
		Now: p.clock, Zone: zone,
	})
}

func (p *played) clock() time.Time {
	p.looked++
	return now.Add(time.Duration(p.looked-1) * time.Microsecond)
}

// office is who gives the company's loads to its drivers.
func (p *played) office() identity.Actor {
	return identity.Actor{UserID: uuid.New(), TenantID: p.company.ID, Name: "Almaz", Role: "admin", Source: "web"}
}

// crew is the driver, with their usual vehicle.
func (p *played) crew() Crew { return Crew{DriverID: p.driver.ID.String()} }

// types are the changes that were recorded, by their kind.
func (p *played) types() []string {
	var out []string
	for _, c := range p.happened {
		out = append(out, c.Type)
	}
	return out
}

// asked notes that something was asked for, and is the error it ends in.
func (p *played) asked(what string) error {
	p.ran = append(p.ran, what)
	return p.fails[what]
}

// Postgres.

func (p *played) InTx(ctx context.Context, fn func(ctx context.Context, tx *database.Tx) error) error {
	return database.Run(ctx, p, fn)
}

func (p *played) Commit(context.Context) error   { p.committed = true; return nil }
func (p *played) Rollback(context.Context) error { return nil }

func (p *played) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	write(&p.load, sql, args)
	return pgconn.CommandTag{}, p.asked(queryName(sql))
}

func queryName(sql string) string {
	name, _, _ := strings.Cut(strings.TrimPrefix(sql, "-- name: "), " ")
	return name
}

func (p *played) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	name := queryName(sql)
	if p.gave == nil {
		p.gave = map[string][]any{}
	}
	p.gave[name] = args
	if err := p.asked(name); err != nil {
		return row{err: err}
	}
	switch name {
	case "CountActiveShipmentsByDriver":
		return row{of: struct{ N int64 }{p.loads}}
	case "GetVehicleLoad":
		return row{of: p.aboard}
	case "CreateShipmentEvent":
		if p.sent {
			return row{err: pgx.ErrNoRows}
		}
		return row{of: store.ShipmentEvent{ID: uuid.New()}}
	case "WasClientEventRefused":
		if !p.sent {
			return row{err: pgx.ErrNoRows}
		}
		return row{of: struct{ Refused bool }{p.refused}}
	case "OnlyTextedSince":
		return row{of: struct{ Only bool }{p.texted}}
	case "GetTextOfMove":
		if p.told == nil {
			return row{err: pgx.ErrNoRows}
		}
		return row{of: *p.told}
	case "CreateShipment":
		p.load = store.Shipment{ID: uuid.New(), Version: 1}
	default:
		if !slices.Contains(args, any(p.company.ID)) ||
			!slices.Contains(args, any(p.load.ID)) && !slices.Contains(args, any(p.load.TrackingNumber)) {
			return row{err: pgx.ErrNoRows}
		}
	}
	if !strings.HasPrefix(name, "Get") {
		write(&p.load, sql, args)
		p.load.Version++
	}
	return row{of: p.load}
}

var (
	inserted = regexp.MustCompile(`(?s)INSERT INTO \w+ \((.*?)\) VALUES \((.*)\) RETURNING`)
	set      = regexp.MustCompile(`(?m)(?:SET|^   |,) (\w+) = \$(\d+)\b`)
)

// write sets the columns of a load that a statement writes to what it was given
// for them.
func write(to *store.Shipment, sql string, args []any) {
	put := func(column, n string) {
		at, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(n), "$"))
		if err != nil {
			return // NOW()
		}
		v := reflect.ValueOf(to).Elem()
		for i := range v.NumField() {
			if v.Type().Field(i).Tag.Get("db") == strings.TrimSpace(column) {
				v.Field(i).Set(reflect.ValueOf(args[at-1]))
			}
		}
	}
	if m := inserted.FindStringSubmatch(sql); m != nil {
		values := strings.Split(m[2], ",")
		for i, column := range strings.Split(m[1], ",") {
			put(column, values[i])
		}
	}
	for _, m := range set.FindAllStringSubmatch(sql, -1) {
		put(m[1], m[2])
	}
}

func (p *played) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	return &hours{of: p.hours}, p.asked(queryName(sql))
}

// hours are rows of one number.
type hours struct {
	pgx.Rows
	of []float64
	at int
}

func (r *hours) Next() bool { r.at++; return r.at <= len(r.of) }
func (r *hours) Scan(to ...any) error {
	reflect.ValueOf(to[0]).Elem().SetFloat(r.of[r.at-1])
	return nil
}
func (r *hours) Close()     {}
func (r *hours) Err() error { return nil }

// row is one row: a struct's fields in order.
type row struct {
	of  any
	err error
}

func (r row) Scan(to ...any) error {
	if r.err != nil {
		return r.err
	}
	v := reflect.ValueOf(r.of)
	for i, dest := range to {
		reflect.ValueOf(dest).Elem().Set(v.Field(i))
	}
	return nil
}

// The bus: what is recorded in a load's history is published on it.

func (p *played) Publish(_ context.Context, _ *database.Tx, e events.Event) error {
	changed, ok := e.Payload.(shipments.Changed)
	if !ok || e.Type != "shipment."+changed.Type || e.TenantID != p.company.ID {
		return errors.New("not a change to the company's load")
	}
	p.happened = append(p.happened, changed.Change)
	return p.asked("Publish")
}

// The other modules.

func (p *played) Get(_ context.Context, _ database.Conn, id uuid.UUID) (tenancy.Company, error) {
	if id != p.company.ID {
		return tenancy.Company{}, errors.New("no such company")
	}
	return p.company, p.asked("Company")
}

func (p *played) RequireWritable(context.Context, database.Conn, uuid.UUID) error {
	return errors.Join(p.asked("RequireWritable"), p.standing)
}

func (p *played) Vehicle(_ context.Context, _ database.Conn, company, id uuid.UUID) (fleet.Vehicle, error) {
	if err := p.asked("Vehicle"); err != nil {
		return fleet.Vehicle{}, err
	}
	if company != p.company.ID || id != p.vehicle.ID {
		return fleet.Vehicle{}, fleet.ErrNoVehicle
	}
	return p.vehicle, nil
}

func (p *played) InService(context.Context, database.Conn, uuid.UUID) ([]fleet.Vehicle, error) {
	return []fleet.Vehicle{p.vehicle}, p.asked("InService")
}

func (p *played) HoldDriver(_ context.Context, _ *database.Tx, company, id uuid.UUID) (fleet.Driver, error) {
	if err := p.asked("HoldDriver"); err != nil {
		return fleet.Driver{}, err
	}
	if company != p.company.ID || id != p.driver.ID {
		return fleet.Driver{}, fleet.ErrNoDriver
	}
	return p.driver, nil
}

func (p *played) DriversToAssign(context.Context, database.Conn, uuid.UUID) ([]fleet.DriverToAssign, error) {
	return []fleet.DriverToAssign{{Driver: p.driver, Loads: p.loads}}, p.asked("DriversToAssign")
}

func (p *played) Write(_ context.Context, _ database.Conn, e audit.Entry) {
	p.audited = append(p.audited, e)
}
