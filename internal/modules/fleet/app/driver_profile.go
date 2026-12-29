package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// HoldDriver is a driver about to be given a load, held until the transaction
// ends, so that loads given to them at once are counted one after the other. A
// driver who isn't there is fleet.ErrNoDriver.
func (Fleet) HoldDriver(
	ctx context.Context, tx *database.Tx, tenantID, driverID uuid.UUID,
) (fleet.Driver, error) {
	row, err := store.New(tx).HoldDriver(ctx, store.HoldDriverParams{ID: driverID, TenantID: tenantID})
	if errors.Is(err, pgx.ErrNoRows) {
		return fleet.Driver{}, fleet.ErrNoDriver
	}
	if err != nil {
		return fleet.Driver{}, fmt.Errorf("hold a driver: %w", err)
	}
	return fleet.Driver{
		ID: row.ID, Name: row.FullName, Active: row.IsActive,
		LicenceUntil: row.LicenceExpiresOn, VehicleID: row.VehicleID,
	}, nil
}

// DriversToAssign are a company's active drivers, by name.
func (f Fleet) DriversToAssign(
	ctx context.Context, conn database.Conn, tenantID uuid.UUID,
) ([]fleet.DriverToAssign, error) {
	listed, err := f.Drivers(ctx, conn, tenantID, DriverFilter{ActiveOnly: true})
	if err != nil {
		return nil, err
	}
	out := make([]fleet.DriverToAssign, len(listed))
	for i, d := range listed {
		out[i] = fleet.DriverToAssign{
			Driver: fleet.Driver{ID: d.ID, Name: d.Name, Active: d.Active, LicenceUntil: d.LicenceUntil},
			Loads:  d.Loads,
		}
		if d.Vehicle != nil {
			out[i].VehicleID = &d.Vehicle.ID
		}
	}
	return out, nil
}

// SetDriverAppSettings keeps the settings a driver chose in their app.
func (Fleet) SetDriverAppSettings(
	ctx context.Context, conn database.Conn, tenantID, driverID uuid.UUID, s fleet.AppSettings,
) error {
	return store.New(conn).SetDriverAppSettings(ctx, store.SetDriverAppSettingsParams{
		ID: driverID, TenantID: tenantID, Language: s.Language, BatterySaver: s.BatterySaver, Vibrate: s.Vibrate,
	})
}
