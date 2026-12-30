package shipments

import "github.com/kiflet/backend/internal/modules/shipments/domain"

// Pin is a place on the map.
type Pin = domain.Pin

// PinAt is the pin at a point; none unless both halves are given.
func PinAt(lat, lng *float64) *Pin { return domain.PinAt(lat, lng) }

// Progress is how far along its way a load in this status is, in percent: nil before
// it leaves, and when nothing says. from, to and at may be nil; at is where its
// driver's phone last was.
func Progress(status string, from, to, at *Pin) *int { return domain.Progress(status, from, to, at) }
