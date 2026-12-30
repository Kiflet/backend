package domain

import "github.com/kiflet/backend/internal/platform/geo"

// Place is a position on the map.
type Place struct{ Lat, Lng float64 }

// PlaceOf is a position whose parts may be missing: nil unless both are there. A
// phone that didn't know where it was has said 0,0, which is in the Gulf of Guinea
// and never a delivery here.
func PlaceOf(lat, lng *float64) *Place {
	if lat == nil || lng == nil || *lat == 0 && *lng == 0 {
		return nil
	}
	return &Place{Lat: *lat, Lng: *lng}
}

// Where is how the place that a delivery was recorded at compares with where the
// load was going (FR-022).
type Where struct {
	// Known says whether the phone knew where it was.
	Known bool
	// Verified says that it was at the destination, as near as that is known.
	Verified bool
	// Distance is how far from the destination it was, in metres; nil when either
	// isn't known.
	Distance *float64
}

// Compare says how the place that a delivery was recorded at compares with the
// load's destination; either may be nil. precise says that the destination was put on
// the map, and isn't only the middle of its town.
func Compare(at, destination *Place, precise bool) Where {
	if at == nil || destination == nil {
		return Where{Known: at != nil}
	}
	away := geo.DistanceMeters(at.Lat, at.Lng, destination.Lat, destination.Lng)
	return Where{Known: true, Verified: away <= geo.DeliveryTolerance(precise), Distance: &away}
}
