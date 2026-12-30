// Package app is the shipments module's use cases, on Postgres. Dispatch is what
// the office does with its loads, Moves how they get on, Notes what is written about
// them, Papers what is kept with them, Board the list of them and Page all of one.
// Service is what the rest of the app reads and changes of them.
package app

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
)

// Service is the shipments and their history, for the modules that read or
// change them within a change of their own: each method asks conn, the pool or
// that change's transaction. One that finds a single shipment answers
// shipments.ErrNoShipment when there is none.
type Service struct {
	bus events.Bus
}

// New is the shipments module, publishing its history on bus.
func New(bus events.Bus) Service { return Service{bus: bus} }

// found makes a shipment that isn't there shipments.ErrNoShipment.
func found(s shipments.Shipment, err error) (shipments.Shipment, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return s, shipments.ErrNoShipment
	}
	return s, err
}

// Get is one of a company's shipments.
func (Service) Get(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (shipments.Shipment, error) {
	return found(store.New(conn).GetShipmentByID(ctx, store.GetShipmentByIDParams{ID: id, TenantID: tenantID}))
}

// GetForUpdate is Get, and holds the shipment until the transaction ends.
func (Service) GetForUpdate(
	ctx context.Context, conn database.Conn, tenantID, id uuid.UUID,
) (shipments.Shipment, error) {
	return found(store.New(conn).GetShipmentByIDForUpdate(ctx, store.GetShipmentByIDForUpdateParams{
		ID: id, TenantID: tenantID,
	}))
}

// ByNumber is one of a company's shipments, by its tracking number.
func (Service) ByNumber(
	ctx context.Context, conn database.Conn, tenantID uuid.UUID, number string,
) (shipments.Shipment, error) {
	return found(store.New(conn).GetShipmentByNumber(ctx, store.GetShipmentByNumberParams{
		TrackingNumber: number, TenantID: tenantID,
	}))
}

// ByTrackingNumber is any company's shipment, for whoever has its number.
func (Service) ByTrackingNumber(
	ctx context.Context, conn database.Conn, number string,
) (shipments.Shipment, error) {
	return found(store.New(conn).GetShipmentByTrackingNumber(ctx, number))
}

// ByConfirmToken is any company's shipment, for whoever has the link that its
// receiver confirms the delivery with.
func (Service) ByConfirmToken(
	ctx context.Context, conn database.Conn, token *string,
) (shipments.Shipment, error) {
	return found(store.New(conn).GetShipmentByConfirmToken(ctx, token))
}

// ForPhone are the loads that a phone's owner booked or receives, with any
// company.
func (Service) ForPhone(ctx context.Context, conn database.Conn, phone string) ([]shipments.PhoneShipment, error) {
	return store.New(conn).ListShipmentsByPhone(ctx, phone)
}

// ByIDs are those of a company's shipments that the IDs name.
func (Service) ByIDs(
	ctx context.Context, conn database.Conn, tenantID uuid.UUID, ids []uuid.UUID,
) ([]shipments.Shipment, error) {
	return store.New(conn).ListShipmentsByIDs(ctx, store.ListShipmentsByIDsParams{TenantID: tenantID, Ids: ids})
}

// SetDriver gives a shipment to a driver, without a word in its history.
func (Service) SetDriver(
	ctx context.Context, conn database.Conn, to shipments.DriverChange,
) (shipments.Shipment, error) {
	return found(store.New(conn).SetShipmentDriver(ctx, to))
}

// SetCustomerConfirmation keeps that a delivery was received in good order.
func (Service) SetCustomerConfirmation(
	ctx context.Context, conn database.Conn, said shipments.CustomerConfirmation,
) (shipments.Shipment, error) {
	return found(store.New(conn).SetCustomerConfirmation(ctx, said))
}

// SetCustomerFeedback keeps what was wrong with a delivery.
func (Service) SetCustomerFeedback(
	ctx context.Context, conn database.Conn, said shipments.CustomerFeedback,
) (shipments.Shipment, error) {
	return found(store.New(conn).SetCustomerFeedback(ctx, said))
}

// ActiveForDriver are the loads that a driver has to carry now.
func (Service) ActiveForDriver(
	ctx context.Context, conn database.Conn, whose shipments.DriverShipments,
) ([]shipments.Shipment, error) {
	return store.New(conn).ListActiveShipmentsByDriver(ctx, whose)
}

// CountActiveForDriver is how many ActiveForDriver are.
func (Service) CountActiveForDriver(
	ctx context.Context, conn database.Conn, whose shipments.DriverCount,
) (int64, error) {
	return store.New(conn).CountActiveShipmentsByDriver(ctx, whose)
}

// RecentForDriver are the latest loads that a driver has or had.
func (Service) RecentForDriver(
	ctx context.Context, conn database.Conn, whose shipments.DriverRecent,
) ([]shipments.Shipment, error) {
	return store.New(conn).ListRecentShipmentsByDriver(ctx, whose)
}

// ForDriverSync are the loads that a driver's app shows: those of now, and those
// ended lately.
func (Service) ForDriverSync(
	ctx context.Context, conn database.Conn, whose shipments.SyncQuery,
) ([]shipments.Shipment, error) {
	return store.New(conn).ListShipmentsForDriverSync(ctx, whose)
}

// UnassignedFromDriverSince are the loads taken from a driver since a time.
func (Service) UnassignedFromDriverSince(
	ctx context.Context, conn database.Conn, whose shipments.UnassignedQuery,
) ([]uuid.UUID, error) {
	return store.New(conn).ListShipmentsUnassignedFromDriverSince(ctx, whose)
}

// HeldAmong are those of the shipments asked about that a driver has, or ever had.
func (Service) HeldAmong(ctx context.Context, conn database.Conn, asked shipments.HeldQuery) ([]uuid.UUID, error) {
	return store.New(conn).HeldAmong(ctx, asked)
}

// WasAssignedTo says whether a shipment was ever given to a driver.
func (Service) WasAssignedTo(ctx context.Context, conn database.Conn, asked shipments.AssignedQuery) (bool, error) {
	return store.New(conn).WasAssignedTo(ctx, asked)
}

// CountByStatus is how many shipments a company has in each status.
func (Service) CountByStatus(
	ctx context.Context, conn database.Conn, tenantID uuid.UUID,
) ([]shipments.StatusCount, error) {
	return store.New(conn).CountShipmentsByStatus(ctx, tenantID)
}

// CountDeliveredSince is how many a company has delivered since a time.
func (Service) CountDeliveredSince(
	ctx context.Context, conn database.Conn, asked shipments.DeliveredSince,
) (int64, error) {
	return store.New(conn).CountDeliveredSince(ctx, asked)
}

// CountCreatedSince is how many a company has booked since a time.
func (Service) CountCreatedSince(
	ctx context.Context, conn database.Conn, asked shipments.CreatedSince,
) (int64, error) {
	return store.New(conn).CountShipmentsCreatedSince(ctx, asked)
}

// PublicEvents is what the tracking page shows of a shipment's history.
func (Service) PublicEvents(
	ctx context.Context, conn database.Conn, shipmentID uuid.UUID,
) ([]shipments.PublicEvent, error) {
	return store.New(conn).ListPublicShipmentEvents(ctx, shipmentID)
}

// Activity is what last happened to a company's shipments.
func (Service) Activity(
	ctx context.Context, conn database.Conn, asked shipments.ActivityQuery,
) ([]shipments.ActivityEntry, error) {
	return store.New(conn).ListTenantActivity(ctx, asked)
}

// DriverMessages is what the office wrote to a driver about their loads.
func (Service) DriverMessages(
	ctx context.Context, conn database.Conn, asked shipments.DriverMessagesQuery,
) ([]shipments.DriverMessage, error) {
	return store.New(conn).ListDriverMessages(ctx, asked)
}
