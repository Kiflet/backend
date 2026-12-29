package app

import (
	"context"
	"fmt"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/fleet/store"
	"github.com/kiflet/backend/internal/modules/identity"
)

// Create registers a vehicle, in service.
func (v *Vehicles) Create(ctx context.Context, by identity.Actor, d domain.Details) (fleet.Vehicle, error) {
	if !by.CanManageFleet() {
		return fleet.Vehicle{}, identity.ErrNotAllowed
	}
	vehicle, err := d.Check()
	if err != nil {
		return fleet.Vehicle{}, err
	}
	if err := v.standing.RequireWritable(ctx, v.db, by.TenantID); err != nil {
		return fleet.Vehicle{}, err
	}
	row, err := store.New(v.db).CreateVehicle(ctx, store.CreateVehicleParams{
		TenantID:           by.TenantID,
		PlateNumber:        vehicle.Plate,
		VehicleType:        recorded(string(vehicle.Type)),
		CapacityKg:         recorded(vehicle.CapacityKg),
		InsuranceExpiresOn: vehicle.InsuredUntil,
		InspectionDueOn:    vehicle.InspectionDue,
	})
	if err != nil {
		return fleet.Vehicle{}, fmt.Errorf("register a vehicle: %w", plateTaken(err))
	}
	v.audit.Write(ctx, v.db, audit.Entry{
		Action: "vehicle_created", EntityType: "vehicle", EntityID: row.ID,
		NewValue: map[string]string{"plate": row.PlateNumber},
	}.By(by))
	return vehicleOf(row), nil
}
