package domain

import (
	"time"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/geo"
)

// Trip is when a load was on its driver's truck. A truck carries several loads at once
// and says of each position only one of them, so a load's road is its driver's
// between From and Until, with whatever was sent for the load itself.
type Trip struct {
	From, Until time.Time
	// NotBefore is before anything that was sent for it.
	NotBefore time.Time
}

// TripOf is a load's trip.
func TripOf(load shipments.Shipment, now time.Time) Trip {
	trip := Trip{From: load.CreatedAt, Until: now, NotBefore: load.CreatedAt}
	if load.PickedUpAt != nil {
		trip.From = *load.PickedUpAt
	}
	if trip.From.Before(trip.NotBefore) { // booked after it left
		trip.NotBefore = trip.From
	}
	switch {
	case load.ActualDelivery != nil:
		trip.Until = *load.ActualDelivery
	case shipments.IsFinal(load.Status) && load.StatusChangedAt != nil:
		trip.Until = *load.StatusChangedAt
	}
	return trip
}

// Position is where a truck was at a moment of a trip.
type Position struct {
	Lat, Lng float64
	// Accuracy is in metres, Speed in km/h and Battery in percent. Each is nil when the
	// phone didn't say.
	Accuracy, Speed *float64
	Battery         *int
	At              time.Time
}

// Gap is where a trail has a hole: the phone sent nothing for a while (the app was
// closed, or there was no signal) and the truck moved meanwhile. The map draws it as a
// dashed line, not as a road driven.
type Gap struct {
	// At is the index of the first position after it.
	At      int
	Silence time.Duration
}

// A gap is a silence longer than the slowest that the app reports (every 15 minutes,
// saving battery) over which the truck moved more than 2 km.
const (
	gapSilence = 20 * time.Minute
	gapMoved   = 2000.0
)

// Gaps are the holes in a trail.
func Gaps(trail []Position) []Gap {
	var gaps []Gap
	for i := 1; i < len(trail); i++ {
		was, is := trail[i-1], trail[i]
		silence := is.At.Sub(was.At)
		if silence > gapSilence && geo.DistanceMeters(was.Lat, was.Lng, is.Lat, is.Lng) > gapMoved {
			gaps = append(gaps, Gap{At: i, Silence: silence})
		}
	}
	return gaps
}
