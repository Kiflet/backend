// Package shipments is the shipments module (docs/architecture.md, section
// 4): the shipments and their history. It owns shipments and
// shipment_events (append-only); its rules, the statuses and who may move
// a shipment between them, are in domain.
//
// This package is what other modules may use of it: its types and errors. The
// use cases are in app and the API's operations in http. The arguments of what
// internal/service still does to shipments are the store's types, named here,
// until that has moved in (docs/rewrite.md).
package shipments

import (
	"time"

	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// A shipment, an entry of its history, and what the queries return.
type (
	Shipment      = store.Shipment
	Event         = store.ShipmentEvent
	StatusCount   = store.CountShipmentsByStatusRow
	PublicEvent   = store.ListPublicShipmentEventsRow
	ActivityEntry = store.ListTenantActivityRow
	DriverMessage = store.ListDriverMessagesRow
	PhoneShipment = store.ListShipmentsByPhoneRow
)

// Seen is where a load's truck was last seen, as its driver's phone said.
type Seen struct {
	Lat, Lng float64
	// SpeedKPH and Battery, in percent, are nil when it didn't say.
	SpeedKPH *float64
	Battery  *int
	At       time.Time
}

// The arguments of what app.Service does.
type (
	DriverChange         = store.SetShipmentDriverParams
	CustomerConfirmation = store.SetCustomerConfirmationParams
	CustomerFeedback     = store.SetCustomerFeedbackParams
	DriverShipments      = store.ListActiveShipmentsByDriverParams
	DriverCount          = store.CountActiveShipmentsByDriverParams
	SyncQuery            = store.ListShipmentsForDriverSyncParams
	DriverRecent         = store.ListRecentShipmentsByDriverParams
	DeliveredSince       = store.CountDeliveredSinceParams
	CreatedSince         = store.CountShipmentsCreatedSinceParams
	ActivityQuery        = store.ListTenantActivityParams
	DriverMessagesQuery  = store.ListDriverMessagesParams
	UnassignedQuery      = store.ListShipmentsUnassignedFromDriverSinceParams
	AssignedQuery        = store.WasAssignedToParams
	HeldQuery            = store.HeldAmongParams
)

var (
	// ErrNoShipment is a shipment that isn't there, or isn't the company's.
	ErrNoShipment = apperror.NotFound("Shipment not found.")
	// ErrAnonymised is a change to a shipment whose people were forgotten.
	ErrAnonymised = apperror.Conflict("This shipment's customer and delivery details were removed after the " +
		"keeping period, so it can't be changed. Book a new shipment instead.")
)
