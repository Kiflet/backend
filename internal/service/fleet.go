package service

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/modules/fleet"
	fleetapp "github.com/kiflet/backend/internal/modules/fleet/app"
	fleetdomain "github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
)

// Fleet is what this package and internal/web need of the fleet module
// (fleet/app.Fleet): a company's vehicles and drivers.
type Fleet interface {
	Vehicle(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (fleet.Vehicle, error)
	InService(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]fleet.Vehicle, error)
	CountInService(ctx context.Context, conn database.Conn, tenantID uuid.UUID) (int64, error)
	All(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]fleetdomain.ListedVehicle, error)
	Plates(ctx context.Context, conn database.Conn, tenantID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]string, error)
	Drivers(
		ctx context.Context, conn database.Conn, tenantID uuid.UUID, f fleetapp.DriverFilter,
	) ([]fleetdomain.ListedDriver, error)
}

// ForFleet is what the fleet module needs of the part of the app that is still in this
// package: what drivers and vehicles have carried.
type ForFleet struct{ core *core }

// DriverLoads are the latest loads a driver was given, newest first.
func (f ForFleet) DriverLoads(ctx context.Context, tenantID, driverID uuid.UUID, limit int32) ([]fleet.Load, error) {
	rows, err := f.core.shipmentData.RecentForDriver(ctx, f.core.pool, shipments.DriverRecent{
		DriverID: &driverID, TenantID: tenantID, Limit: limit,
	})
	if err != nil {
		return nil, err
	}
	loads := make([]fleet.Load, len(rows))
	for i, sh := range rows {
		loads[i] = fleet.Load{
			ID: sh.ID, TrackingNumber: sh.TrackingNumber, Customer: sh.CustomerName,
			Origin: deref(sh.OriginCity), Destination: deref(sh.DestinationCity), Status: sh.Status,
			CreatedAt: sh.CreatedAt, DeliveredAt: sh.ActualDelivery,
		}
	}
	return loads, nil
}

// CountDriverLoads is how many loads a driver has now.
func (f ForFleet) CountDriverLoads(
	ctx context.Context, conn database.Conn, tenantID, driverID uuid.UUID,
) (int64, error) {
	return f.core.shipmentData.CountActiveForDriver(ctx, conn, shipments.DriverCount{
		DriverID: &driverID, TenantID: tenantID,
	})
}

// DriverRecord is what a driver has carried, and how it went since a time.
func (f ForFleet) DriverRecord(
	ctx context.Context, tenantID, driverID uuid.UUID, since time.Time,
) (fleet.DriverRecord, error) {
	n, err := f.core.q.GetDriverDeliveryCounts(ctx, db.GetDriverDeliveryCountsParams{
		DriverID: &driverID, TenantID: tenantID,
	})
	if err != nil {
		return fleet.DriverRecord{}, err
	}
	lately, err := f.core.q.GetDriverPerformance(ctx, db.GetDriverPerformanceParams{
		DriverID: &driverID, TenantID: tenantID, Since: since,
	})
	return fleet.DriverRecord{
		Active: n.Active, DeliveredToday: n.Today, DeliveredThisMonth: n.Month, DeliveredInAll: n.Total,
		Lately: fleet.Work{
			Delivered: lately.Delivered, WithDueTime: lately.WithEta, OnTime: lately.OnTime,
			Issues: lately.WithIssues, AverageHours: lately.AvgHours,
		},
	}, err
}

// RecentLoads are the latest loads a vehicle carried, newest first.
func (f ForFleet) RecentLoads(ctx context.Context, tenantID, vehicleID uuid.UUID, limit int32) ([]fleet.Load, error) {
	rows, err := f.core.q.ListRecentShipmentsByVehicle(ctx, db.ListRecentShipmentsByVehicleParams{
		VehicleID: &vehicleID, TenantID: tenantID, Limit: limit,
	})
	if err != nil {
		return nil, err
	}
	loads := make([]fleet.Load, len(rows))
	for i, r := range rows {
		loads[i] = fleet.Load{
			ID: r.ID, TrackingNumber: r.TrackingNumber, Customer: r.CustomerName, Driver: r.DriverName,
			Origin: deref(r.OriginCity), Destination: deref(r.DestinationCity), Status: r.Status,
			CreatedAt: r.CreatedAt, DeliveredAt: r.ActualDelivery,
		}
	}
	return loads, nil
}
