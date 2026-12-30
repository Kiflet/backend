package http

import (
	"context"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/tracking/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/platform/text"
)

// GetFleetMap is where a company's trucks and loads are.
func (h *Handler) GetFleetMap(
	ctx context.Context, _ api.GetFleetMapRequestObject,
) (api.GetFleetMapResponseObject, error) {
	fleet, err := h.fleet.Fleet(ctx, identity.ActorFrom(ctx).TenantID)
	if err != nil {
		return nil, err
	}
	out := api.GetFleetMap200JSONResponse{
		Drivers: make([]api.MapDriver, len(fleet.Drivers)), Shipments: make([]api.MapShipment, len(fleet.Loads)),
		Center: centerOn(fleet.Home), Regions: regions(),
	}
	for i, d := range fleet.Drivers {
		out.Drivers[i] = api.MapDriver{
			Id: d.ID, Name: d.Name, Phone: database.OrNull(d.Phone), Lat: d.Lat, Lng: d.Lng, At: d.At.UTC(),
			SpeedKph: d.Speed, Battery: d.Battery, LastSyncAt: apihttp.UTC(d.SyncedAt),
			Connection: apihttp.Code(text.KindConnection, d.Connection(h.now())),
			Paused:     d.Paused, PowerSaving: d.PowerSaving, Region: d.Region(),
		}
	}
	for i, l := range fleet.Loads {
		out.Shipments[i] = h.mapLoad(l)
	}
	return out, nil
}

func (h *Handler) mapLoad(l domain.Load) api.MapShipment {
	out := api.MapShipment{
		Id: l.ID, TrackingNumber: l.TrackingNumber, Customer: l.Customer,
		Status: apihttp.Code(text.KindStatus, l.Status), Priority: apihttp.Code(text.KindPriority, l.Priority),
		Origin: mapPlace(l.From), Destination: mapPlace(l.To), Due: apihttp.UTC(l.Due), Late: l.Late(h.now()),
		Progress: l.Progress, Regions: l.Regions(),
	}
	if l.DriverID != nil {
		out.DriverId, out.DriverName = l.DriverID, &l.DriverName
	}
	return out
}

func mapPlace(p domain.Place) api.MapPlace {
	return api.MapPlace{Town: database.OrNull(p.Town), Lat: p.Lat, Lng: p.Lng}
}

// centerOn is where the map opens when there is nothing on it (AC-028.8): the company's
// town, or the whole country when we don't know it.
func centerOn(town string) api.MapCenter {
	if home, ok := geo.Lookup(town); ok {
		return api.MapCenter{Lat: home.Lat, Lng: home.Lng, Zoom: 8}
	}
	return api.MapCenter{Lat: 9.0, Lng: 39.5, Zoom: 6}
}

// regions are the ones that the map's filter offers (AC-028.5), each with its
// south-west and north-east corners.
func regions() []api.MapRegion {
	known := geo.Regions()
	out := make([]api.MapRegion, len(known))
	for i, r := range known {
		out[i] = api.MapRegion{Name: r.Name, Bounds: [][]float64{{r.South, r.West}, {r.North, r.East}}}
	}
	return out
}
