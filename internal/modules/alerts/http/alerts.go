package http

import (
	"context"
	"slices"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/alerts/app"
	"github.com/kiflet/backend/internal/modules/alerts/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
)

// ListAlerts is a page of the company's alerts, with what its filters offer.
func (h *Handler) ListAlerts(
	ctx context.Context, r api.ListAlertsRequestObject,
) (api.ListAlertsResponseObject, error) {
	tab, err := apihttp.Tab(r.Params.Tab, domain.Tabs)
	if err != nil {
		return nil, err
	}
	asked := app.Asked{Tab: tab}
	if asked.Type, err = oneOf("type", r.Params.Type, domain.Types); err != nil {
		return nil, err
	}
	if asked.Severity, err = oneOf("severity", r.Params.Severity, domain.Severities); err != nil {
		return nil, err
	}
	asked.Number, asked.Length = apihttp.Page(r.Params.Page, r.Params.PerPage)
	page, err := h.inbox.Page(ctx, identity.PrincipalFrom(ctx).TenantID, asked)
	if err != nil {
		return nil, err
	}
	return api.ListAlerts200JSONResponse{
		Alerts: alertsOf(page.Alerts), Tabs: apihttp.Tabs(text.KindAlertTab, domain.Tabs, page.Counts),
		Page: asked.Number, PerPage: asked.Length, Total: page.Counts[tab],
		Types:      apihttp.Codes(text.KindAlert, domain.Types),
		Severities: apihttp.Codes(text.KindSeverity, domain.Severities),
	}, nil
}

// oneOf is the code that a filter asks for, one of those it offers; empty for all.
func oneOf(filter string, asked *string, codes []string) (string, error) {
	code := database.OrZero(asked)
	if code != "" && !slices.Contains(codes, code) {
		return "", apperror.Invalid(filter, "There are no alerts of that "+filter+".")
	}
	return code, nil
}

// Newest are the newest of a company's open alerts, for the overview, and how many are open.
func (h *Handler) Newest(ctx context.Context, tenantID uuid.UUID, most int) ([]api.Alert, int, error) {
	alerts, open, err := h.inbox.Open(ctx, tenantID, most)
	if err != nil {
		return nil, 0, err
	}
	return alertsOf(alerts), open, nil
}

func alertsOf(alerts []domain.Listed) []api.Alert {
	out := make([]api.Alert, len(alerts))
	for i, a := range alerts {
		out[i] = alertOf(a)
	}
	return out
}

func alertOf(a domain.Listed) api.Alert {
	out := api.Alert{
		Id: a.ID, Type: apihttp.Code(text.KindAlert, a.Type), Severity: apihttp.Code(text.KindSeverity, a.Severity),
		Message: a.Message, At: a.At.UTC(), Actions: []string{},
	}
	if l := a.Load; l != nil {
		out.Shipment = &api.AlertShipment{Id: l.ID, TrackingNumber: l.TrackingNumber, Destination: l.Destination}
	}
	if d := a.Driver; d != nil {
		out.Driver = &api.AlertDriver{Id: d.ID, Name: d.Name, Phone: d.Phone}
	}
	if v := a.Vehicle; v != nil {
		out.Vehicle = &api.VehicleRef{Id: v.ID, Plate: v.Plate}
	}
	if c := a.Customer(); c != nil {
		out.Customer = &api.Party{Name: c.Name, Phone: c.Phone}
	}
	if end := a.Resolved; end != nil {
		out.Resolved = &api.AlertResolution{At: end.At.UTC(), By: end.By, Note: end.Note}
	} else {
		out.Actions = append(out.Actions, "resolve")
	}
	return out
}

// MarkAlertsRead clears the caller's own count of new alerts.
func (h *Handler) MarkAlertsRead(
	ctx context.Context, _ api.MarkAlertsReadRequestObject,
) (api.MarkAlertsReadResponseObject, error) {
	if err := h.inbox.MarkSeen(ctx, identity.ActorFrom(ctx)); err != nil {
		return nil, err
	}
	return api.MarkAlertsRead200JSONResponse{OKJSONResponse: api.OKJSONResponse{Ok: true}}, nil
}

// ResolveAlert closes an alert, with a note of what was done.
func (h *Handler) ResolveAlert(
	ctx context.Context, r api.ResolveAlertRequestObject,
) (api.ResolveAlertResponseObject, error) {
	if err := h.inbox.Resolve(ctx, identity.ActorFrom(ctx), r.Id, database.OrZero(r.Body.Note)); err != nil {
		return nil, err
	}
	return api.ResolveAlert200JSONResponse{OKJSONResponse: api.OKJSONResponse{Ok: true}}, nil
}
