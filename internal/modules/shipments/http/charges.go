package http

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
)

// ListShipmentCharges is what a load's customer is charged.
func (h *Handler) ListShipmentCharges(
	ctx context.Context, r api.ListShipmentChargesRequestObject,
) (api.ListShipmentChargesResponseObject, error) {
	tenantID := identity.ActorFrom(ctx).TenantID
	found, err := h.bookings.Find(ctx, tenantID, r.Ref)
	if err != nil {
		return nil, err
	}
	charges, err := h.chargesOf(ctx, tenantID, found.ID)
	if err != nil {
		return nil, err
	}
	return api.ListShipmentCharges200JSONResponse(charges), nil
}

// chargesOf are a load's charges as they are now, and their total.
func (h *Handler) chargesOf(ctx context.Context, tenantID, load uuid.UUID) (api.ShipmentCharges, error) {
	charges, total, err := h.papers.Charges(ctx, tenantID, load)
	if err != nil {
		return api.ShipmentCharges{}, err
	}
	out := api.ShipmentCharges{Charges: make([]api.ShipmentCharge, len(charges)), TotalSantim: total}
	for i, c := range charges {
		out.Charges[i] = api.ShipmentCharge{
			Id: c.ID, Description: c.Description, AmountSantim: c.Santim, AddedAt: c.AddedAt.UTC(),
		}
	}
	return out, nil
}

// AddShipmentCharge adds a charge to a load, or a discount.
func (h *Handler) AddShipmentCharge(
	ctx context.Context, r api.AddShipmentChargeRequestObject,
) (api.AddShipmentChargeResponseObject, error) {
	by := identity.ActorFrom(ctx)
	found, err := h.bookings.Find(ctx, by.TenantID, r.Ref)
	if err != nil {
		return nil, err
	}
	if err := h.papers.AddCharge(ctx, by, found.ID, r.Body.Description, r.Body.AmountSantim); err != nil {
		return nil, err
	}
	charges, err := h.chargesOf(ctx, by.TenantID, found.ID)
	if err != nil {
		return nil, err
	}
	return api.AddShipmentCharge201JSONResponse(charges), nil
}

// DeleteShipmentCharge removes a charge from a load.
func (h *Handler) DeleteShipmentCharge(
	ctx context.Context, r api.DeleteShipmentChargeRequestObject,
) (api.DeleteShipmentChargeResponseObject, error) {
	by := identity.ActorFrom(ctx)
	found, err := h.bookings.Find(ctx, by.TenantID, r.Ref)
	if err != nil {
		return nil, err
	}
	id, err := partOf(r.Charge, "Charge not found.")
	if err != nil {
		return nil, err
	}
	if err := h.papers.RemoveCharge(ctx, by, found.ID, id); err != nil {
		return nil, err
	}
	return api.DeleteShipmentCharge200JSONResponse{OKJSONResponse: api.OKJSONResponse{Ok: true}}, nil
}
