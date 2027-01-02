package app

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// Carried is what a company's drivers and vehicles have carried, for the fleet module's pages.
type Carried struct {
	db database.Conn
	// today is the time where the companies are.
	today func() time.Time
}

// NewCarried makes Carried. today is the time where the companies are, whose midnight begins
// a driver's day.
func NewCarried(db database.Conn, today func() time.Time) *Carried {
	return &Carried{db: db, today: today}
}

// DriverLoads are the latest loads that a driver was given, newest first.
func (c *Carried) DriverLoads(
	ctx context.Context, tenantID, driverID uuid.UUID, most int32,
) ([]fleet.Load, error) {
	rows, err := store.New(c.db).ListRecentShipmentsByDriver(ctx, store.ListRecentShipmentsByDriverParams{
		DriverID: &driverID, TenantID: tenantID, Limit: most,
	})
	if err != nil {
		return nil, fmt.Errorf("a driver's latest loads: %w", err)
	}
	out := make([]fleet.Load, len(rows))
	for i, sh := range rows {
		out[i] = carried(sh, nil)
	}
	return out, nil
}

// RecentLoads are the latest loads that a vehicle carried, newest first.
func (c *Carried) RecentLoads(
	ctx context.Context, tenantID, vehicleID uuid.UUID, most int32,
) ([]fleet.Load, error) {
	rows, err := store.New(c.db).ListRecentShipmentsByVehicle(ctx, store.ListRecentShipmentsByVehicleParams{
		VehicleID: &vehicleID, TenantID: tenantID, Limit: most,
	})
	if err != nil {
		return nil, fmt.Errorf("a vehicle's latest loads: %w", err)
	}
	out := make([]fleet.Load, len(rows))
	for i, r := range rows {
		out[i] = carried(r.Shipment, r.DriverName)
	}
	return out, nil
}

// carried is a load as the fleet's pages show it. driver is nil where it goes without saying,
// and for a load that has none.
func carried(sh shipments.Shipment, driver *string) fleet.Load {
	return fleet.Load{
		ID: sh.ID, TrackingNumber: sh.TrackingNumber, Customer: sh.CustomerName, Driver: driver,
		Origin: database.OrZero(sh.OriginCity), Destination: database.OrZero(sh.DestinationCity),
		Status: sh.Status, CreatedAt: sh.CreatedAt, DeliveredAt: sh.ActualDelivery,
	}
}

// CountDriverLoads is how many loads a driver has now.
func (*Carried) CountDriverLoads(
	ctx context.Context, conn database.Conn, tenantID, driverID uuid.UUID,
) (int64, error) {
	n, err := store.New(conn).CountActiveShipmentsByDriver(ctx, store.CountActiveShipmentsByDriverParams{
		DriverID: &driverID, TenantID: tenantID,
	})
	if err != nil {
		return 0, fmt.Errorf("count a driver's loads: %w", err)
	}
	return n, nil
}

// DriverRecord is what a driver has carried, and how it went since a time.
func (c *Carried) DriverRecord(
	ctx context.Context, tenantID, driverID uuid.UUID, since time.Time,
) (fleet.DriverRecord, error) {
	q, now := store.New(c.db), c.today()
	n, err := q.CountCarriedByDriver(ctx, store.CountCarriedByDriverParams{
		DriverID: &driverID, TenantID: tenantID,
		DayBegan:   time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()),
		MonthBegan: time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location()),
	})
	if err != nil {
		return fleet.DriverRecord{}, fmt.Errorf("count what a driver carried: %w", err)
	}
	lately, err := q.SummariseDriver(ctx, store.SummariseDriverParams{
		DriverID: &driverID, TenantID: tenantID, Since: since,
	})
	if err != nil {
		return fleet.DriverRecord{}, fmt.Errorf("how a driver's loads went: %w", err)
	}
	return fleet.DriverRecord{
		Active: n.Active, DeliveredToday: n.Today, DeliveredThisMonth: n.Month, DeliveredInAll: n.Total,
		Lately: fleet.Work{
			Delivered: lately.Delivered, WithDueTime: lately.WithEta, OnTime: lately.OnTime,
			Issues: lately.WithIssues, AverageHours: lately.AvgHours,
		},
	}, nil
}
