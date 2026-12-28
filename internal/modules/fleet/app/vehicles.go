package app

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// standing says whether a company may add to its account, which one that
// hasn't paid may not (billing's).
type standing interface {
	RequireWritable(ctx context.Context, conn database.Conn, tenantID uuid.UUID) error
}

// loads are the loads that vehicles have carried (shipments').
type loads interface {
	RecentLoads(ctx context.Context, tenantID, vehicleID uuid.UUID, limit int32) ([]fleet.Load, error)
}

// Vehicles is what the office does with its vehicles (FR-005).
type Vehicles struct {
	db       *database.Pool
	fleet    Fleet
	audit    auditLog
	alerts   alerts
	standing standing
	loads    loads
	today    func() time.Time
}

// VehiclesDeps are what Vehicles needs of the rest of the app.
type VehiclesDeps struct {
	DB       *database.Pool
	Audit    auditLog
	Alerts   alerts
	Standing standing
	Loads    loads
	// Today is the time where the companies are.
	Today func() time.Time
}

// NewVehicles makes it.
func NewVehicles(d VehiclesDeps) *Vehicles {
	return &Vehicles{
		db: d.DB, audit: d.Audit, alerts: d.Alerts, standing: d.Standing, loads: d.Loads, today: d.Today,
	}
}

// uniqueViolation is Postgres's code for a second row of what there may be
// only one of.
const uniqueViolation = "23505"

// plateTaken words the refusal of a plate that the company already has.
func plateTaken(err error) error {
	if pg, ok := errors.AsType[*pgconn.PgError](err); ok && pg.Code == uniqueViolation {
		return apperror.Invalid("plate", "A vehicle with this plate is already registered.")
	}
	return err
}
