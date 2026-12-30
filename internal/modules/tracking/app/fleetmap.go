package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/modules/tracking/domain"
	"github.com/kiflet/backend/internal/modules/tracking/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// companies are the companies' settings (tenancy/app.Companies).
type companies interface {
	Get(ctx context.Context, conn database.Conn, id uuid.UUID) (tenancy.Company, error)
}

// Map is where a company's drivers and its loads are (FR-028).
type Map struct {
	db        database.Conn
	companies companies
}

// NewMap makes Map.
func NewMap(db database.Conn, c companies) *Map { return &Map{db: db, companies: c} }

// Fleet is everything that a company's map draws.
func (m *Map) Fleet(ctx context.Context, tenantID uuid.UUID) (domain.Fleet, error) {
	company, err := m.companies.Get(ctx, m.db, tenantID)
	if err != nil {
		return domain.Fleet{}, err
	}
	drivers, err := m.Drivers(ctx, tenantID)
	if err != nil {
		return domain.Fleet{}, err
	}
	loads, err := m.loads(ctx, tenantID, drivers)
	if err != nil {
		return domain.Fleet{}, err
	}
	return domain.Fleet{Drivers: drivers, Loads: loads, Home: company.RegionCity}, nil
}

// Drivers are a company's active drivers where they were last seen, within a week.
func (m *Map) Drivers(ctx context.Context, tenantID uuid.UUID) ([]domain.Driver, error) {
	rows, err := store.New(m.db).ListDriversOnMap(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("where the drivers are: %w", err)
	}
	drivers := make([]domain.Driver, len(rows))
	for i, r := range rows {
		drivers[i] = domain.Driver{
			ID: r.DriverID, Name: r.DriverName, Phone: database.OrZero(r.DriverPhone),
			Lat: r.Latitude, Lng: r.Longitude, Speed: r.SpeedKph, Battery: intOf(r.BatteryLevel),
			At: r.RecordedAt, SyncedAt: r.LastSyncAt, Paused: r.TrackingPaused, PowerSaving: r.PowerSaving,
		}
	}
	return drivers, nil
}

// loads are the loads that a driver has, each as far along as they are.
func (m *Map) loads(ctx context.Context, tenantID uuid.UUID, drivers []domain.Driver) ([]domain.Load, error) {
	rows, err := store.New(m.db).ListLoadsOnMap(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("the loads on the map: %w", err)
	}
	at := make(map[uuid.UUID]*shipments.Pin, len(drivers))
	for _, d := range drivers {
		at[d.ID] = &shipments.Pin{Lat: d.Lat, Lng: d.Lng}
	}
	loads := make([]domain.Load, len(rows))
	for i, r := range rows {
		loads[i] = domain.Load{
			ID: r.ID, TrackingNumber: r.TrackingNumber, Status: r.Status, Priority: r.Priority,
			Customer: r.CustomerName, Due: r.EstimatedDelivery,
			From:     placeOf(r.OriginCity, r.OriginLat, r.OriginLng),
			To:       placeOf(r.DestinationCity, r.DestinationLat, r.DestinationLng),
			DriverID: r.DriverID, DriverName: database.OrZero(r.DriverName),
			Progress: shipments.Progress(r.Status,
				shipments.PinAt(r.OriginLat, r.OriginLng), shipments.PinAt(r.DestinationLat, r.DestinationLng),
				at[database.OrZero(r.DriverID)]),
		}
	}
	return loads, nil
}

// LastPositions are where a company's active drivers were last seen, within a week, by
// their IDs.
func (m *Map) LastPositions(ctx context.Context, tenantID uuid.UUID) (map[uuid.UUID]fleet.Position, error) {
	drivers, err := m.Drivers(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	at := make(map[uuid.UUID]fleet.Position, len(drivers))
	for _, d := range drivers {
		at[d.ID] = fleet.Position{Lat: d.Lat, Lng: d.Lng, At: d.At}
	}
	return at, nil
}

// LastPosition is where a driver's phone last was, however long ago; nil for one that
// was never seen.
func (m *Map) LastPosition(ctx context.Context, tenantID, driverID uuid.UUID) (*fleet.Position, error) {
	row, err := store.New(m.db).GetLatestDriverLocation(ctx, store.GetLatestDriverLocationParams{
		TenantID: tenantID, DriverID: driverID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // nil is never
	}
	if err != nil {
		return nil, fmt.Errorf("where a driver is: %w", err)
	}
	return &fleet.Position{
		Lat: row.Latitude, Lng: row.Longitude, SpeedKph: floatOf(row.SpeedKph), At: row.RecordedAt,
	}, nil
}

func placeOf(town *string, lat, lng *float64) domain.Place {
	return domain.Place{Town: database.OrZero(town), Lat: lat, Lng: lng}
}
