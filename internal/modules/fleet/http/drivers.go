package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/fleet/app"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/platform/versions"
)

// GetRoster is the drivers page.
func (h *Handler) GetRoster(ctx context.Context, r api.GetRosterRequestObject) (api.GetRosterResponseObject, error) {
	tab, err := apihttp.Tab(r.Params.Tab, domain.DriverTabs())
	if err != nil {
		return nil, err
	}
	caller := identity.PrincipalFrom(ctx)
	list, err := h.drivers.List(ctx, caller.TenantID, tab, valueOf(r.Params.Q))
	if err != nil {
		return nil, err
	}
	number, length := apihttp.Page(r.Params.Page, r.Params.PerPage)
	out := api.GetRoster200JSONResponse{
		Places:      placesOf(list.Places),
		Tabs:        apihttp.Tabs(text.KindDriverGroup, domain.DriverTabs(), list.Count),
		LicencesDue: h.onRoster(list.LicencesDue, caller),
		Drivers:     h.onRoster(apihttp.OnPage(list.Shown, number, length), caller),
		Page:        number,
		PerPage:     length,
		Total:       len(list.Shown),
		Actions:     []string{"message_drivers"},
	}
	if caller.CanManageFleet() && !h.readOnly(caller) {
		out.Actions = append(out.Actions, "add_driver")
	}
	return out, nil
}

// GetDriverOptions is what the form for a driver offers.
func (h *Handler) GetDriverOptions(
	ctx context.Context, _ api.GetDriverOptionsRequestObject,
) (api.GetDriverOptionsResponseObject, error) {
	offered, err := h.drivers.Options(ctx, identity.PrincipalFrom(ctx).TenantID)
	if err != nil {
		return nil, err
	}
	out := api.GetDriverOptions200JSONResponse{
		Places: placesOf(offered.Places), Vehicles: make([]api.VehicleOption, len(offered.Vehicles)),
	}
	for i, v := range offered.Vehicles {
		out.Vehicles[i] = api.VehicleOption{Id: v.ID, Plate: v.Plate, Type: typeOf(v.Vehicle)}
	}
	return out, nil
}

// GetDriver is a driver's page.
func (h *Handler) GetDriver(ctx context.Context, r api.GetDriverRequestObject) (api.GetDriverResponseObject, error) {
	detail, tag, err := h.driver(ctx, r.Id)
	if err != nil {
		return nil, err
	}
	return api.GetDriver200JSONResponse{Body: detail, Headers: api.GetDriver200ResponseHeaders{ETag: &tag}}, nil
}

// GetDriverReport is what a driver sent from the app's Help.
func (h *Handler) GetDriverReport(
	ctx context.Context, r api.GetDriverReportRequestObject,
) (api.GetDriverReportResponseObject, error) {
	report, err := h.drivers.Report(ctx, identity.PrincipalFrom(ctx).TenantID, r.Id, r.Report)
	if err != nil {
		return nil, err
	}
	return sentReport(report), nil
}

// sentReport is the answer with a report as the app wrote it.
type sentReport json.RawMessage

// VisitGetDriverReportResponse writes it.
func (o sentReport) VisitGetDriverReportResponse(w http.ResponseWriter) error {
	apihttp.WriteJSON(w, http.StatusOK, json.RawMessage(o))
	return nil
}

// CreateDriver adds a driver.
func (h *Handler) CreateDriver(
	ctx context.Context, r api.CreateDriverRequestObject,
) (api.CreateDriverResponseObject, error) {
	added, err := h.drivers.Add(ctx, identity.ActorFrom(ctx), app.DriverDetails{
		Name: r.Body.FullName, Phone: r.Body.Phone,
		VehicleID: valueOf(r.Body.VehicleId), LicenceUntil: valueOf(r.Body.LicenceExpiresOn),
	})
	if err != nil {
		return nil, err
	}
	return addedDriver{api.PersonAdded{Id: added.ID, Name: added.Name, Credential: h.pin(added)}}, nil
}

// addedDriver is the answer with a driver just added and how they sign in.
// Their PIN is shown this once, so what a replay is answered with, which is kept
// for a day, is without it.
type addedDriver struct{ api.PersonAdded }

