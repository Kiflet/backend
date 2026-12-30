package service

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/versions"
)

// Shipments is what this package needs of the shipments module
// (shipments/app.Service), until what it does with it has moved there.
type Shipments interface {
	// ByTrackingNumber finds the one with a number, whichever company's it is.
	ByTrackingNumber(ctx context.Context, conn database.Conn, trackingNumber string) (shipments.Shipment, error)

	// GetForUpdate locks the shipment in conn's transaction.
	GetForUpdate(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (shipments.Shipment, error)

	// Record writes a change in the shipment's history and publishes it.
	Record(ctx context.Context, tx *database.Tx, a identity.Actor, sh shipments.Shipment, c shipments.Change) (bool, error)

	// Get finds one of a company's shipments; one not there is ErrNoShipment.
	Get(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (shipments.Shipment, error)

	// SetDriver changes the driver alone.
	SetDriver(ctx context.Context, conn database.Conn, arg shipments.DriverChange) (shipments.Shipment, error)

	// CountActiveForDriver counts the shipments a driver has now.
	CountActiveForDriver(ctx context.Context, conn database.Conn, arg shipments.DriverCount) (int64, error)

	// ForDriverSync are the shipments a driver's phone should hold.
	ForDriverSync(ctx context.Context, conn database.Conn, arg shipments.SyncQuery) ([]shipments.Shipment, error)

	// ByIDs are a company's shipments of the IDs given, as they are now.
	ByIDs(ctx context.Context, conn database.Conn, tenantID uuid.UUID, ids []uuid.UUID) ([]shipments.Shipment, error)

	// RecentForDriver are a driver's latest shipments.
	RecentForDriver(ctx context.Context, conn database.Conn, arg shipments.DriverRecent) ([]shipments.Shipment, error)

	// CountByStatus counts a company's shipments in each status.
	CountByStatus(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]shipments.StatusCount, error)

	// CountDeliveredSince counts deliveries since a time.
	CountDeliveredSince(ctx context.Context, conn database.Conn, arg shipments.DeliveredSince) (int64, error)

	// CountCreatedSince counts bookings since a time.
	CountCreatedSince(ctx context.Context, conn database.Conn, arg shipments.CreatedSince) (int64, error)

	// Activity is a company's latest history, newest first.
	Activity(ctx context.Context, conn database.Conn, arg shipments.ActivityQuery) ([]shipments.ActivityEntry, error)

	// DriverMessages are the notes the office addressed to a driver: those of the IDs given, or with none the newest since a time.
	DriverMessages(ctx context.Context, conn database.Conn, arg shipments.DriverMessagesQuery) ([]shipments.DriverMessage, error)

	// UnassignedFromDriverSince are the shipments taken from a driver since a time and not handed back.
	UnassignedFromDriverSince(ctx context.Context, conn database.Conn, arg shipments.UnassignedQuery) ([]uuid.UUID, error)

	// WasAssignedTo says whether a driver ever had a shipment.
	WasAssignedTo(ctx context.Context, conn database.Conn, arg shipments.AssignedQuery) (bool, error)
	// HeldAmong are those of some shipments a driver has or ever had.
	HeldAmong(ctx context.Context, conn database.Conn, arg shipments.HeldQuery) ([]uuid.UUID, error)
}

// Moves move a load on (shipments/app.Moves).
type Moves interface {
	// Change gives a load the status its driver says it has. It returns
	// shipments.ErrSameStatus for the one it has already.
	Change(
		ctx context.Context, by identity.Actor, id uuid.UUID, expected versions.Expected, asked shipments.StatusChange,
	) (shipments.Shipment, error)
}

// Notes are what is written about a load (shipments/app.Notes).
type Notes interface {
	WriteToOffice(ctx context.Context, by identity.Actor, id uuid.UUID, message, clientID string, at time.Time) error
}
