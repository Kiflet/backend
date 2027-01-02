package app

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/identity"
)

// lately is how far back a driver's page says how their work went.
const lately = 30 * 24 * time.Hour

// DriverPage is a driver's page.
type DriverPage struct {
	identity.Account
	// Now is what they are doing and how their phone is.
	Now    domain.ListedDriver
	Record fleet.DriverRecord
	// Position is nil for a driver who was never seen.
	Position *fleet.Position
	// Loads are the latest they were given, newest first.
	Loads []fleet.Load
	// Phones are those they have used, the latest first, and Reports what they
	// sent from the app's Help.
	Phones  []driversync.Device
	Reports []driversync.Diagnostics
}

// Page is a driver's page.
func (d *Drivers) Page(ctx context.Context, tenantID, id uuid.UUID) (DriverPage, error) {
	who, err := d.Driver(ctx, tenantID, id)
	if err != nil {
		return DriverPage{}, err
	}
	page := DriverPage{Account: who}
	if page.Now, err = d.fleet.Driver(ctx, d.db, tenantID, id); err != nil {
		return DriverPage{}, err
	}
	if page.Record, err = d.work.DriverRecord(ctx, tenantID, id, d.today().Add(-lately)); err != nil {
		return DriverPage{}, fmt.Errorf("a driver's record: %w", err)
	}
	if page.Position, err = d.trail.LastPosition(ctx, tenantID, id); err != nil {
		return DriverPage{}, fmt.Errorf("a driver's last position: %w", err)
	}
	if page.Loads, err = d.work.DriverLoads(ctx, tenantID, id, recentLoads); err != nil {
		return DriverPage{}, fmt.Errorf("a driver's loads: %w", err)
	}
	if page.Phones, err = d.phones.List(ctx, tenantID, id); err != nil {
		return DriverPage{}, fmt.Errorf("a driver's phones: %w", err)
	}
	if page.Reports, err = d.phones.ListDiagnostics(ctx, tenantID, id); err != nil {
		return DriverPage{}, fmt.Errorf("a driver's reports: %w", err)
	}
	return page, nil
}

// Report is what a driver sent from the app's Help, as the app wrote it.
func (d *Drivers) Report(ctx context.Context, tenantID, driverID, id uuid.UUID) (json.RawMessage, error) {
	return d.phones.Diagnostics(ctx, tenantID, driverID, id)
}
