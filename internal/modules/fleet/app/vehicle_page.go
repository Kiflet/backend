package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/store"
)

// recentLoads is how many of its loads a vehicle's page lists.
const recentLoads = 20

// VehiclePage is a vehicle's page.
type VehiclePage struct {
	fleet.Vehicle
	// Drivers are those whose usual vehicle it is, active first.
	Drivers []VehicleDriver
	// Loads are the latest it carried, newest first.
	Loads []fleet.Load
}

// VehicleDriver is a driver whose usual vehicle it is.
type VehicleDriver struct {
	ID     uuid.UUID
	Name   string
	Active bool
}

// Page is a vehicle's page, or fleet.ErrNoVehicle.
func (v *Vehicles) Page(ctx context.Context, tenantID, id uuid.UUID) (VehiclePage, error) {
	vehicle, err := v.fleet.Vehicle(ctx, v.db, tenantID, id)
	if err != nil {
		return VehiclePage{}, err
	}
	page := VehiclePage{Vehicle: vehicle}
	if page.Loads, err = v.loads.RecentLoads(ctx, tenantID, id, recentLoads); err != nil {
		return VehiclePage{}, fmt.Errorf("a vehicle's loads: %w", err)
	}
	drivers, err := store.New(v.db).ListVehicleDrivers(ctx, store.ListVehicleDriversParams{
		TenantID: tenantID, VehicleID: &id,
	})
	if err != nil {
		return VehiclePage{}, fmt.Errorf("a vehicle's drivers: %w", err)
	}
	page.Drivers = make([]VehicleDriver, len(drivers))
	for i, d := range drivers {
		page.Drivers[i] = VehicleDriver{ID: d.ID, Name: d.FullName, Active: d.IsActive}
	}
	return page, nil
}
