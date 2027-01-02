package http

import (
	"context"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
)

// overviewAlerts is how many alerts the overview shows.
const overviewAlerts = 4

// GetOverview is what the office starts from: how its loads, its drivers and its alerts stand,
// each as its own module says it.
func (h *Handler) GetOverview(
	ctx context.Context, r api.GetOverviewRequestObject,
) (api.GetOverviewResponseObject, error) {
	caller := identity.PrincipalFrom(ctx)
	out := api.Overview{Setup: &api.OverviewSetup{DriverAppUrl: h.DriverApp}}
	if err := h.Loads.FillOverview(ctx, caller, database.OrZero(r.Params.Board), &out); err != nil {
		return nil, err
	}
	if err := h.Crew.FillOverview(ctx, caller, &out); err != nil {
		return nil, err
	}
	var err error
	if out.Alerts, out.OpenAlerts, err = h.Alerts.Newest(ctx, caller.TenantID, overviewAlerts); err != nil {
		return nil, err
	}
	if s := out.Setup; s.Vehicle && s.Driver && s.Shipment {
		out.Setup = nil // nothing is left to do
	}
	return api.GetOverview200JSONResponse(out), nil
}
