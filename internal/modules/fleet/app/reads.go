package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/fleet/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// Fleet is what the rest of the app reads of a company's fleet and writes of
// its drivers' profile, each call on the connection it is given: a
// transaction, or the pool.
type Fleet struct{}

// Vehicle is one of a company's vehicles, or fleet.ErrNoVehicle.
func (Fleet) Vehicle(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (fleet.Vehicle, error) {
	v, err := store.New(conn).GetVehicleByID(ctx, store.GetVehicleByIDParams{ID: id, TenantID: tenantID})
	if errors.Is(err, pgx.ErrNoRows) {
		return fleet.Vehicle{}, fleet.ErrNoVehicle
	}
	if err != nil {
		return fleet.Vehicle{}, fmt.Errorf("read a vehicle: %w", err)
	}
	return vehicleOf(v), nil
}

// InService are a company's vehicles that can be given loads, by plate.
func (Fleet) InService(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]fleet.Vehicle, error) {
	rows, err := store.New(conn).ListActiveVehiclesByTenant(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list the vehicles in service: %w", err)
	}
	out := make([]fleet.Vehicle, len(rows))
	for i, v := range rows {
		out[i] = vehicleOf(v)
	}
	return out, nil
}

// CountInService is how many vehicles a company has in service.
func (Fleet) CountInService(ctx context.Context, conn database.Conn, tenantID uuid.UUID) (int64, error) {
	return store.New(conn).CountVehiclesByTenant(ctx, tenantID)
}

// All are a company's vehicles with what each is doing: those in service
// first, by plate.
func (Fleet) All(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]domain.ListedVehicle, error) {
	rows, err := store.New(conn).ListVehiclesWithDrivers(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list the vehicles: %w", err)
	}
	out := make([]domain.ListedVehicle, len(rows))
	for i, r := range rows {
		out[i] = domain.ListedVehicle{
			ID: r.Vehicle.ID, Vehicle: vehicleOf(r.Vehicle).Vehicle,
			Drivers: r.DriverNames, Loads: r.ActiveShipments, OnRoad: r.OnRoad,
		}
	}
	return out, nil
}

// DriverFilter narrows a company's drivers.
type DriverFilter struct {
	ActiveOnly bool
	// Search is part of a name or a phone number.
	Search string
}

// Drivers are a company's drivers with what each is doing: the active ones
// first, by name.
func (Fleet) Drivers(
	ctx context.Context, conn database.Conn, tenantID uuid.UUID, f DriverFilter,
) ([]domain.ListedDriver, error) {
	return drivers(ctx, conn, store.ListDriversParams{
		TenantID: tenantID, ActiveOnly: f.ActiveOnly,
		Search: recorded(database.EscapeLike(strings.TrimSpace(f.Search))),
	})
}

// Find are a company's drivers, narrowed, as its own systems ask for them (FR-046).
func (d *Drivers) Find(ctx context.Context, tenantID uuid.UUID, f DriverFilter) ([]domain.ListedDriver, error) {
	return d.fleet.Drivers(ctx, d.db, tenantID, f)
}

// Driver is one of them, or fleet.ErrNoDriver.
func (Fleet) Driver(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (domain.ListedDriver, error) {
	found, err := drivers(ctx, conn, store.ListDriversParams{TenantID: tenantID, DriverID: &id})
	if err != nil {
		return domain.ListedDriver{}, err
	}
	if len(found) == 0 {
		return domain.ListedDriver{}, fleet.ErrNoDriver
	}
	return found[0], nil
}

func drivers(ctx context.Context, conn database.Conn, arg store.ListDriversParams) ([]domain.ListedDriver, error) {
	rows, err := store.New(conn).ListDrivers(ctx, arg)
	if err != nil {
		return nil, fmt.Errorf("list the drivers: %w", err)
	}
	out := make([]domain.ListedDriver, len(rows))
	for i, r := range rows {
		out[i] = driverOf(r)
	}
	return out, nil
}

// driverOf is a stored driver as the rest of the app knows them.
func driverOf(r store.ListDriversRow) domain.ListedDriver {
	d := domain.ListedDriver{
		ID: r.ID, Name: r.FullName, Phone: r.Phone, Active: r.IsActive, Language: r.Language,
		LicenceUntil: r.LicenceExpiresOn, OnDuty: r.OnDuty, Loads: r.Loads,
	}
	if r.VehicleID != nil {
		d.Vehicle = &domain.UsualVehicle{ID: *r.VehicleID, Plate: valueOf(r.VehiclePlate)}
	}
	if r.LoadID != uuid.Nil {
		d.Load = &domain.DriverLoad{ID: r.LoadID, TrackingNumber: r.LoadTracking, Status: r.LoadStatus}
	}
	if r.LastSyncAt != nil {
		d.App = &domain.DriverApp{
			LastSyncAt: *r.LastSyncAt, Battery: r.BatteryLevel, StorageKB: r.StorageUsedKb,
			LocationOff: r.LocationOff, PowerSaving: r.PowerSaving, Waiting: r.Waiting,
			ClockOff: time.Duration(r.ClockOffSeconds) * time.Second,
		}
	}
	if r.PositionAt != nil {
		d.Position = &domain.DriverPosition{Lat: r.PositionLat, Lng: r.PositionLng, At: *r.PositionAt}
	}
	return d
}

// Names are a company's drivers and vehicles by name: those at work first.
func (f Fleet) Names(ctx context.Context, conn database.Conn, tenantID uuid.UUID) (fleet.Names, error) {
	drivers, err := f.DriverNames(ctx, conn, tenantID)
	if err != nil {
		return fleet.Names{}, err
	}
	vehicles, err := f.All(ctx, conn, tenantID)
	if err != nil {
		return fleet.Names{}, err
	}
	names := fleet.Names{Drivers: drivers, Vehicles: make([]fleet.VehicleName, len(vehicles))}
	for i, v := range vehicles {
		names.Vehicles[i] = fleet.VehicleName{ID: v.ID, Plate: v.Plate}
	}
	return names, nil
}

// Plates are the plates of some of a company's vehicles, by their IDs.
func (Fleet) Plates(
	ctx context.Context, conn database.Conn, tenantID uuid.UUID, ids []uuid.UUID,
) (map[uuid.UUID]string, error) {
	rows, err := store.New(conn).ListPlates(ctx, store.ListPlatesParams{TenantID: tenantID, Ids: ids})
	if err != nil {
		return nil, fmt.Errorf("list plates: %w", err)
	}
	plates := make(map[uuid.UUID]string, len(rows))
	for _, r := range rows {
		plates[r.ID] = r.PlateNumber
	}
	return plates, nil
}

// DriverNames are a company's drivers by name, those who have left as well: the
// active ones first.
func (Fleet) DriverNames(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]fleet.DriverName, error) {
	rows, err := store.New(conn).ListDriverNames(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list the drivers' names: %w", err)
	}
	names := make([]fleet.DriverName, len(rows))
	for i, r := range rows {
		names[i] = fleet.DriverName{ID: r.ID, Name: r.FullName, Active: r.IsActive}
	}
	return names, nil
}
