package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/versions"
)

// db is database.Pool, as the use cases use it.
type db interface {
	database.Conn
	InTx(ctx context.Context, fn func(ctx context.Context, tx *database.Tx) error) error
}

// companies are the companies' settings (tenancy/app.Companies).
type companies interface {
	Get(ctx context.Context, conn database.Conn, id uuid.UUID) (tenancy.Company, error)
}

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
	db        db
	loads     Service
	companies companies
	standing  standing
	fleet     vehiclesAndDrivers
	audit     auditLog
	now       func() time.Time
	zone      *time.Location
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
		db: d.DB, loads: d.Loads, companies: d.Companies, standing: d.Standing, fleet: d.Fleet, audit: d.Audit,
		now: d.Now, zone: d.Zone,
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

// change is a change to a company's loads as it is being made.
type change struct {
	*Dispatch
	tx  *database.Tx
	by  identity.Actor
	now time.Time
	// company is read once, for all that the change does: every event of it
	// carries the company to its subscribers (docs/audit-2026-11-19.md, D9).
	company tenancy.Company
}

// inChange runs do in a transaction.
func (d *Dispatch) inChange(ctx context.Context, by identity.Actor, do func(context.Context, change) error) error {
	return d.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		company, err := d.companies.Get(ctx, tx, by.TenantID)
		if err != nil {
			return fmt.Errorf("the company whose loads change: %w", err)
		}
		return do(ctx, change{Dispatch: d, tx: tx, by: by, now: d.now(), company: company})
	})
}

// requireWritable refuses new work to a company that hasn't paid.
func (c change) requireWritable(ctx context.Context) error {
	return c.standing.RequireWritable(ctx, c.tx, c.company.ID)
}

// hold is a load about to be changed, held until the transaction ends. It is
// refused at another version than those expected.
func (c change) hold(ctx context.Context, id uuid.UUID, expected versions.Expected) (shipments.Shipment, error) {
	sh, err := c.loads.GetForUpdate(ctx, c.tx, c.company.ID, id)
	if err != nil {
		return shipments.Shipment{}, err
	}
	return sh, expected.Check(sh.Version)
}

// record keeps what happened in the load's history, and tells the rest of the
// app. sh is the load as it is after it. Each thing that a change does has a time
// of its own, which the history is in the order of.
func (c change) record(ctx context.Context, sh shipments.Shipment, happened shipments.Change) error {
	happened.Company, happened.OccurredAt = c.company, c.Dispatch.now()
	if _, err := c.loads.Record(ctx, c.tx, c.by, sh, happened); err != nil {
		return fmt.Errorf("record that a load was %s: %w", happened.Type, err)
	}
	return nil
}
