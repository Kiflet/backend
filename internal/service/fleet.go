package service

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/modules/fleet"
	fleetdomain "github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/database"
)

// Fleet is what this package and internal/web need of the fleet module
// (fleet/app.Fleet): a company's vehicles, and its drivers' profile.
type Fleet interface {
	Vehicle(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (fleet.Vehicle, error)
	InService(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]fleet.Vehicle, error)
	CountInService(ctx context.Context, conn database.Conn, tenantID uuid.UUID) (int64, error)
	All(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]fleetdomain.ListedVehicle, error)
	Plates(ctx context.Context, conn database.Conn, tenantID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]string, error)
	LockDriver(ctx context.Context, conn database.Conn, tenantID, driverID uuid.UUID) error
	SetDriverVehicle(ctx context.Context, conn database.Conn, tenantID, driverID, vehicleID uuid.UUID) error
	SetDriverLicence(ctx context.Context, conn database.Conn, tenantID, driverID uuid.UUID, until *time.Time) error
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
	q := db.New(conn)
	t, err := f.core.tenant(ctx, q, tenantID)
	if err != nil {
		return err
	}
	return f.core.requireWritable(ctx, q, t)
}

// TextDriver queues a text from the office to a driver.
func (f ForFleet) TextDriver(ctx context.Context, tx *database.Tx, tenantID uuid.UUID, phone, body string) {
	f.core.texts.Queue(ctx, tx, notify.Text{TenantID: tenantID, Phone: phone, Purpose: notify.DriverMessage, Body: body})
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
