package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/money"
	"github.com/kiflet/backend/internal/platform/versions"
)

// Edit is a change to what was booked of a load.
type Edit struct {
	ID uuid.UUID
	// Expected are the versions it may be made to.
	Expected versions.Expected
	// Apply is given the load as it was booked, held so that nobody else changes
	// it meanwhile, and makes it what it becomes.
	Apply func(*domain.Booking)
}

// Edit changes what was booked of a load. One that was delivered or cancelled is
// a record, and stays as it was.
func (d *Dispatch) Edit(ctx context.Context, by identity.Actor, e Edit) (shipments.Shipment, error) {
	var now shipments.Shipment
	err := d.dispatch(ctx, by, func(ctx context.Context, c dispatching) error {
		was, err := c.hold(ctx, e.ID, e.Expected)
		if err != nil {
			return err
		}
		if domain.IsFinalStatus(was.Status) {
			return apperror.Conflict(fmt.Sprintf("A %s shipment can't be edited.", statusInText(was)))
		}
		booking := bookingOf(was)
		e.Apply(&booking)
		if was.EtaManual {
			booking.KeepDue(was.EstimatedDelivery)
		}
		details, err := booking.Check(c.now)
		if err != nil {
			return err
		}
		if now, err = c.save(ctx, was, details); err != nil {
			return err
		}
		return c.recordEdit(ctx, was, now)
	})
	return now, err
}

func (c dispatching) save(ctx context.Context, was shipments.Shipment, d domain.Details) (shipments.Shipment, error) {
	due, err := c.due(ctx, was, d)
	if err != nil {
		return shipments.Shipment{}, err
	}
	row := newRow(d)
	sh, err := store.New(c.tx).UpdateShipmentDetails(ctx, store.UpdateShipmentDetailsParams{
		ID: was.ID, TenantID: c.company.ID, EstimatedDelivery: due,
		Priority:            row.Priority,
		OriginCity:          row.OriginCity,
		OriginAddress:       row.OriginAddress,
		OriginLat:           row.OriginLat,
		OriginLng:           row.OriginLng,
		DestinationCity:     row.DestinationCity,
		DestinationAddress:  row.DestinationAddress,
		DestinationLat:      row.DestinationLat,
		DestinationLng:      row.DestinationLng,
		DestinationPrecise:  row.DestinationPrecise,
		CustomerName:        row.CustomerName,
		CustomerPhone:       row.CustomerPhone,
		ConsigneeName:       row.ConsigneeName,
		ConsigneePhone:      row.ConsigneePhone,
		CargoDescription:    row.CargoDescription,
		CargoWeight:         row.CargoWeight,
		CargoValueSantim:    row.CargoValueSantim,
		CargoPieces:         row.CargoPieces,
		CargoUnit:           row.CargoUnit,
		SpecialInstructions: row.SpecialInstructions,
		EtaManual:           row.EtaManual,
		PlannedPickupAt:     row.PlannedPickupAt,
	})
	if err != nil {
		return shipments.Shipment{}, fmt.Errorf("change what was booked: %w", err)
	}
	return sh, nil
}

// due is when a load is due after a change: when the office says, or else as it
// was estimated, which is done again only if the trip isn't the one it was.
func (c dispatching) due(ctx context.Context, was shipments.Shipment, d domain.Details) (*time.Time, error) {
	if d.Due != nil {
		return d.Due, nil
	}
	if was.EstimatedDelivery != nil && !was.EtaManual && !otherTrip(was, d) {
		return was.EstimatedDelivery, nil
	}
	if was.PickedUpAt != nil {
		return c.arrival(ctx, d, *was.PickedUpAt)
	}
	return c.arrival(ctx, d, d.Leaves(c.now))
}

// otherTrip says whether a load now goes from or to somewhere else, or leaves at
// another time.
func otherTrip(was shipments.Shipment, d domain.Details) bool {
	return database.OrZero(was.OriginCity) != d.Origin.Town ||
		database.OrZero(was.DestinationCity) != d.Destination.Town ||
		database.OrZero(was.DestinationLat) != d.Destination.Lat ||
		database.OrZero(was.DestinationLng) != d.Destination.Lng ||
		was.PickedUpAt == nil && !sameTime(was.PlannedPickupAt, d.Pickup)
}

// recordEdit keeps what an edit changed, if it did. The driver is told when it is
// where they are going, whom they are meeting or what they carry.
func (c dispatching) recordEdit(ctx context.Context, was, now shipments.Shipment) error {
	var fields []string
	tell := false
	for _, f := range edited {
		if !f.same(was, now) {
			fields = append(fields, f.name)
			tell = tell || f.forDriver
		}
	}
	if len(fields) == 0 {
		return nil
	}
	happened := shipments.Change{Type: "edited", Details: map[string]any{"fields": fields}}
	if was.DriverID != nil && tell {
		happened.DriverID, happened.VisibleToDriver = *was.DriverID, true
		happened.Note = "Shipment details updated: " + strings.Join(fields, ", ")
	}
	return c.record(ctx, now, happened)
}

