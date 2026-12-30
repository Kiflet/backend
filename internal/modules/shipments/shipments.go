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

	"github.com/kiflet/backend/internal/modules/shipments/domain"

	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/apperror"
)

type (
	// Shipment is a load, from its booking on.
	Shipment = store.Shipment
	// Event is an entry of a shipment's history.
	Event = store.ShipmentEvent
	// PublicEvent is one that the tracking page shows.
	PublicEvent = store.ListPublicShipmentEventsRow
	// ActivityEntry is one with its shipment's number.
	ActivityEntry = store.ListTenantActivityRow
	// DriverMessage is one that is written to a driver.
	DriverMessage = store.ListDriverMessagesRow
	// PhoneShipment is a shipment as a list of a phone's shows it.
	PhoneShipment = store.ListShipmentsByPhoneRow
	// StatusCount is how many shipments have a status.
	StatusCount = store.CountShipmentsByStatusRow
)

// Seen is where a load's truck was last seen, as its driver's phone said.
type Seen struct {
	Lat, Lng float64
	// SpeedKPH and Battery, in percent, are nil when it didn't say.
	SpeedKPH *float64
	Battery  *int
	At       time.Time
}

// What app.Service is asked: each is named after what it is about.
type (
	// DriverChange is SetDriver's.
	DriverChange = store.SetShipmentDriverParams
	// CustomerConfirmation is SetCustomerConfirmation's.
	CustomerConfirmation = store.SetCustomerConfirmationParams
	// CustomerFeedback is SetCustomerFeedback's.
	CustomerFeedback = store.SetCustomerFeedbackParams
	// DriverShipments is ActiveForDriver's.
	DriverShipments = store.ListActiveShipmentsByDriverParams
	// DriverCount is CountActiveForDriver's.
	DriverCount = store.CountActiveShipmentsByDriverParams
	// DriverRecent is RecentForDriver's.
	DriverRecent = store.ListRecentShipmentsByDriverParams
	// SyncQuery is ForDriverSync's.
	SyncQuery = store.ListShipmentsForDriverSyncParams
	// UnassignedQuery is UnassignedFromDriverSince's.
	UnassignedQuery = store.ListShipmentsUnassignedFromDriverSinceParams
	// AssignedQuery is WasAssignedTo's.
	AssignedQuery = store.WasAssignedToParams
	// HeldQuery is HeldAmong's.
	HeldQuery = store.HeldAmongParams
	// DeliveredSince is CountDeliveredSince's.
	DeliveredSince = store.CountDeliveredSinceParams
	// CreatedSince is CountCreatedSince's.
	CreatedSince = store.CountShipmentsCreatedSinceParams
	// ActivityQuery is Activity's.
	ActivityQuery = store.ListTenantActivityParams
	// DriverMessagesQuery is DriverMessages's.
	DriverMessagesQuery = store.ListDriverMessagesParams
)

var (
	// ErrNoShipment is a shipment that isn't there, or isn't the company's.
	ErrNoShipment = apperror.NotFound("Shipment not found.")
	// ErrAnonymised is a change to a shipment whose people were forgotten.
	ErrAnonymised = apperror.Conflict("This shipment's customer and delivery details were removed after the " +
		"keeping period, so it can't be changed. Book a new shipment instead.")
)

// QuickMessages are what the office writes to drivers most, to choose from (FR-035
// AC-035.5).
var QuickMessages = domain.QuickMessages
