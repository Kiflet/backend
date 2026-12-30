package http

import (
	"context"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/fleet/app"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
)

// ListDrivers is the company's drivers for its own systems, to assign loads to: those who
// are active, unless it asks for the others too.
func (h *Handler) ListDrivers(
	ctx context.Context, r api.ListDriversRequestObject,
) (api.ListDriversResponseObject, error) {
	everyone := r.Params.Active != nil && !*r.Params.Active
	list, err := h.directory.Find(ctx, identity.ActorFrom(ctx).TenantID, app.DriverFilter{
		ActiveOnly: !everyone, Search: database.OrZero(r.Params.Q),
	})
	if err != nil {
		return nil, err
	}
	out := api.ListDrivers200JSONResponse{Data: make([]api.Driver, len(list))}
	for i, d := range list {
		out.Data[i] = api.Driver{
			Id: d.ID, Name: d.Name, Phone: database.OrZero(d.Phone), Active: d.Active,
			ActiveShipments: int(d.Loads), LastSyncAt: apihttp.UTC(d.LastSyncAt()),
		}
		if d.Vehicle != nil {
			out.Data[i].VehiclePlate = d.Vehicle.Plate
		}
	}
	return out, nil
}
