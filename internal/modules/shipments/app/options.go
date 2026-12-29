package app

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
)

// Options are what the form for a load, and the one that gives it to a driver,
// have to choose from.
type Options struct {
	Company tenancy.Company
	// Drivers are the active ones, by name.
	Drivers []DriverChoice
	// Vehicles are those in service, by plate.
	Vehicles []fleet.Vehicle
}

// DriverChoice is a driver to choose for a load.
type DriverChoice struct {
	fleet.DriverToAssign
	// CannotTake is why they can't be given another load, or empty.
	CannotTake string
}

// Options are what there is to choose from for a load: one to be booked, or the
// one with this ID, whose driver may always keep it.
func (d *Dispatch) Options(ctx context.Context, tenantID, id uuid.UUID) (Options, error) {
	company, err := d.companies.Get(ctx, d.db, tenantID)
	if err != nil {
		return Options{}, err
	}
	var keeps uuid.UUID
	if id != uuid.Nil {
		sh, err := d.Load(ctx, tenantID, id)
		if err != nil {
			return Options{}, err
		}
		keeps = database.OrZero(sh.DriverID)
	}
	drivers, err := d.fleet.DriversToAssign(ctx, d.db, tenantID)
	if err != nil {
		return Options{}, err
	}
	out := Options{Company: company, Drivers: make([]DriverChoice, len(drivers))}
	today := d.now().In(d.zone)
	for i, driver := range drivers {
		out.Drivers[i].DriverToAssign = driver
		if driver.ID != keeps {
			out.Drivers[i].CannotTake = domain.CannotTake(
				driver.LicenceLapsed(today), driver.Loads, company.MaxActivePerDriver)
		}
	}
	out.Vehicles, err = d.fleet.InService(ctx, d.db, tenantID)
	return out, err
}

// Company is the company whose loads they are.
func (d *Dispatch) Company(ctx context.Context, tenantID uuid.UUID) (tenancy.Company, error) {
	return d.companies.Get(ctx, d.db, tenantID)
}
