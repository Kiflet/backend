package http

import (
	"context"
	"fmt"
	"iter"
	"net/http"
	"time"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/spreadsheet"
)

// DownloadShipments is a file of every load that a filter finds (FR-031
// AC-031.5).
func (h *Handler) DownloadShipments(
	ctx context.Context, r api.DownloadShipmentsRequestObject,
) (api.DownloadShipmentsResponseObject, error) {
	p := r.Params
	filter, err := h.filterOf(api.GetShipmentBoardParams{
		Tab: p.Tab, Q: p.Q, Status: p.Status, Driver: p.Driver, Vehicle: p.Vehicle, Priority: p.Priority,
		Origin: p.Origin, Destination: p.Destination, From: p.From, To: p.To,
		Sort: (*api.GetShipmentBoardParamsSort)(p.Sort),
	})
	if err != nil {
		return nil, err
	}
	return loadsFile{
		loads: h.board.Every(ctx, identity.PrincipalFrom(ctx).TenantID, filter), made: h.now(), zone: h.zone,
	}, nil
}

// loadsFile is the file, whose loads are read as it is written.
type loadsFile struct {
	loads iter.Seq2[app.Listed, error]
	made  time.Time
	zone  *time.Location
}

// VisitDownloadShipmentsResponse writes it. It says nothing of being kept, as it
// never has.
func (f loadsFile) VisitDownloadShipmentsResponse(w http.ResponseWriter) error {
	w.Header().Del("Cache-Control")
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="shipments-%s.csv"`,
		f.made.In(f.zone).Format(time.DateOnly)))
	if err := f.write(w); err != nil {
		return apihttp.Unfinished(fmt.Errorf("a file of the loads: %w", err))
	}
	return nil
}

func (f loadsFile) write(w http.ResponseWriter) error {
	file, err := spreadsheet.New(w, "Tracking number", "Status", "Priority", "Created",
		"Customer", "Customer phone", "Receiver", "Receiver phone",
		"Origin", "Origin address", "Destination", "Destination address", "Driver", "Vehicle",
		"Cargo", "Pieces", "Weight (kg)", "Value (ETB)", "ETA", "Picked up", "Delivered", "On time")
	if err != nil {
		return err
	}
	for l, err := range f.loads {
		if err != nil {
			return err
		}
		if err := file.Row(f.row(l)...); err != nil {
			return err
		}
	}
	return file.Close()
}

func (f loadsFile) row(l app.Listed) []string {
	return []string{
		l.TrackingNumber, domain.StatusLabel(l.Status), l.Priority, f.at(&l.CreatedAt),
		spreadsheet.Text(l.CustomerName), l.CustomerPhone,
		spreadsheet.Text(database.OrZero(l.ConsigneeName)), database.OrZero(l.ConsigneePhone),
		database.OrZero(l.OriginCity), spreadsheet.Text(l.OriginAddress),
		database.OrZero(l.DestinationCity), spreadsheet.Text(l.DestinationAddress),
		spreadsheet.Text(l.Driver), l.Plate,
		spreadsheet.Text(database.OrZero(l.CargoDescription)),
		spreadsheet.Text(shipments.PiecesText(l.CargoPieces, l.CargoUnit)),
		spreadsheet.Number(database.OrZero(l.CargoWeight)), spreadsheet.Number(database.OrZero(l.CargoValue)),
		f.at(l.EstimatedDelivery), f.at(l.PickedUpAt), f.at(l.ActualDelivery), onTime(l),
	}
}

// at is a time as the file has it, where the companies are.
func (f loadsFile) at(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.In(f.zone).Format("2006-01-02 15:04")
}

// onTime is empty for a load that isn't delivered, or was due at no time.
func onTime(l app.Listed) string {
	switch {
	case l.ActualDelivery == nil || l.EstimatedDelivery == nil:
		return ""
	case l.ActualDelivery.After(*l.EstimatedDelivery):
		return "no"
	default:
		return "yes"
	}
}
