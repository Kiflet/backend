package web

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
)

// progress says how far along its route each of the rows is, by shipment ID.
func (s *Server) progress(ctx context.Context, tenantID uuid.UUID, rows []db.ListShipmentsRow) (map[string]*int, error) {
	drivers, err := s.svc.Tracking.Drivers(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	return progressFrom(drivers, rows), nil
}

func progressFrom(drivers []service.DriverPin, rows []db.ListShipmentsRow) map[string]*int {
	positions := service.PinsByDriver(drivers)
	out := make(map[string]*int, len(rows))
	for _, row := range rows {
		var pos *service.DriverPin
		if row.Shipment.DriverID != nil {
			pos = positions[database.OrZero(row.Shipment.DriverID).String()]
		}
		out[row.Shipment.ID.String()] = service.Progress(shipments.Shipment(row.Shipment), pos)
	}
	return out
}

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

// tripStep is one stage of a shipment in the progress strip at the top of
// its page.
type tripStep struct {
	// Code is the status that begins the stage.
	Code    string
	Label   string
	At      time.Time
	Done    bool
	Current bool
}

// tripView sums up where a load is: the stages it has passed, how far it has
// left and what the driver's phone last said.
type tripView struct {
	Steps    []tripStep
	BookedBy string
	Progress *int
	// KmTotal is the straight-line distance from origin to destination,
	// KmLeft from the last position (or the origin, before the trip) to it.
	KmTotal, KmLeft float64
	HasKm           bool
	SpeedKPH        float64
	HasSpeed        bool
	Battery         *int32
	LastAt          time.Time
	// Active: a driver has the load and it isn't delivered, so where their
	// phone was last heard from means something. Fresh: that was in the
	// last half hour, recent enough to show the speed.
	Active, Fresh bool
	Near          string
	NearKm        float64
}

// tripStage is how far along the stages a status is; -1 for cancelled.
func tripStage(status string) int {
	switch status {
	case model.StatusPending:
		return 0
	case model.StatusAssigned:
		return 1
	case model.StatusInTransit, model.StatusDelayed, model.StatusIssue:
		return 2
	case model.StatusArrived:
		return 3
	case model.StatusDelivered:
		return 4
	}
	return -1
}

func tripFrom(d *service.ShipmentDetail) tripView {
	sh := d.Shipment
	var t tripView
	reached := map[string]time.Time{model.StatusPending: sh.CreatedAt}
	for i, e := range d.Events { // oldest first
		if i == 0 {
			t.BookedBy = e.ActorName
		}
		if e.ToStatus == nil {
			continue
		}
		to := *e.ToStatus
		if to == model.StatusDelayed || to == model.StatusIssue {
			to = model.StatusInTransit
		}
		if _, ok := reached[to]; !ok {
			reached[to] = e.CreatedAt
		}
	}
	if sh.PickedUpAt != nil {
		reached[model.StatusInTransit] = *sh.PickedUpAt
	}
	if sh.ActualDelivery != nil {
		reached[model.StatusDelivered] = *sh.ActualDelivery
	}
	stage := tripStage(sh.Status)
	for i, code := range domain.Stages {
		at, ok := reached[code]
		t.Steps = append(t.Steps, tripStep{
			Code: code, Label: text.Label(text.English, text.Office, text.KindStage, code), At: at,
			Done: ok && (stage < 0 || i <= stage), Current: i == stage && i < len(domain.Stages)-1,
		})
	}

	var pos *service.DriverPin
	if n := len(d.Route); n > 0 {
		last := d.Route[n-1]
		pos = &service.DriverPin{Lat: last.Latitude, Lng: last.Longitude, At: last.RecordedAt}
		t.LastAt = last.RecordedAt
		if b := last.BatteryLevel; b != nil {
			level := int32(*b)
			t.Battery = &level
		}
		if last.SpeedKph != nil {
			t.SpeedKPH, t.HasSpeed = toFloat(last.SpeedKph), true
		}
		place, m := geo.Nearest(last.Latitude, last.Longitude)
		t.Near, t.NearKm = place.Name, m/1000
	}
	t.Active = stage >= 1 && stage <= 3
	t.Fresh = t.Active && !t.LastAt.IsZero() && time.Since(t.LastAt) < 30*time.Minute
	t.Progress = service.Progress(sh, pos)
	if sh.OriginLat != nil && sh.OriginLng != nil && sh.DestinationLat != nil && sh.DestinationLng != nil {
		t.KmTotal = geo.DistanceMeters(*sh.OriginLat, *sh.OriginLng, *sh.DestinationLat, *sh.DestinationLng) / 1000
		t.KmLeft, t.HasKm = t.KmTotal, t.KmTotal >= 1
		switch {
		case stage >= 3:
			t.KmLeft = 0
		case stage == 2 && pos != nil:
			t.KmLeft = min(t.KmTotal, geo.DistanceMeters(pos.Lat, pos.Lng, *sh.DestinationLat, *sh.DestinationLng)/1000)
		}
	}
	return t
}
