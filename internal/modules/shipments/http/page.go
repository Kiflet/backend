package http

import (
	"context"
	"net/http"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/platform/text"
)

// GetShipment is one load.
func (h *Handler) GetShipment(
	ctx context.Context, r api.GetShipmentRequestObject,
) (api.GetShipmentResponseObject, error) {
	found, err := h.bookings.Find(ctx, identity.ActorFrom(ctx).TenantID, r.Ref)
	if err != nil {
		return nil, err
	}
	return h.shipment(ctx, http.StatusOK, found), nil
}

// overview is what a load's page shows, with the load as every operation sends one.
type overview struct {
	api.ShipmentOverview
	Shipment shipments.JSON `json:"shipment"`
}

// GetShipmentOverview is what a load's page shows.
func (h *Handler) GetShipmentOverview(
	ctx context.Context, r api.GetShipmentOverviewRequestObject,
) (api.GetShipmentOverviewResponseObject, error) {
	found, err := h.bookings.Find(ctx, identity.ActorFrom(ctx).TenantID, r.Ref)
	if err != nil {
		return nil, err
	}
	whole, err := h.page.Whole(ctx, found)
	if err != nil {
		return nil, err
	}
	return answer{status: http.StatusOK, version: found.Version, body: overview{
		Shipment:         shipments.AsJSON(found, h.site, apihttp.Language(ctx)),
		ShipmentOverview: h.overviewOf(whole, h.readOnly(identity.PrincipalFrom(ctx))),
	}}, nil
}

func (h *Handler) overviewOf(w app.Whole, readOnly bool) api.ShipmentOverview {
	now := h.now()
	out := api.ShipmentOverview{
		StatusNote: w.StatusNote, StatusSince: apihttp.UTC(w.StatusChangedAt),
		OriginPinned: shipments.OriginPinned(w.Shipment), DestinationPinned: w.DestinationPrecise,
		DueByOffice: w.EtaManual, Late: domain.Late(w.Status, w.EstimatedDelivery, now),
		OnTime:           deliveredOnTime(w.Shipment),
		DetailsRemovedAt: apihttp.UTC(w.AnonymisedAt),
		Trip:             h.tripOf(w),
		ToReview:         make([]api.DeliveryProof, len(w.ToReview)),
		Actions:          actionsOn(w.Shipment, readOnly),
		Moves:            movesOf(w.Status),
		CancelReasons:    []api.CodeLabel{},
		QuickMessages:    domain.QuickMessages,
		EventCount:       len(w.History),
		DocumentCount:    w.Documents,
		ChargesSantim:    w.Charged,
	}
	if len(w.History) > 0 {
		out.BookedBy = w.History[0].ActorName
	}
	if w.CustomerConfirmedAt != nil {
		out.Confirmation = &api.ReceiptAnswer{At: w.CustomerConfirmedAt.UTC(), Problem: w.CustomerFeedback}
	}
	if d := w.Driver; d != nil {
		out.Driver = &api.TripDriver{
			Id: d.ID, Name: d.Name, Phone: d.Phone, LastSyncAt: apihttp.UTC(d.SyncedAt),
			Connection: apihttp.Code(text.KindConnection, driversync.ConnectionAt(d.SyncedAt, now)),
		}
	}
	if v := w.Vehicle; v != nil {
		out.Vehicle = &api.TripVehicle{Id: v.ID, Plate: v.Plate}
		if v.Type != "" {
			out.Vehicle.Type = new(apihttp.Code(text.KindVehicleType, v.Type))
		}
	}
	if w.Proof != nil {
		out.Proof = new(proofOf(w.ID, *w.Proof))
	}
	for i, p := range w.ToReview {
		out.ToReview[i] = proofToReview(w.ID, p, w.Proof == nil && w.AnonymisedAt == nil)
	}
	if domain.CanCancel(w.Status) {
		out.CancelReasons = apihttp.Codes(text.KindReason, domain.CancelReasonsFor(w.Status))
	}
	return out
}

// deliveredOnTime says whether a load was delivered by its due time; nil before it
// is, and without one.
func deliveredOnTime(sh shipments.Shipment) *bool {
	if sh.ActualDelivery == nil || sh.EstimatedDelivery == nil {
		return nil
	}
	return new(!sh.ActualDelivery.After(*sh.EstimatedDelivery))
}

