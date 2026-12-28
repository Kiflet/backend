package app

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// LockDriver holds a driver until the transaction ends. Whoever counts a
// driver's loads before giving them another takes it first. A driver who
// isn't there is fleet.ErrNoDriver.
func (Fleet) LockDriver(ctx context.Context, conn database.Conn, tenantID, driverID uuid.UUID) error {
	n, err := store.New(conn).LockDriver(ctx, store.LockDriverParams{ID: driverID, TenantID: tenantID})
	if err != nil {
		return fmt.Errorf("lock a driver: %w", err)
	}
	if n == 0 {
		return fleet.ErrNoDriver
	}
	return nil
}

// SetDriverVehicle sets the vehicle a driver usually takes; uuid.Nil is none.
func (Fleet) SetDriverVehicle(
	ctx context.Context, conn database.Conn, tenantID, driverID, vehicleID uuid.UUID,
) error {
	return store.New(conn).SetDriverVehicle(ctx, store.SetDriverVehicleParams{
		ID: driverID, TenantID: tenantID, VehicleID: recorded(vehicleID),
	})
}

// SetDriverLicence records the last day a driver's licence holds; nil is none.
func (Fleet) SetDriverLicence(
	ctx context.Context, conn database.Conn, tenantID, driverID uuid.UUID, until *time.Time,
) error {
	return store.New(conn).SetDriverLicence(ctx, store.SetDriverLicenceParams{
		ID: driverID, TenantID: tenantID, LicenceExpiresOn: until,
	})
}

// SetDriverAppSettings keeps the settings a driver chose in their app.
func (Fleet) SetDriverAppSettings(
	ctx context.Context, conn database.Conn, tenantID, driverID uuid.UUID, s fleet.AppSettings,
) error {
	return store.New(conn).SetDriverAppSettings(ctx, store.SetDriverAppSettingsParams{
		ID: driverID, TenantID: tenantID, Language: s.Language, BatterySaver: s.BatterySaver, Vibrate: s.Vibrate,
	})
}
