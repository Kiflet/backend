package service

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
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
	LockDriver(ctx context.Context, conn database.Conn, tenantID, driverID uuid.UUID) error
	SetDriverAppSettings(ctx context.Context, conn database.Conn, tenantID, driverID uuid.UUID, s fleet.AppSettings) error
}

// ForFleet is what the fleet module needs of the parts of the app that are
// still in this package: alerts, billing, texts and shipments. Each goes to
// its module with the code it calls.
type ForFleet struct{ core *core }

// paperAlerts are the types of the alerts about papers.
var paperAlerts = map[fleetdomain.Paper]string{
	fleetdomain.Licence:    AlertLicenceDue,
	fleetdomain.Insurance:  AlertInsuranceDue,
	fleetdomain.Inspection: AlertInspectionDue,
}

// PaperDue raises the alert about a paper that runs out. The one that it was
// coming gives way to the one that it has come.
func (f ForFleet) PaperDue(ctx context.Context, tx *database.Tx, r fleet.PaperReminder) error {
	a := newAlert{
		TenantID: r.TenantID, Type: paperAlerts[r.Paper], Severity: SeverityWarning, Message: r.Message, Episode: r.Episode,
	}
	if r.Lapsed {
		a.Severity = SeverityCritical
	}
	if r.Paper == fleetdomain.Licence {
		a.DriverID = r.SubjectID
	} else {
		a.VehicleID = r.SubjectID
	}
	q := db.New(tx)
	err := q.AcknowledgePapersAlerts(ctx, db.AcknowledgePapersAlertsParams{
		TenantID: a.TenantID, AlertType: a.Type, DriverID: database.OrNull(a.DriverID), VehicleID: database.OrNull(a.VehicleID),
		KeepEpisode: &a.Episode,
	})
	if err != nil {
		return err
	}
	f.core.raise(ctx, q, tx, a)
	return nil
}

// PaperRenewed resolves the alerts about a paper, of a driver or a vehicle.
func (f ForFleet) PaperRenewed(
	ctx context.Context, conn database.Conn, tenantID uuid.UUID, p fleetdomain.Paper, subject uuid.UUID,
) error {
	arg := db.AcknowledgePapersAlertsParams{TenantID: tenantID, AlertType: paperAlerts[p]}
	if p == fleetdomain.Licence {
		arg.DriverID = &subject
	} else {
		arg.VehicleID = &subject
	}
	return db.New(conn).AcknowledgePapersAlerts(ctx, arg)
}

// RequireWritable refuses a company whose account is read-only.
func (f ForFleet) RequireWritable(ctx context.Context, conn database.Conn, tenantID uuid.UUID) error {
	return f.core.requireWritableCompany(ctx, conn, tenantID)
}

// DriverPlaces are how many active drivers a company has, and how many its
// plan allows.
func (f ForFleet) DriverPlaces(ctx context.Context, conn database.Conn, tenantID uuid.UUID) (fleet.Places, error) {
	t, err := f.core.tenant(ctx, db.New(conn), tenantID)
	if err != nil {
		return fleet.Places{}, err
	}
	return f.placesOf(ctx, conn, t)
}

func (f ForFleet) placesOf(ctx context.Context, conn database.Conn, t db.Tenant) (fleet.Places, error) {
	used, err := f.core.users.CountDrivers(ctx, conn, t.ID)
	return fleet.Places{Used: used, Allowed: t.MaxDrivers, Plan: model.PlanName(t.Plan)}, err
}

// RequirePlace refuses another active driver to a company that is read-only, or
// whose plan has no place left. The company is held until tx ends, so that two
// drivers added at once can't both take the last place.
func (f ForFleet) RequirePlace(ctx context.Context, tx *database.Tx, tenantID uuid.UUID) error {
	q := db.New(tx)
	t, err := q.GetTenantForUpdate(ctx, tenantID)
	if err != nil {
		return err
	}
	if err := f.core.requireWritable(ctx, q, t); err != nil {
		return err
	}
	places, err := f.placesOf(ctx, tx, t)
	if err != nil {
		return err
	}
	if places.Used >= int64(places.Allowed) {
		return limitReached(fmt.Sprintf("Your %s plan allows %d active drivers. "+
			"Deactivate one, or move to a bigger plan on the Billing page.", places.Plan, places.Allowed))
	}
	return nil
}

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

// LastPosition is where a driver's phone last was; nil for one never seen.
func (f ForFleet) LastPosition(ctx context.Context, tenantID, driverID uuid.UUID) (*fleet.Position, error) {
	at, err := f.core.q.GetLatestDriverLocation(ctx, db.GetLatestDriverLocationParams{
		TenantID: tenantID, DriverID: driverID,
	})
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := &fleet.Position{Lat: at.Latitude, Lng: at.Longitude, At: at.RecordedAt}
	if at.SpeedKph != nil {
		out.SpeedKph = new(float64(*at.SpeedKph))
	}
	return out, nil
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