// editedField is a part of what was booked, as the history names it.
type editedField struct {
	name string
	// forDriver is whether the driver has to know when it changes.
	forDriver bool
	same      func(a, b shipments.Shipment) bool
}

var edited = []editedField{
	{"priority", true, func(a, b shipments.Shipment) bool { return a.Priority == b.Priority }},
	{"origin", true, func(a, b shipments.Shipment) bool {
		return equal(a.OriginCity, b.OriginCity) && a.OriginAddress == b.OriginAddress &&
			equal(a.OriginLat, b.OriginLat) && equal(a.OriginLng, b.OriginLng)
	}},
	{"destination", true, func(a, b shipments.Shipment) bool {
		return equal(a.DestinationCity, b.DestinationCity) && a.DestinationAddress == b.DestinationAddress &&
			equal(a.DestinationLat, b.DestinationLat) && equal(a.DestinationLng, b.DestinationLng)
	}},
	{"customer name", true, func(a, b shipments.Shipment) bool { return a.CustomerName == b.CustomerName }},
	{"customer phone", true, func(a, b shipments.Shipment) bool { return a.CustomerPhone == b.CustomerPhone }},
	{"receiver", true, func(a, b shipments.Shipment) bool {
		return equal(a.ConsigneeName, b.ConsigneeName) && equal(a.ConsigneePhone, b.ConsigneePhone)
	}},
	{"cargo", true, func(a, b shipments.Shipment) bool {
		return equal(a.CargoDescription, b.CargoDescription) && equal(a.CargoWeight, b.CargoWeight)
	}},
	{"cargo value", false, func(a, b shipments.Shipment) bool { return a.CargoValueSantim == b.CargoValueSantim }},
	{"pieces", false, func(a, b shipments.Shipment) bool {
		return equal(a.CargoPieces, b.CargoPieces) && equal(a.CargoUnit, b.CargoUnit)
	}},
	{"instructions", true, func(a, b shipments.Shipment) bool {
		return equal(a.SpecialInstructions, b.SpecialInstructions)
	}},
	{"pickup time", true, func(a, b shipments.Shipment) bool { return sameTime(a.PlannedPickupAt, b.PlannedPickupAt) }},
	{"ETA", false, func(a, b shipments.Shipment) bool { return sameTime(a.EstimatedDelivery, b.EstimatedDelivery) }},
}

// equal compares two columns, of which either may be missing.
func equal[T comparable](a, b *T) bool { return database.OrZero(a) == database.OrZero(b) }

// sameTime compares two times that may be missing, to the second.
func sameTime(a, b *time.Time) bool { return database.OrZero(a).Unix() == database.OrZero(b).Unix() }

// bookingOf is a load as the office would book it again. A place keeps its pin
// only if it was put on the map, so that a load whose town changes goes to the
// middle of the new one.
func bookingOf(sh shipments.Shipment) domain.Booking {
	b := domain.Booking{
		Priority:    sh.Priority,
		Origin:      domain.Place{Town: database.OrZero(sh.OriginCity), Address: sh.OriginAddress},
		Destination: domain.Place{Town: database.OrZero(sh.DestinationCity), Address: sh.DestinationAddress},
		Customer:    domain.Party{Name: sh.CustomerName, Phone: sh.CustomerPhone},
		Receiver:    domain.Party{Name: database.OrZero(sh.ConsigneeName), Phone: database.OrZero(sh.ConsigneePhone)},
		Cargo: domain.Cargo{
			Description: database.OrZero(sh.CargoDescription), WeightKg: database.OrZero(sh.CargoWeight),
			Value:  money.Text(sh.CargoValueSantim),
			Pieces: int(database.OrZero(sh.CargoPieces)), Unit: database.OrZero(sh.CargoUnit),
		},
		Instructions: database.OrZero(sh.SpecialInstructions),
		Pickup:       sh.PlannedPickupAt,
	}
	if sh.DestinationPrecise {
		b.Destination.Pin = domain.PinAt(sh.DestinationLat, sh.DestinationLng)
	}
	if shipments.OriginPinned(sh) {
		b.Origin.Pin = domain.PinAt(sh.OriginLat, sh.OriginLng)
	}
	if sh.EtaManual {
		b.Due = sh.EstimatedDelivery
	}
	return b
}