// actionsOn are what the office may do to a load on its page: more than in a list,
// where nothing is written about it or kept with it.
func actionsOn(sh shipments.Shipment, readOnly bool) []string {
	forgotten := sh.AnonymisedAt != nil
	actions := domain.OfficeActions(sh.Status, domain.Standing{ReadOnly: readOnly, Forgotten: forgotten})
	if !domain.IsFinalStatus(sh.Status) {
		if sh.DriverID != nil {
			actions = append(actions, "message")
		}
		actions = append(actions, "note")
	}
	if readOnly {
		return actions
	}
	if !forgotten {
		actions = append(actions, "add_document")
	}
	return append(actions, "add_charge")
}

// movesOf are the statuses that the office may give a load for its driver.
func movesOf(status string) []api.StatusOption {
	found := domain.OfficeMoves(status)
	out := make([]api.StatusOption, len(found))
	for i, m := range found {
		out[i] = api.StatusOption{
			Status: m.To, Label: apihttp.Code(text.KindMove, m.Move.Move).Label,
			Reasons: apihttp.Codes(text.KindReason, m.Reasons), WithoutProof: m.To == domain.StatusDelivered,
		}
	}
	return out
}

// tripOf is where a load is: the stages it has passed, how far it has left, and
// where its driver's phone last was.
func (h *Handler) tripOf(w app.Whole) api.Trip {
	from, to := domain.PinAt(w.OriginLat, w.OriginLng), domain.PinAt(w.DestinationLat, w.DestinationLng)
	var at *domain.Pin
	if w.Seen != nil {
		at = &domain.Pin{Lat: w.Seen.Lat, Lng: w.Seen.Lng}
	}
	out := api.Trip{
		Stages:   []api.TripStage{},
		Progress: domain.Progress(w.Status, from, to, at),
		LastSeen: h.lastSeen(w),
		// How near to its destination a delivery counts as made there.
		ToleranceM: geo.DeliveryTolerance(w.DestinationPrecise),
	}
	for _, s := range w.Stages() {
		out.Stages = append(out.Stages, api.TripStage{
			Code: s.Code, Label: apihttp.Code(text.KindStage, s.Code).Label,
			At: apihttp.UTC(s.At), Done: s.Done, Current: s.Current,
		})
	}
	if way := domain.WayOf(w.Status, from, to, at); way != nil {
		out.TotalKm, out.LeftKm = &way.TotalKM, &way.LeftKM
	}
	return out
}

// lastSeen is where the load's driver was last seen, while they have it: nil
// before, and once it is delivered.
func (h *Handler) lastSeen(w app.Whole) *api.LastSeen {
	if w.Seen == nil || w.Status == domain.StatusPending || domain.IsFinalStatus(w.Status) {
		return nil
	}
	town, metres := geo.Nearest(w.Seen.Lat, w.Seen.Lng)
	out := &api.LastSeen{
		Lat: w.Seen.Lat, Lng: w.Seen.Lng, At: w.Seen.At.UTC(),
		Near: town.Name, NearKm: metres / 1000, Battery: w.Seen.Battery,
	}
	if domain.ShowsSpeed(w.Status, w.Seen.At, h.now()) {
		out.SpeedKph = w.Seen.SpeedKPH
	}
	return out
}

// waybill is what the paper that goes with a load says, with the load as every
// operation sends one.
type waybill struct {
	api.Waybill
	Shipment shipments.JSON `json:"shipment"`
}

// VisitGetWaybillResponse writes it.
func (b waybill) VisitGetWaybillResponse(w http.ResponseWriter) error {
	apihttp.WriteJSON(w, http.StatusOK, b)
	return nil
}

// GetWaybill is what the paper that goes with a load says.
func (h *Handler) GetWaybill(
	ctx context.Context, r api.GetWaybillRequestObject,
) (api.GetWaybillResponseObject, error) {
	found, err := h.bookings.Find(ctx, identity.ActorFrom(ctx).TenantID, r.Ref)
	if err != nil {
		return nil, err
	}
	paper, err := h.page.Waybill(ctx, found)
	if err != nil {
		return nil, err
	}
	out := waybill{
		Shipment: shipments.AsJSON(found, h.site, apihttp.Language(ctx)),
		Waybill: api.Waybill{Company: api.WaybillCompany{
			Name:  paper.Company.Name,
			Phone: database.OrNull(paper.Company.ContactPhone), Email: database.OrNull(paper.Company.ContactEmail),
		}},
	}
	if d := paper.Driver; d != nil {
		out.Driver = &api.WaybillDriver{Name: d.Name, Phone: d.Phone}
	}
	if v := paper.Vehicle; v != nil {
		out.Plate = &v.Plate
	}
	return out, nil
}
