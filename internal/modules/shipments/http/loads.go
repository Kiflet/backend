package http

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// page is a page of loads, each as every operation of a company's own systems has
// one.
type page struct {
	Data    []shipments.JSON `json:"data"`
	Page    int              `json:"page"`
	PerPage int              `json:"per_page"`
	Total   int              `json:"total"`
}

// VisitListShipmentsResponse writes it.
func (p page) VisitListShipmentsResponse(w http.ResponseWriter) error {
	apihttp.WriteJSON(w, http.StatusOK, p)
	return nil
}

// ListShipments is the plain list of loads, for a company's own systems.
func (h *Handler) ListShipments(
	ctx context.Context, r api.ListShipmentsRequestObject,
) (api.ListShipmentsResponseObject, error) {
	filter, err := plainFilterOf(r.Params)
	if err != nil {
		return nil, err
	}
	number, length := apihttp.Page(r.Params.Page, r.Params.PerPage)
	found, total, err := h.board.List(ctx, identity.ActorFrom(ctx).TenantID, filter, number, length)
	if err != nil {
		return nil, err
	}
	out := page{Data: make([]shipments.JSON, len(found)), Page: number, PerPage: length, Total: total}
	for i, l := range found {
		out.Data[i] = shipments.AsJSON(l.Shipment, h.site, apihttp.Language(ctx))
	}
	return out, nil
}

// plainFilterOf is what a request narrows the plain list by. As for the office's
// list, one it can't read is refused.
func plainFilterOf(p api.ListShipmentsParams) (app.Filter, error) {
	f := app.Filter{
		Priority: string(database.OrZero(p.Priority)),
		Search:   database.OrZero(p.Q),
		Sort:     string(database.OrZero(p.Sort)),
	}
	if err := checkPriorityAndSort(f); err != nil {
		return f, err
	}
	if asked := database.OrZero(p.DriverId); asked != "" {
		id, err := uuid.Parse(asked)
		if err != nil {
			return f, apperror.Invalid("driver_id", "Write driver_id as the ID of one of your drivers.")
		}
		f.DriverID = id
	}
	if asked := database.OrZero(p.Status); asked != "" {
		f.Statuses = strings.Split(asked, ",")
	}
	err := checkStatuses(f.Statuses)
	if err != nil {
		return f, err
	}
	if f.From, err = momentOf("created_from", p.CreatedFrom); err != nil {
		return f, err
	}
	f.Until, err = momentOf("created_to", p.CreatedTo)
	return f, err
}

// momentOf is a time as the API writes one, and nil for none.
func momentOf(field string, asked *string) (*time.Time, error) {
	if database.OrZero(asked) == "" {
		return nil, nil //nolint:nilnil // no time is what was asked for
	}
	at, err := time.Parse(time.RFC3339, *asked)
	if err != nil {
		return nil, apperror.Invalid(field, "Write "+field+" as 2026-11-20T08:00:00+03:00.")
	}
	return &at, nil
}
