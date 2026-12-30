package service

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
)

// Shipments is what this package needs of the shipments module
// (shipments/app.Service), until what it does with it has moved there.
type Shipments interface {
	// Record writes a change in the shipment's history and publishes it.
	Record(ctx context.Context, tx *database.Tx, a identity.Actor, sh shipments.Shipment, c shipments.Change) (bool, error)

	// CountActiveForDriver counts the shipments a driver has now.
	CountActiveForDriver(ctx context.Context, conn database.Conn, arg shipments.DriverCount) (int64, error)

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
}
