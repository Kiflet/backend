package http

import (
	"context"
	"time"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
)

// GetShipmentBoard is the list of loads, as the office works from it.
func (h *Handler) GetShipmentBoard(
	ctx context.Context, r api.GetShipmentBoardRequestObject,
) (api.GetShipmentBoardResponseObject, error) {
	filter, err := h.filterOf(r.Params)
	if err != nil {
		return nil, err
	}
	caller := identity.PrincipalFrom(ctx)
	number, length := apihttp.Page(r.Params.Page, r.Params.PerPage)
	found, total, err := h.board.List(ctx, caller.TenantID, filter, number, length)
	if err != nil {
		return nil, err
	}
	counts, err := h.board.Counts(ctx, caller.TenantID)
	if err != nil {
		return nil, err
	}
	seen, err := h.positions.LastPositions(ctx, caller.TenantID)
	if err != nil {
		return nil, err
	}
	view := BoardView{Site: h.site, ReadOnly: h.readOnly(caller), Now: h.now(), Seen: seen}
	out := api.GetShipmentBoard200JSONResponse{
		Tabs:      apihttp.Tabs(text.KindShipmentTab, domain.Tabs, domain.TabCounts(counts)),
		Shipments: view.Loads(found),
		Page:      number,
		PerPage:   length,
		Total:     total,
		Actions:   []string{},
	}
	// Read-only, a company books nothing and assigns no waiting load.
	if !view.ReadOnly {
		out.Actions = append(out.Actions, "book", "import", "assign")
	}
	return out, nil
}

// GetShipmentFilters is what the list can be narrowed by.
func (h *Handler) GetShipmentFilters(
	ctx context.Context, _ api.GetShipmentFiltersRequestObject,
) (api.GetShipmentFiltersResponseObject, error) {
	names, err := h.board.Names(ctx, identity.PrincipalFrom(ctx).TenantID)
	if err != nil {
		return nil, err
	}
	out := api.GetShipmentFilters200JSONResponse{
		Statuses:   apihttp.Codes(text.KindStatus, domain.AllStatuses),
		Priorities: apihttp.Codes(text.KindPriority, domain.Priorities),
		Drivers:    make([]api.DriverFilter, len(names.Drivers)),
		Vehicles:   make([]api.VehicleRef, len(names.Vehicles)),
		Towns:      apihttp.Towns(),
	}
	for i, d := range names.Drivers {
		out.Drivers[i] = api.DriverFilter{Id: d.ID, Name: d.Name, Active: d.Active}
	}
	for i, v := range names.Vehicles {
		out.Vehicles[i] = api.VehicleRef{Id: v.ID, Plate: v.Plate}
	}
	return out, nil
}

// BoardView is how the lists show loads: this one, and the overview's.
type BoardView struct {
	// Site is the public address, which the tracking page is under.
	Site string
	// ReadOnly is a company that hasn't paid.
	ReadOnly bool
	Now      time.Time
	// Seen is where the drivers were last seen, by their IDs.
	Seen map[uuid.UUID]fleet.Position
}

// Loads are the loads as a list shows them.
func (v BoardView) Loads(found []app.Listed) []api.BoardShipment {
	out := make([]api.BoardShipment, len(found))
	for i, l := range found {
		out[i] = v.load(l)
	}
	return out
}

func (v BoardView) load(l app.Listed) api.BoardShipment {
	out := api.BoardShipment{
		Id:             l.ID,
		TrackingNumber: l.TrackingNumber,
		TrackingUrl:    v.Site + "/track/" + l.TrackingNumber,
		Status:         apihttp.Code(text.KindStatus, l.Status),
		Priority:       apihttp.Code(text.KindPriority, l.Priority),
		Origin:         api.BoardPlace{Town: l.OriginCity, Address: l.OriginAddress},
		Destination:    api.BoardPlace{Town: l.DestinationCity, Address: l.DestinationAddress},
		Customer:       api.Party{Name: l.CustomerName, Phone: l.CustomerPhone},
		Cargo: api.BoardCargo{
			Description: database.OrZero(l.CargoDescription), WeightKg: database.OrZero(l.CargoWeight),
			Pieces: int(database.OrZero(l.CargoPieces)), Unit: database.OrZero(l.CargoUnit),
		},
		Progress:    v.progress(l),
		Due:         apihttp.UTC(l.EstimatedDelivery),
		DeliveredAt: apihttp.UTC(l.ActualDelivery),
		CreatedAt:   l.CreatedAt.UTC(),
		Late:        domain.Late(l.Status, l.EstimatedDelivery, v.Now),
		Actions: domain.OfficeActions(l.Status, domain.Standing{
			ReadOnly: v.ReadOnly, Forgotten: l.AnonymisedAt != nil,
		}),
	}
	if l.StatusReason != nil {
		out.StatusReason = new(apihttp.Code(text.KindReason, *l.StatusReason))
	}
	if l.ConsigneePhone != nil {
		out.Receiver = &api.Party{Name: database.OrZero(l.ConsigneeName), Phone: *l.ConsigneePhone}
	}
	if l.VehicleID != nil {
		out.Vehicle = &api.VehicleRef{Id: *l.VehicleID, Plate: l.Plate}
	}
	if l.DriverID != nil {
		out.Driver = &api.BoardDriver{
			Id: *l.DriverID, Name: l.Driver, LastSyncAt: apihttp.UTC(l.DriverSyncedAt),
			Connection: apihttp.Code(text.KindConnection, driversync.ConnectionAt(l.DriverSyncedAt, v.Now)),
		}
	}
	return out
}

func (v BoardView) progress(l app.Listed) *int {
	var at *domain.Pin
	if seen, ok := v.Seen[database.OrZero(l.DriverID)]; ok {
		at = &domain.Pin{Lat: seen.Lat, Lng: seen.Lng}
	}
	return domain.Progress(l.Status,
		domain.PinAt(l.OriginLat, l.OriginLng), domain.PinAt(l.DestinationLat, l.DestinationLng), at)
}
