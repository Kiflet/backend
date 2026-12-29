package domain

import (
	"math"
	"time"

	"github.com/kiflet/backend/internal/platform/geo"
)

// Arrival is when a load that leaves at a time is expected: by the hours that
// the company's own trips on the route took, when there are enough of them, and
// by the distance otherwise.
func Arrival(from, to Location, hours []float64, leaving time.Time) time.Time {
	return leaving.Add(geo.EstimateTransit(from.Lat, from.Lng, to.Lat, to.Lng, hours)).Truncate(time.Minute)
}

// Estimate is how far and how long a trip is.
type Estimate struct {
	RoadKM          float64
	Hours           float64
	Leaves, Arrives time.Time
	// FromHistory is whether the time is of the company's own trips on this
	// route, rather than of the distance.
	FromHistory bool
}

// EstimateTrip is the estimate of a trip between two towns. hours are what the
// company's own trips took.
func EstimateTrip(from, to geo.Place, hours []float64, leaving time.Time) Estimate {
	took := geo.EstimateTransit(from.Lat, from.Lng, to.Lat, to.Lng, hours)
	return Estimate{
		RoadKM:      math.Round(geo.RoadKM(from.Lat, from.Lng, to.Lat, to.Lng)),
		Hours:       math.Round(took.Hours()*10) / 10,
		Leaves:      leaving,
		Arrives:     leaving.Add(took).Truncate(time.Minute),
		FromHistory: len(hours) >= geo.MinHistorySamples,
	}
}
