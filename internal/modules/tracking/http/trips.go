package http

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tracking/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/spreadsheet"
)

// listed is how many positions a load's page lists; the file has all of them.
const listed = 200

// GetShipmentTrail is the road that a load was driven, for the map.
func (h *Handler) GetShipmentTrail(
	ctx context.Context, r api.GetShipmentTrailRequestObject,
) (api.GetShipmentTrailResponseObject, error) {
	trail, capped, err := h.trail(ctx, r.Ref)
	if err != nil {
		return nil, err
	}
	gaps := domain.Gaps(trail)
	out := api.GetShipmentTrail200JSONResponse{
		Points: make([][]float64, len(trail)), Gaps: make([]api.TrailGap, len(gaps)), Capped: capped,
	}
	for i, p := range trail {
		out.Points[i] = []float64{p.Lat, p.Lng}
	}
	for i, g := range gaps {
		out.Gaps[i] = api.TrailGap{At: g.At, Minutes: int(g.Silence.Minutes())}
	}
	return out, nil
}

// ListShipmentPositions are the newest positions of a load's trip, the last one first.
func (h *Handler) ListShipmentPositions(
	ctx context.Context, r api.ListShipmentPositionsRequestObject,
) (api.ListShipmentPositionsResponseObject, error) {
	trail, capped, err := h.trail(ctx, r.Ref)
	if err != nil {
		return nil, err
	}
	newest := slices.Clone(trail[max(0, len(trail)-listed):])
	slices.Reverse(newest)
	out := api.ListShipmentPositions200JSONResponse{
		Positions: make([]api.TripPosition, len(newest)), Total: len(trail), Capped: capped,
	}
	for i, p := range newest {
		out.Positions[i] = api.TripPosition{
			At: p.At.UTC(), Lat: p.Lat, Lng: p.Lng, Battery: p.Battery,
			AccuracyM: tenth(p.Accuracy), SpeedKph: tenth(p.Speed),
		}
	}
	return out, nil
}

func (h *Handler) trail(ctx context.Context, ref string) (trail []domain.Position, capped bool, err error) {
	load, err := h.loads.Find(ctx, identity.ActorFrom(ctx).TenantID, ref)
	if err != nil {
		return nil, false, err
	}
	return h.trips.Trail(ctx, load)
}

// tenth is a measure to a tenth: it is kept as a float32, whose last digits mean
// nothing.
func tenth(v *float64) *float64 { return rounded(v, 10) }

// rounded is a measure to so many parts of one.
func rounded(v *float64, parts float64) *float64 {
	if v == nil {
		return nil
	}
	return new(math.Round(*v*parts) / parts)
}

// DownloadShipmentPositions is a file of every position of a load's trip (AC-030.7).
func (h *Handler) DownloadShipmentPositions(
	ctx context.Context, r api.DownloadShipmentPositionsRequestObject,
) (api.DownloadShipmentPositionsResponseObject, error) {
	load, err := h.loads.Find(ctx, identity.ActorFrom(ctx).TenantID, r.Ref)
	if err != nil {
		return nil, err
	}
	trail, err := h.trips.Every(ctx, load)
	if err != nil {
		return nil, err
	}
	return positionsFile{load: load, trail: trail, zone: h.zone}, nil
}

// positionsFile is the file.
type positionsFile struct {
	load  shipments.Shipment
	trail []domain.Position
	zone  *time.Location
}

// VisitDownloadShipmentPositionsResponse writes it. It says nothing of being kept, as it
// never has.
func (f positionsFile) VisitDownloadShipmentPositionsResponse(w http.ResponseWriter) error {
	w.Header().Del("Cache-Control")
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf(`attachment; filename="%s-locations.csv"`, f.load.TrackingNumber))
	if err := f.write(w); err != nil {
		return apihttp.Unfinished(fmt.Errorf("a file of positions: %w", err))
	}
	return nil
}

func (f positionsFile) write(w http.ResponseWriter) error {
	file, err := spreadsheet.New(w,
		"Recorded", "Latitude", "Longitude", "Accuracy (m)", "Speed (km/h)", "Battery (%)", "Kind")
	if err != nil {
		return err
	}
	for _, p := range f.trail {
		battery := ""
		if p.Battery != nil {
			battery = strconv.Itoa(*p.Battery)
		}
		if err := file.Row(p.At.In(f.zone).Format(time.DateTime),
			strconv.FormatFloat(p.Lat, 'f', 6, 64), strconv.FormatFloat(p.Lng, 'f', 6, 64),
			spreadsheet.Number(database.OrZero(rounded(p.Accuracy, 100))),
			spreadsheet.Number(database.OrZero(rounded(p.Speed, 100))),
			battery, "gps_ping"); err != nil {
			return err
		}
	}
	return file.Close()
}
