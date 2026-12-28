package app

import (
	"context"
	"errors"
	"fmt"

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