// VisitCreateDriverResponse writes it.
func (o addedDriver) VisitCreateDriverResponse(w http.ResponseWriter) error {
	kept := o.PersonAdded
	kept.Credential.Value = nil
	apihttp.KeepForReplays(w, kept)
	w.Header().Set("Location", "/api/v1/drivers/"+o.Id.String())
	apihttp.WriteJSON(w, http.StatusCreated, o.PersonAdded)
	return nil
}

// UpdateDriver changes a driver, and answers with their page.
func (h *Handler) UpdateDriver(
	ctx context.Context, r api.UpdateDriverRequestObject,
) (api.UpdateDriverResponseObject, error) {
	err := h.drivers.Change(ctx, identity.ActorFrom(ctx), app.DriverChange{
		ID:       r.Id,
		Expected: versions.Parse(valueOf(r.Params.IfMatch)),
		Apply:    func(d *app.DriverDetails) { applyToDriver(*r.Body, d) },
	})
	old := errors.Is(err, versions.ErrMismatch)
	if err != nil && !old {
		return nil, err
	}
	detail, tag, err := h.driver(ctx, r.Id)
	if err != nil {
		return nil, err
	}
	if old {
		// Made from a copy that is no longer current: here is the one that is.
		var out api.UpdateDriver412JSONResponse
		out.Body.Error, out.Body.Current, out.Headers.ETag = apihttp.Mismatch(ctx).Error, detail, &tag
		return out, nil
	}
	return api.UpdateDriver200JSONResponse{Body: detail, Headers: api.UpdateDriver200ResponseHeaders{ETag: &tag}}, nil
}

// applyToDriver makes a change to the details of a driver: a field left out
// stays as it is, and null clears it.
func applyToDriver(c api.DriverChange, to *app.DriverDetails) {
	if c.FullName != nil {
		to.Name = *c.FullName
	}
	if c.Phone != nil {
		to.Phone = *c.Phone
	}
	c.VehicleId.Apply(&to.VehicleID)
	c.LicenceExpiresOn.Apply(&to.LicenceUntil)
}

// SetDriverActive deactivates a driver, or lets them back in.
func (h *Handler) SetDriverActive(
	ctx context.Context, r api.SetDriverActiveRequestObject,
) (api.SetDriverActiveResponseObject, error) {
	by := identity.ActorFrom(ctx)
	if _, err := h.drivers.Driver(ctx, by.TenantID, r.Id); err != nil {
		return nil, err
	}
	active := r.Body.Active.Value
	if active == nil {
		return nil, apperror.Invalid("active", "Say whether they can sign in: true or false.")
	}
	if err := h.drivers.SetActive(ctx, by, r.Id, *active); err != nil {
		return nil, err
	}
	detail, tag, err := h.driver(ctx, r.Id)
	if err != nil {
		return nil, err
	}
	return api.SetDriverActive200JSONResponse{
		Body: detail, Headers: api.SetDriverActive200ResponseHeaders{ETag: &tag},
	}, nil
}

// ResetDriverPin gives a driver a PIN to sign in with once.
func (h *Handler) ResetDriverPin(
	ctx context.Context, r api.ResetDriverPinRequestObject,
) (api.ResetDriverPinResponseObject, error) {
	given, err := h.drivers.ResetPIN(ctx, identity.ActorFrom(ctx), r.Id)
	if err != nil {
		return nil, err
	}
	return api.ResetDriverPin200JSONResponse(h.pin(given)), nil
}

// AnonymiseDriver removes the details of a driver who left.
func (h *Handler) AnonymiseDriver(
	ctx context.Context, r api.AnonymiseDriverRequestObject,
) (api.AnonymiseDriverResponseObject, error) {
	if err := h.drivers.RemoveDetails(ctx, identity.ActorFrom(ctx), r.Id); err != nil {
		return nil, err
	}
	detail, tag, err := h.driver(ctx, r.Id)
	if err != nil {
		return nil, err
	}
	return api.AnonymiseDriver200JSONResponse{
		Body: detail, Headers: api.AnonymiseDriver200ResponseHeaders{ETag: &tag},
	}, nil
}

// driver is a driver's page as the API answers with it, and its ETag.
func (h *Handler) driver(ctx context.Context, id uuid.UUID) (api.DriverDetail, string, error) {
	caller := identity.PrincipalFrom(ctx)
	page, err := h.drivers.Page(ctx, caller.TenantID, id)
	if err != nil {
		return api.DriverDetail{}, "", err
	}
	return h.driverDetail(page, caller), versions.Tag(page.Version), nil
}
