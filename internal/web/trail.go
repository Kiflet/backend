package web

import (
	"time"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/platform/geo"
)

// routeGap is where the trail has a hole: the phone sent nothing for a
// while (the app was closed, or no signal) and the truck moved meanwhile.
// The map draws the hole as a dashed line, not as road driven. At is the
// index of the first position after the hole.
type routeGap struct {
	At      int `json:"at"`
	Minutes int `json:"minutes"`
}

// A hole is a silence longer than the slowest the app reports (every 15
// minutes, saving battery) over which the truck moved more than 2 km.
const (
	gapSilence = 20 * time.Minute
	gapMoved   = 2000.0
)

// trail turns a shipment's positions into the map's line and its holes.
func trail(pts []db.ListShipmentRouteRow) ([][]float64, []routeGap) {
	route, gaps := make([][]float64, 0, len(pts)), []routeGap{}
	for i, pt := range pts {
		if i > 0 {
			prev := pts[i-1]
			silence := pt.RecordedAt.Sub(prev.RecordedAt)
			if silence > gapSilence && geo.DistanceMeters(prev.Latitude, prev.Longitude, pt.Latitude, pt.Longitude) > gapMoved {
				gaps = append(gaps, routeGap{At: i, Minutes: int(silence.Minutes())})
			}
		}
		route = append(route, []float64{pt.Latitude, pt.Longitude})
	}
	return route, gaps
}
