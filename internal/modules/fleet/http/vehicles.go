package http

import (
	"context"
	"errors"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/fleet/app"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/platform/versions"
)

// ListVehicles is the vehicles page.
func (h *Handler) ListVehicles(
	ctx context.Context, r api.ListVehiclesRequestObject,
) (api.ListVehiclesResponseObject, error) {
	tab, err := apihttp.Tab(r.Params.Tab, domain.Tabs())
	if err != nil {
		return nil, err
	}
	caller := identity.PrincipalFrom(ctx)
	list, err := h.vehicles.List(ctx, caller.TenantID, tab, valueOf(r.Params.Q))
	if err != nil {
		return nil, err
	}
	number, length := apihttp.Page(r.Params.Page, r.Params.PerPage)
	out := api.ListVehicles200JSONResponse{
		Tabs:       apihttp.Tabs(text.KindVehicleGroup, domain.Tabs(), list.Count),
		CapacityKg: list.CapacityKg,
		PapersDue:  papersDue(list.PapersDue),
		Vehicles:   []api.VehicleRow{},
		Page:       number,
		PerPage:    length,
		Total:      len(list.Shown),
		Actions:    []string{},
	}
	for _, v := range apihttp.OnPage(list.Shown, number, length) {
		out.Vehicles = append(out.Vehicles, h.row(v, caller))
	}
	if caller.CanManageFleet() && !h.readOnly(caller) {
		out.Actions = append(out.Actions, "add_vehicle")
	}
	return out, nil
}

// GetVehicleOptions is what the form for a vehicle offers.
func (h *Handler) GetVehicleOptions(
	context.Context, api.GetVehicleOptionsRequestObject,
) (api.GetVehicleOptionsResponseObject, error) {
	return api.GetVehicleOptions200JSONResponse{
		Types: apihttp.Codes(text.KindVehicleType, domain.VehicleTypes),
	}, nil
}

// GetVehicle is a vehicle's page.
func (h *Handler) GetVehicle(
	ctx context.Context, r api.GetVehicleRequestObject,
) (api.GetVehicleResponseObject, error) {
	detail, tag, err := h.vehicle(ctx, r.Id)
	if err != nil {
		return nil, err
	}
	return api.GetVehicle200JSONResponse{
		Body: detail, Headers: api.GetVehicle200ResponseHeaders{ETag: &tag},
	}, nil
}

// CreateVehicle registers a vehicle, and answers with its page.
func (h *Handler) CreateVehicle(
	ctx context.Context, r api.CreateVehicleRequestObject,
) (api.CreateVehicleResponseObject, error) {
	added, err := h.vehicles.Create(ctx, identity.ActorFrom(ctx), domain.Details{
		Plate:         r.Body.Plate,
		Type:          valueOf(r.Body.Type),
		CapacityKg:    valueOf(r.Body.CapacityKg),
		InService:     true,
		InsuredUntil:  valueOf(r.Body.InsuranceExpiresOn),
		InspectionDue: valueOf(r.Body.InspectionDueOn),
	})
	if err != nil {
		return nil, err
	}
	detail, tag, err := h.vehicle(ctx, added.ID)
	if err != nil {
		return nil, err
	}
	at := "/api/v1/vehicles/" + added.ID.String()
	return api.CreateVehicle201JSONResponse{
		Body: detail, Headers: api.CreateVehicle201ResponseHeaders{ETag: &tag, Location: &at},
	}, nil
}

// UpdateVehicle changes a vehicle, and answers with its page.
func (h *Handler) UpdateVehicle(
	ctx context.Context, r api.UpdateVehicleRequestObject,
) (api.UpdateVehicleResponseObject, error) {
	err := h.vehicles.Update(ctx, identity.ActorFrom(ctx), app.VehicleChange{
		ID:       r.Id,
		Expected: versions.Parse(valueOf(r.Params.IfMatch)),
		Apply:    func(d *domain.Details) { apply(*r.Body, d) },
	})
	if errors.Is(err, versions.ErrMismatch) {
		return h.changedSince(ctx, r.Id)
	}
	if err != nil {
		return nil, err
	}
	detail, tag, err := h.vehicle(ctx, r.Id)
	if err != nil {
		return nil, err
	}
	return api.UpdateVehicle200JSONResponse{
		Body: detail, Headers: api.UpdateVehicle200ResponseHeaders{ETag: &tag},
	}, nil
}

// changedSince answers a change made from a copy that is no longer current,
// with the vehicle as it is now.
func (h *Handler) changedSince(ctx context.Context, id uuid.UUID) (api.UpdateVehicleResponseObject, error) {
	detail, tag, err := h.vehicle(ctx, id)
	if err != nil {
		return nil, err
	}
	var out api.UpdateVehicle412JSONResponse
	out.Body.Error, out.Body.Current, out.Headers.ETag = apihttp.Mismatch(ctx).Error, detail, &tag
	return out, nil
}

// apply makes a change to the details of a vehicle: a field left out stays as
// it is, and null clears it.
func apply(c api.VehicleChange, to *domain.Details) {
	if c.Plate != nil {
		to.Plate = *c.Plate
	}
	if c.InService != nil {
		to.InService = *c.InService
	}
	c.Type.Apply(&to.Type)
	c.CapacityKg.Apply(&to.CapacityKg)
	c.InsuranceExpiresOn.Apply(&to.InsuredUntil)
	c.InspectionDueOn.Apply(&to.InspectionDue)
}

// vehicle is a vehicle's page as the API answers with it, and its ETag.
func (h *Handler) vehicle(ctx context.Context, id uuid.UUID) (api.VehicleDetail, string, error) {
	caller := identity.PrincipalFrom(ctx)
	page, err := h.vehicles.Page(ctx, caller.TenantID, id)
	if err != nil {
		return api.VehicleDetail{}, "", err
	}
	return h.detail(page, caller), versions.Tag(page.Version), nil
}
