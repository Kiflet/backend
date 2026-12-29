package http

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/versions"
)

// AssignShipment gives a load to a driver, or takes it from the one who has it
// when it names none.
func (h *Handler) AssignShipment(
	ctx context.Context, r api.AssignShipmentRequestObject,
) (api.AssignShipmentResponseObject, error) {
	by := identity.ActorFrom(ctx)
	found, err := h.bookings.Find(ctx, by.TenantID, r.Ref)
	if err != nil {
		return nil, err
	}
	expected := versions.Parse(database.OrZero(r.Params.IfMatch))
	if database.OrZero(r.Body.DriverId) == "" {
		sh, err := h.assignments.Unassign(ctx, by, found.ID, expected)
		return h.changed(ctx, found.ID, sh, err)
	}
	sh, err := h.assignments.Assign(ctx, by, found.ID, expected, app.Crew{
		DriverID: *r.Body.DriverId, VehicleID: named(r.Body.VehicleId),
	})
	return h.changed(ctx, found.ID, sh, err)
}

// AssignShipments gives several loads to one driver, and says of each whether it
// was given.
func (h *Handler) AssignShipments(
	ctx context.Context, r api.AssignShipmentsRequestObject,
) (api.AssignShipmentsResponseObject, error) {
	crew := app.Crew{VehicleID: idText(database.OrZero(r.Body.VehicleId)), DriverID: idText(r.Body.DriverId)}
	given, err := h.assignments.AssignMany(ctx, identity.ActorFrom(ctx), r.Body.ShipmentIds, crew)
	if err != nil {
		return nil, err
	}
	out := api.AssignShipments200JSONResponse{Shipments: make([]api.AssignedOne, len(given))}
	for i, one := range given {
		out.Shipments[i] = api.AssignedOne{Id: one.ID, TrackingNumber: database.OrNull(one.TrackingNumber)}
		if one.Refused == nil {
			out.Assigned++
			continue
		}
		out.Shipments[i].Error = &api.AssignRefusal{Code: one.Refused.APICode(), Message: one.Refused.Message}
	}
	return out, nil
}

// ReopenShipment brings back a load that was cancelled by mistake.
func (h *Handler) ReopenShipment(
	ctx context.Context, r api.ReopenShipmentRequestObject,
) (api.ReopenShipmentResponseObject, error) {
	by := identity.ActorFrom(ctx)
	found, err := h.bookings.Find(ctx, by.TenantID, r.Ref)
	if err != nil {
		return nil, err
	}
	sh, err := h.assignments.Reopen(ctx, by, found.ID, versions.Parse(database.OrZero(r.Params.IfMatch)))
	return h.changed(ctx, found.ID, sh, err)
}

func crewOf(driver, vehicle *string) app.Crew {
	return app.Crew{DriverID: named(driver), VehicleID: named(vehicle)}
}

// named is an ID as it was sent; a blank one names nobody.
func named(id *string) string {
	if id == nil || strings.TrimSpace(*id) == "" {
		return ""
	}
	return *id
}

// idText is an ID as text; empty for none.
func idText(id uuid.UUID) string {
	if id == uuid.Nil {
		return ""
	}
	return id.String()
}
