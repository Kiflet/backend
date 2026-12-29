package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// Crew is who is to carry a load, and in what, as whoever asked names them.
type Crew struct {
	// DriverID is empty for no one yet.
	DriverID string
	// VehicleID is empty for the driver's usual vehicle.
	VehicleID string
}

// load is what matters of a load for who can carry it.
type load struct {
	// id is empty for one that isn't booked yet.
	id       uuid.UUID
	weightKg float64
	// driver has the load already, if anyone does.
	driver uuid.UUID
}

// choose is the driver and the vehicle that a load is given to. The vehicle is
// nil when it goes without one recorded.
func (c dispatching) choose(ctx context.Context, crew Crew, l load) (fleet.Driver, *fleet.Vehicle, error) {
	driver, err := c.driver(ctx, crew.DriverID, l)
	if err != nil {
		return fleet.Driver{}, nil, err
	}
	vehicle, err := c.vehicle(ctx, crew.VehicleID, driver, l)
	return driver, vehicle, err
}

var errNoSuchDriver = apperror.Invalid("driver_id", "Choose a driver.")

// driver is a driver of the company who can take the load: one with a licence,
// and with fewer loads than the company lets one have. The load itself doesn't
// count, if they have it already.
func (c dispatching) driver(ctx context.Context, chosen string, l load) (fleet.Driver, error) {
	id, err := uuid.Parse(chosen)
	if err != nil {
		return fleet.Driver{}, errNoSuchDriver
	}
	driver, err := c.fleet.HoldDriver(ctx, c.tx, c.company.ID, id)
	if errors.Is(err, fleet.ErrNoDriver) {
		return fleet.Driver{}, errNoSuchDriver
	}
	if err != nil {
		return fleet.Driver{}, err
	}
	if !driver.Active {
		return fleet.Driver{}, apperror.Invalid("driver_id", driver.Name+" is deactivated.")
	}
	if err := driver.MayDrive(c.now.In(c.zone)); err != nil {
		return fleet.Driver{}, err
	}
	loads, err := store.New(c.tx).CountActiveShipmentsByDriver(ctx, store.CountActiveShipmentsByDriverParams{
		DriverID: &driver.ID, TenantID: c.company.ID,
	})
	if err != nil {
		return fleet.Driver{}, fmt.Errorf("count a driver's loads: %w", err)
	}
	if l.driver == driver.ID {
		loads--
	}
	return driver, domain.CheckLoads(driver.Name, loads, c.company.MaxActivePerDriver)
}

// vehicle is what the load goes in: the vehicle that was chosen, or else the
// driver's usual one. The usual one is left behind when it can't take the load,
// so that the driver can still be given it.
func (c dispatching) vehicle(ctx context.Context, chosen string, driver fleet.Driver, l load) (*fleet.Vehicle, error) {
	if chosen == "" {
		if driver.VehicleID == nil {
			return nil, nil
		}
		usual, err := c.vehicleFor(ctx, *driver.VehicleID, driver, l)
		if why, cannot := apperror.As(err); cannot && why.Field == "vehicle_id" {
			return nil, nil
		}
		return usual, err
	}
	id, err := uuid.Parse(chosen)
	if err != nil {
		return nil, apperror.Invalid("vehicle_id", "Choose a vehicle.")
	}
	return c.vehicleFor(ctx, id, driver, l)
}

// vehicleFor is a vehicle that can take the load on a driver's trip: one in
// service, on nobody else's trip, that the load doesn't make too heavy.
func (c dispatching) vehicleFor(
	ctx context.Context, id uuid.UUID, driver fleet.Driver, l load,
) (*fleet.Vehicle, error) {
	v, err := c.fleet.Vehicle(ctx, c.tx, c.company.ID, id)
	if errors.Is(err, fleet.ErrNoVehicle) {
		return nil, apperror.Invalid("vehicle_id", "Choose a vehicle.")
	}
	if err != nil {
		return nil, err
	}
	arg := store.GetVehicleLoadParams{TenantID: c.company.ID, VehicleID: &v.ID, DriverID: driver.ID}
	if l.id != uuid.Nil {
		arg.But = &l.id
	}
	aboard, err := store.New(c.tx).GetVehicleLoad(ctx, arg)
	if err != nil {
		return nil, fmt.Errorf("what a vehicle carries already: %w", err)
	}
	return &v, domain.Vehicle{
		Plate: v.Plate, InService: v.InService, CapacityKg: v.CapacityKg,
		AboardKg: aboard.WeightKg, OtherDriver: aboard.OtherDriver,
	}.CanTake(l.weightKg)
}

// idOf is a vehicle's ID, if there is one.
func idOf(v *fleet.Vehicle) *uuid.UUID {
	if v == nil {
		return nil
	}
	return &v.ID
}
