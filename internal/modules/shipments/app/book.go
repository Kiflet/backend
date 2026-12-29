package app

import (
	"context"
	"fmt"
	"time"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// Book books a load, and gives it to its driver if crew names one.
func (d *Dispatch) Book(
	ctx context.Context, by identity.Actor, b domain.Booking, crew Crew,
) (shipments.Shipment, error) {
	details, err := b.Check(d.now())
	if err != nil {
		return shipments.Shipment{}, err
	}
	var booked shipments.Shipment
	err = d.inChange(ctx, by, func(ctx context.Context, c change) error {
		if err := c.requireWritable(ctx); err != nil {
			return err
		}
		booked, err = c.book(ctx, details, crew)
		return err
	})
	return booked, err
}

func (c change) book(ctx context.Context, d domain.Details, crew Crew) (shipments.Shipment, error) {
	row := newRow(d)
	row.TenantID, row.CreatedBy = c.company.ID, database.OrNull(c.by.UserID)
	row.TrackingNumber = domain.NewTrackingNumber(c.now.In(c.zone))
	if crew.DriverID != "" {
		driver, vehicle, err := c.choose(ctx, crew, load{weightKg: d.Goods.WeightKg})
		if err != nil {
			return shipments.Shipment{}, err
		}
		row.DriverID, row.VehicleID, row.Status = &driver.ID, idOf(vehicle), domain.StatusAssigned
	}
	if row.EstimatedDelivery == nil {
		var err error
		if row.EstimatedDelivery, err = c.arrival(ctx, d, d.Leaves(c.now)); err != nil {
			return shipments.Shipment{}, err
		}
	}
	sh, err := store.New(c.tx).CreateShipment(ctx, row)
	if err != nil {
		return shipments.Shipment{}, fmt.Errorf("book a load: %w", err)
	}
	err = c.record(ctx, sh, shipments.Change{Type: "created", To: domain.StatusPending, Public: true})
	if err != nil || sh.DriverID == nil {
		return sh, err
	}
	return sh, c.record(ctx, sh, shipments.Change{
		Type: "assigned", To: domain.StatusAssigned, DriverID: *sh.DriverID, Public: true, NewDriver: true,
	})
}

// arrival is when a load of these details is expected, leaving at a time.
func (c change) arrival(ctx context.Context, d domain.Details, leaves time.Time) (*time.Time, error) {
	at, err := c.loads.Arrival(ctx, c.tx, c.company.ID, Trip{From: d.Origin, To: d.Destination, Leaves: leaves})
	return &at, err
}

// newRow is a load waiting for a driver, as it is stored.
func newRow(d domain.Details) store.CreateShipmentParams {
	row := store.CreateShipmentParams{
		Status:              domain.StatusPending,
		Priority:            d.Priority,
		OriginCity:          database.OrNull(d.Origin.Town),
		OriginAddress:       d.Origin.Address,
		OriginLat:           &d.Origin.Lat,
		OriginLng:           &d.Origin.Lng,
		DestinationCity:     database.OrNull(d.Destination.Town),
		DestinationAddress:  d.Destination.Address,
		DestinationLat:      &d.Destination.Lat,
		DestinationLng:      &d.Destination.Lng,
		DestinationPrecise:  d.Destination.Precise,
		CustomerName:        d.Customer.Name,
		CustomerPhone:       d.Customer.Phone,
		CargoDescription:    database.OrNull(d.Goods.Description),
		CargoWeight:         database.OrNull(d.Goods.WeightKg),
		CargoValueSantim:    d.Goods.ValueSantim,
		CargoPieces:         database.OrNull(int32(d.Goods.Pieces)), //nolint:gosec // a million at most
		CargoUnit:           database.OrNull(d.Goods.Unit),
		SpecialInstructions: database.OrNull(d.Instructions),
		PlannedPickupAt:     d.Pickup,
		EstimatedDelivery:   d.Due,
		EtaManual:           d.Due != nil,
	}
	if d.Receiver != nil {
		row.ConsigneeName, row.ConsigneePhone = &d.Receiver.Name, &d.Receiver.Phone
	}
	return row
}
