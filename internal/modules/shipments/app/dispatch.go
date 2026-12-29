package app

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
)

// standing says whether a company may take on work, which one that hasn't paid
// may not (billing's).
type standing interface {
	RequireWritable(ctx context.Context, conn database.Conn, tenantID uuid.UUID) error
}

// vehiclesAndDrivers are the ones that loads are given to (fleet/app.Fleet).
type vehiclesAndDrivers interface {
	Vehicle(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (fleet.Vehicle, error)
	InService(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]fleet.Vehicle, error)
	// HoldDriver holds the driver until tx ends, so that the loads given to
	// them at once are counted one after the other.
	HoldDriver(ctx context.Context, tx *database.Tx, tenantID, driverID uuid.UUID) (fleet.Driver, error)
	DriversToAssign(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]fleet.DriverToAssign, error)
}

// auditLog records who did what (audit.Log).
type auditLog interface {
	Write(ctx context.Context, conn database.Conn, e audit.Entry)
}

// Dispatch is what the office does with its loads: booking them, changing what
// was booked, and giving them to drivers (FR-007, FR-013).
type Dispatch struct {
	changes
	standing standing
	fleet    vehiclesAndDrivers
	audit    auditLog
}

// DispatchDeps are what Dispatch needs of the rest of the app.
type DispatchDeps struct {
	DB        db
	Loads     Service
	Companies companies
	Standing  standing
	Fleet     vehiclesAndDrivers
	Audit     auditLog
	Now       func() time.Time
	// Zone is where the companies are.
	Zone *time.Location
}

// NewDispatch makes it.
func NewDispatch(d DispatchDeps) *Dispatch {
	return &Dispatch{
		changes:  changes{db: d.DB, loads: d.Loads, companies: d.Companies, now: d.Now, zone: d.Zone},
		standing: d.Standing, fleet: d.Fleet, audit: d.Audit,
	}
}

// Load is one of a company's loads.
func (d *Dispatch) Load(ctx context.Context, tenantID, id uuid.UUID) (shipments.Shipment, error) {
	return d.loads.Get(ctx, d.db, tenantID, id)
}

// Find is the load that a path of the API names, by its ID or its tracking
// number.
func (d *Dispatch) Find(ctx context.Context, tenantID uuid.UUID, ref string) (shipments.Shipment, error) {
	if id, err := uuid.Parse(ref); err == nil {
		return d.Load(ctx, tenantID, id)
	}
	return d.loads.ByNumber(ctx, d.db, tenantID, strings.ToUpper(strings.TrimSpace(ref)))
}

// dispatching is a change that the office makes with Dispatch.
type dispatching struct {
	change
	standing standing
	fleet    vehiclesAndDrivers
	audit    auditLog
}

// dispatch runs do in a transaction.
func (d *Dispatch) dispatch(
	ctx context.Context, by identity.Actor, do func(context.Context, dispatching) error,
) error {
	return d.inTx(ctx, by, func(ctx context.Context, c change) error {
		return do(ctx, dispatching{change: c, standing: d.standing, fleet: d.fleet, audit: d.audit})
	})
}

// requireWritable refuses new work to a company that hasn't paid.
func (c dispatching) requireWritable(ctx context.Context) error {
	return c.standing.RequireWritable(ctx, c.tx, c.company.ID)
}
