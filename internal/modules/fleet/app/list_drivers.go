package app

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
)

// DriversPage is the drivers page.
type DriversPage struct {
	domain.DriverList
	Places fleet.Places
}

// List is the drivers page: one tab of it, of those a search finds.
func (d *Drivers) List(
	ctx context.Context, tenantID uuid.UUID, tab domain.Tab, search string,
) (DriversPage, error) {
	all, err := d.fleet.Drivers(ctx, d.db, tenantID, DriverFilter{Search: search})
	if err != nil {
		return DriversPage{}, err
	}
	page := DriversPage{DriverList: domain.ListDrivers(all, tab, d.today())}
	page.Places, err = d.places.DriverPlaces(ctx, d.db, tenantID)
	return page, err
}

// DriverOptions is what the form for a driver offers.
type DriverOptions struct {
	Places fleet.Places
	// Vehicles are those in service, by plate.
	Vehicles []fleet.Vehicle
}

// Options is what the form for a driver offers.
func (d *Drivers) Options(ctx context.Context, tenantID uuid.UUID) (DriverOptions, error) {
	vehicles, err := d.fleet.InService(ctx, d.db, tenantID)
	if err != nil {
		return DriverOptions{}, err
	}
	out := DriverOptions{Vehicles: vehicles}
	out.Places, err = d.places.DriverPlaces(ctx, d.db, tenantID)
	return out, err
}
