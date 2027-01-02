// Package driversync is the driversync module (docs/architecture.md, section 4): the
// driver app's sync, by which a phone sends what its driver did and gets what changed
// (FR-009 to FR-013, FR-039; section 11, "The driver sync"). It owns driver_feed and
// driver_feed_heads, the changes that each phone must hear of, and driver_devices,
// driver_diagnostics and sync_metadata, what the phones report of themselves.
//
// Every change that a driver's phone must hear of writes an entry in their feed, in the
// transaction of the change: a load that changed or was taken away, a note from the
// office, a message to every driver. The module writes them itself, subscribed on the bus
// to shipment.* and to messaging's broadcast.sent.
//
// This package is what other modules may use of it: its types and codes. The rules are in
// domain, the use cases in app and the API's operations in http.
package driversync

import "github.com/kiflet/backend/internal/modules/driversync/domain"

type (
	// App is which app a request came from.
	App = domain.App
	// Device is a driver's phone, as its app last reported it.
	Device = domain.Device
	// Health is what a phone says of itself.
	Health = domain.Health
	// Diagnostics is a report that a driver sent from their app's Help.
	Diagnostics = domain.Diagnostics
)

// The apps that a driver may use.
const (
	PlatformPWA     = domain.PlatformPWA
	PlatformAndroid = domain.PlatformAndroid
	PlatformIOS     = domain.PlatformIOS
)

// What a phone lets the app know of where it is.
const (
	LocationAlways = domain.LocationAlways
	LocationDenied = domain.LocationDenied
)

// Cancelled is why a load that the office cancelled was taken from its driver.
const Cancelled = domain.Cancelled

// RemovalReason is why a load in a status, with another driver or none, is no longer a
// driver's.
func RemovalReason(status string, hasDriver bool) string {
	return domain.RemovalReason(status, hasDriver)
}

// Why an item that a driver's phone sent is refused: the codes that the app chooses its
// words by, for the modules that refuse one.
const (
	RefusedCancelled    = domain.RefusedCancelled
	RefusedReassigned   = domain.RefusedReassigned
	RefusedHeld         = domain.RefusedHeld
	RefusedNotFound     = domain.RefusedNotFound
	RefusedFilesMissing = domain.RefusedFilesMissing
)
