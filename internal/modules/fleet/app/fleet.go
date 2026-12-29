// Package app is the fleet module's use cases, on Postgres. Vehicles and
// Papers are what the office does, each use case in a file of its own. Fleet
// is what the rest of the app reads of a fleet and writes of a driver.
package app

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/fleet/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// auditLog records who did what (audit.Log).
type auditLog interface {
	Write(ctx context.Context, conn database.Conn, e audit.Entry)
}

// alerts are the office's alerts about papers.
type alerts interface {
	// PaperDue tells the office of a paper that runs out, in place of what it
	// was told of the paper before.
	PaperDue(ctx context.Context, tx *database.Tx, r fleet.PaperReminder) error
	// PaperRenewed takes back what the office was told of a paper. subject is
	// the vehicle, or the driver whose licence it is.
	PaperRenewed(ctx context.Context, conn database.Conn, tenantID uuid.UUID, p domain.Paper, subject uuid.UUID) error
}

// vehicleOf is a stored vehicle as the rest of the app knows it.
func vehicleOf(v store.Vehicle) fleet.Vehicle {
	return fleet.Vehicle{ID: v.ID, Version: v.Version, Vehicle: domain.Vehicle{
		Plate:         v.PlateNumber,
		Type:          domain.VehicleType(valueOf(v.VehicleType)),
		CapacityKg:    valueOf(v.CapacityKg),
		InService:     v.IsActive,
		InsuredUntil:  v.InsuranceExpiresOn,
		InspectionDue: v.InspectionDueOn,
	}}
}

// valueOf is what p points to, or the zero value.
func valueOf[T any](p *T) T {
	if p == nil {
		return *new(T)
	}
	return *p
}

// recorded is a value as it is stored: the zero value isn't recorded.
func recorded[T comparable](v T) *T {
	if v == *new(T) {
		return nil
	}
	return &v
}
