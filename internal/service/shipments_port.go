package service

import (
	"context"
	"time"

	"github.com/google/uuid"

	customerapp "github.com/kiflet/backend/internal/modules/customer/app"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	shipmentsapp "github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/versions"
)

// Shipments is what this package needs of the shipments module
// (shipments/app.Service), until what it does with it has moved there.
type Shipments interface {
	// Loads are what the customer module needs of it, which is made here.
	customerapp.Loads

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

	// Events are a shipment's history, oldest first.
	Events(ctx context.Context, conn database.Conn, arg shipments.EventsQuery) ([]shipments.Event, error)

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
	// Deliver completes a load that is held, in the transaction of its proof of
	// delivery.
	Deliver(
		ctx context.Context, tx *database.Tx, by identity.Actor, was shipments.Shipment, d shipmentsapp.Delivery,
	) (shipments.Shipment, error)
}

// Notes are what is written about a load (shipments/app.Notes).
type Notes interface {
	WriteToOffice(ctx context.Context, by identity.Actor, id uuid.UUID, message, clientID string, at time.Time) error
}

// ShipmentFiles are a shipment's documents and charges. The files themselves are
// kept by the caller, in object storage; this keeps their record.
type ShipmentFiles interface {
	// Documents are a shipment's documents, newest first.
	Documents(ctx context.Context, conn database.Conn, tenantID, shipmentID uuid.UUID) ([]shipments.Document, error)
	// Document is one of them; one not there is ErrNoDocument.
	Document(ctx context.Context, conn database.Conn, tenantID, shipmentID, id uuid.UUID) (shipments.Document, error)
	// HasRoomForDocument is domain.ErrTooManyDocuments when a shipment
	// holds all it may: checked before a file is stored, and again by
	// AddDocument.
	HasRoomForDocument(ctx context.Context, conn database.Conn, tenantID, shipmentID uuid.UUID) error
	AddDocument(ctx context.Context, conn database.Conn, d shipments.NewDocument) (shipments.Document, error)
	// RemoveDocument forgets a document and returns where its file is
	// stored, for the caller to delete; one not there is ErrNoDocument.
	RemoveDocument(ctx context.Context, conn database.Conn, tenantID, shipmentID, id uuid.UUID) (storageKey string, err error)

	// Charges are a shipment's charges, in the order they were added.
	Charges(ctx context.Context, conn database.Conn, tenantID, shipmentID uuid.UUID) ([]shipments.Charge, error)
	// AddCharge checks a charge (domain.CheckCharge) and adds it, up to
	// domain.MaxChargesPerShipment.
	AddCharge(ctx context.Context, conn database.Conn, tenantID, shipmentID, by uuid.UUID, description string, santim int64) error
	// RemoveCharge removes one; one not there is ErrNoCharge.
	RemoveCharge(ctx context.Context, conn database.Conn, tenantID, shipmentID, id uuid.UUID) error
}
