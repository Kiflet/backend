package http

import (
	"context"
	"errors"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/versions"
)

// ChangeShipmentStatus moves a load on for its driver, who told the office by
// phone.
func (h *Handler) ChangeShipmentStatus(
	ctx context.Context, r api.ChangeShipmentStatusRequestObject,
) (api.ChangeShipmentStatusResponseObject, error) {
	by := identity.ActorFrom(ctx)
	found, err := h.bookings.Find(ctx, by.TenantID, r.Ref)
	if err != nil {
		return nil, err
	}
	if !domain.IsValidStatus(r.Body.Status) {
		return nil, apperror.Invalid("status", "Choose what the shipment is doing now.")
	}
	expected := versions.Parse(database.OrZero(r.Params.IfMatch))
	sh, err := h.moves.Change(ctx, by, found.ID, expected, shipments.StatusChange{
		Status: r.Body.Status, Reason: database.OrZero(r.Body.Reason), Note: database.OrZero(r.Body.Note),
	})
	if errors.Is(err, shipments.ErrSameStatus) {
		err = nil // it is as asked
	}
	return h.changed(ctx, found.ID, sh, err)
}

// CancelShipment ends a load without a delivery.
func (h *Handler) CancelShipment(
	ctx context.Context, r api.CancelShipmentRequestObject,
) (api.CancelShipmentResponseObject, error) {
	by := identity.ActorFrom(ctx)
	found, err := h.bookings.Find(ctx, by.TenantID, r.Ref)
	if err != nil {
		return nil, err
	}
	expected := versions.Parse(database.OrZero(r.Params.IfMatch))
	sh, err := h.moves.Cancel(ctx, by, found.ID, expected, string(r.Body.Reason), database.OrZero(r.Body.Note))
	return h.changed(ctx, found.ID, sh, err)
}

// AddShipmentNote notes something about a load for the office, or writes it to the
// load's driver.
func (h *Handler) AddShipmentNote(
	ctx context.Context, r api.AddShipmentNoteRequestObject,
) (api.AddShipmentNoteResponseObject, error) {
	by := identity.ActorFrom(ctx)
	found, err := h.bookings.Find(ctx, by.TenantID, r.Ref)
	if err != nil {
		return nil, err
	}
	texted := false
	switch r.Body.To {
	case api.NewNoteToDriver:
		texted, err = h.notes.WriteToDriver(ctx, by, found.ID, r.Body.Text, database.OrZero(r.Body.Sms))
	case api.NewNoteToOffice:
		err = h.notes.Add(ctx, by, found.ID, r.Body.Text)
	default:
		err = apperror.Invalid("to", "Choose who it is for.")
	}
	if err != nil {
		return nil, err
	}
	return api.AddShipmentNote201JSONResponse{Texted: texted}, nil
}
