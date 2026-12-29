package http

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/money"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/platform/versions"
)

// CreateShipment books a load.
func (h *Handler) CreateShipment(
	ctx context.Context, r api.CreateShipmentRequestObject,
) (api.CreateShipmentResponseObject, error) {
	booking := domain.Booking{
		Origin:      placeOf(r.Body.Origin),
		Destination: placeOf(r.Body.Destination),
		Customer:    partyOf(r.Body.Customer),
	}
	apply(api.ShipmentChange{
		Priority: r.Body.Priority, Receiver: r.Body.Receiver, Cargo: r.Body.Cargo, Instructions: r.Body.Instructions,
		PlannedPickup: r.Body.PlannedPickup, EstimatedDelivery: r.Body.EstimatedDelivery,
	}, &booking)
	sh, err := h.bookings.Book(ctx, identity.ActorFrom(ctx), booking, crewOf(r.Body.DriverId, r.Body.VehicleId))
	if err != nil {
		return nil, err
	}
	out := h.shipment(ctx, http.StatusCreated, sh)
	out.location = "/api/v1/shipments/" + sh.TrackingNumber
	return out, nil
}

// UpdateShipment changes what was booked of a load.
func (h *Handler) UpdateShipment(
	ctx context.Context, r api.UpdateShipmentRequestObject,
) (api.UpdateShipmentResponseObject, error) {
	by := identity.ActorFrom(ctx)
	found, err := h.bookings.Find(ctx, by.TenantID, r.Ref)
	if err != nil {
		return nil, err
	}
	sh, err := h.bookings.Edit(ctx, by, app.Edit{
		ID:       found.ID,
		Expected: versions.Parse(database.OrZero(r.Params.IfMatch)),
		Apply:    func(b *domain.Booking) { apply(*r.Body, b) },
	})
	return h.changed(ctx, found.ID, sh, err)
}

// apply makes a change to what was booked: a field left out stays as it is, and
// one that names several things (a place, the cargo) replaces them all.
func apply(c api.ShipmentChange, to *domain.Booking) {
	if c.Priority != nil {
		to.Priority = string(*c.Priority)
	}
	if c.Origin != nil {
		to.Origin = placeOf(*c.Origin)
	}
	if c.Destination != nil {
		to.Destination = placeOf(*c.Destination)
	}
	if c.Customer != nil {
		to.Customer = partyOf(*c.Customer)
	}
	if c.Receiver.Set {
		to.Receiver = partyOf(database.OrZero(c.Receiver.Value))
	}
	if c.Cargo != nil {
		to.Cargo = cargoOf(*c.Cargo)
	}
	if c.Instructions != nil {
		to.Instructions = *c.Instructions
	}
	if c.PlannedPickup.Set {
		to.Pickup = c.PlannedPickup.Value
	}
	if c.EstimatedDelivery.Set {
		to.Due = c.EstimatedDelivery.Value
	}
}

func placeOf(p api.Place) domain.Place {
	return domain.Place{Town: p.City, Address: p.Address, Pin: domain.PinAt(p.Lat, p.Lng)}
}

func partyOf(p api.Party) domain.Party { return domain.Party{Name: p.Name, Phone: p.Phone} }

func cargoOf(c api.Cargo) domain.Cargo {
	return domain.Cargo{
		Description: database.OrZero(c.Description),
		WeightKg:    database.OrZero(c.WeightKg),
		Value:       money.Text(database.OrZero(c.ValueSantim)),
		Pieces:      database.OrZero(c.Pieces),
		Unit:        database.OrZero(c.Unit),
	}
}

// GetEstimate is how far and how long a trip is, as the booking form is filled
// in.
func (h *Handler) GetEstimate(
	ctx context.Context, r api.GetEstimateRequestObject,
) (api.GetEstimateResponseObject, error) {
	e, err := h.bookings.Estimate(ctx, identity.PrincipalFrom(ctx).TenantID,
		database.OrZero(r.Params.From), database.OrZero(r.Params.To), database.OrZero(r.Params.Pickup))
	if err != nil {
		return nil, err
	}
	return api.GetEstimate200JSONResponse{
		RoadKm: e.RoadKM, Hours: e.Hours, FromHistory: e.FromHistory,
		LeavesAt: e.Leaves.UTC(), ArrivesAt: e.Arrives.UTC(),
	}, nil
}

// GetShipmentOptions is what the booking form offers, and the one that gives a
// load to a driver.
func (h *Handler) GetShipmentOptions(
	ctx context.Context, r api.GetShipmentOptionsRequestObject,
) (api.GetShipmentOptionsResponseObject, error) {
	var id uuid.UUID
	if asked := database.OrZero(r.Params.Shipment); asked != "" {
		var err error
		if id, err = uuid.Parse(asked); err != nil {
			return nil, apperror.Invalid("shipment", "Send the shipment's ID.")
		}
	}
	options, err := h.bookings.Options(ctx, identity.PrincipalFrom(ctx).TenantID, id)
	if err != nil {
		return nil, err
	}
	out := api.GetShipmentOptions200JSONResponse{
		Drivers:       make([]api.DriverChoice, len(options.Drivers)),
		Vehicles:      make([]api.VehicleChoice, len(options.Vehicles)),
		Priorities:    apihttp.Codes(text.KindPriority, domain.Priorities),
		Towns:         apihttp.Towns(),
		OfficeTown:    options.Company.RegionCity,
		TextsCustomer: options.Company.SMSOnCreated,
	}
	if most := options.Company.MaxActivePerDriver; most > 0 {
		out.MostLoads = &most
	}
	for i, d := range options.Drivers {
		out.Drivers[i] = api.DriverChoice{Id: d.ID, Name: d.Name, ActiveLoads: int(d.Loads), VehicleId: d.VehicleID}
		if d.CannotTake != "" {
			out.Drivers[i].DisabledReason = new(apihttp.Code(text.KindCannotTake, d.CannotTake))
		}
	}
	for i, v := range options.Vehicles {
		out.Vehicles[i] = api.VehicleChoice{Id: v.ID, Plate: v.Plate, CapacityKg: database.OrNull(v.CapacityKg)}
		if v.Type != "" {
			out.Vehicles[i].Type = new(apihttp.Code(text.KindVehicleType, v.Type))
		}
	}
	return out, nil
}
