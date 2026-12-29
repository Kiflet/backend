package service

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"iter"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/fleet"
	fleetdomain "github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/platform/phone"
)

// ShipmentService owns the shipment lifecycle: creation, edits, assignment,
// status changes, proof of delivery and the customer's view of it.
type ShipmentService struct {
	*core
	media *MediaService
}

// maxCargoValue is the most a load's cargo may be worth, in santim: under
// a trillion birr.
const maxCargoValue = 100_000_000_000_000

// ShipmentInput is the dispatcher's shipment form.
type ShipmentInput struct {
	Priority string

	OriginCity    string
	OriginAddress string
	OriginLat     *float64
	OriginLng     *float64

	DestinationCity    string
	DestinationAddress string
	DestinationLat     *float64
	DestinationLng     *float64

	CustomerName  string
	CustomerPhone string
	// ConsigneeName and ConsigneePhone are who takes delivery, when that
	// isn't the customer. Both or neither.
	ConsigneeName  string
	ConsigneePhone string

	CargoDescription string
	CargoWeightKg    float64
	// CargoValue is the cargo's worth in birr as typed (ParseBirr); empty
	// or 0 is none.
	CargoValue string
	// CargoPieces and CargoUnit: how many pieces, and what they are
	// ("bales"). See ParsePieces.
	CargoPieces int
	CargoUnit   string
	// CargoPiecesText, when set, is the count as typed ("152 bales") and
	// replaces CargoPieces and CargoUnit.
	CargoPiecesText     string
	SpecialInstructions string

	// PlannedPickup is when the load is to be collected, if agreed. The
	// computed estimate counts from it.
	PlannedPickup *time.Time
	// EstimatedDelivery overrides the computed estimate when set.
	EstimatedDelivery *time.Time

	// DriverID and VehicleID assign the shipment on creation. Ignored on edit,
	// which has its own assignment action.
	DriverID  string
	VehicleID string

	// dueKept: EstimatedDelivery is the one the shipment had, which may
	// have passed. A late load's other details can still be changed.
	dueKept bool
}

type resolvedPlace struct {
	City    *string
	Address string
	Lat     float64
	Lng     float64
	Precise bool
}

// resolvePlace turns a town name and optional map pin into stored location
// fields. A pin is used as given; a town alone resolves to its centre, which
// is enough for the map, the ETA and a city-level delivery check.
func resolvePlace(field, city, address string, lat, lng *float64) (resolvedPlace, error) {
	city = strings.TrimSpace(city)
	address = strings.TrimSpace(address)

	if lat != nil && lng != nil && (*lat != 0 || *lng != 0) {
		if !geo.InServiceArea(*lat, *lng) {
			return resolvedPlace{}, invalid(field+"_city", "That map point is outside the area we serve.")
		}
		p := resolvedPlace{Address: address, Lat: *lat, Lng: *lng, Precise: true}
		if known, ok := geo.Lookup(city); ok {
			p.City = &known.Name
		} else if near, d := geo.Nearest(*lat, *lng); d < 30000 {
			p.City = &near.Name
		} else if city != "" {
			p.City = &city
		}
		if p.Address == "" {
			p.Address = deref(p.City)
		}
		return p, nil
	}

	if city == "" {
		return resolvedPlace{}, invalid(field+"_city", "Choose a town.")
	}
	known, ok := geo.Lookup(city)
	if !ok {
		return resolvedPlace{}, invalid(field+"_city",
			fmt.Sprintf("We don't have %q in our list of towns. Pick one from the list, or drop a pin on the map.", city))
	}
	if address == "" {
		address = known.Name
	}
	return resolvedPlace{City: &known.Name, Address: address, Lat: known.Lat, Lng: known.Lng}, nil
}

type validShipment struct {
	priority      string
	origin, dest  resolvedPlace
	customerName  string
	customerPhone string
	// consigneeName and consigneePhone are nil when the customer receives.
	consigneeName  *string
	consigneePhone *string
	cargo          *string
	weight         pgtype.Numeric
	value          int64 // santim
	pieces         *int32
	unit           *string
	instructions   *string
	pickup         *time.Time
	etaManual      *time.Time
}

// start is when the trip is expected to begin: the planned pickup, unless
// that has passed.
func (v validShipment) start(now time.Time) time.Time {
	if v.pickup != nil && v.pickup.After(now) {
		return *v.pickup
	}
	return now
}

// validateShipment checks a booking, naming every invalid field at once
// (the error's Fields; its Field and Message are the first of them).
func validateShipment(in ShipmentInput, now time.Time) (validShipment, error) {
	var v validShipment
	var p apperror.Problems
	v.priority = strings.TrimSpace(in.Priority)
	if v.priority == "" {
		v.priority = model.PriorityNormal
	}
	if !contains(model.Priorities, v.priority) {
		p.Add("priority", "Choose a priority.")
	}

	var err error
	origin, dest := true, true
	if v.origin, err = resolvePlace("origin", in.OriginCity, in.OriginAddress, in.OriginLat, in.OriginLng); err != nil {
		if !p.AddErr(err) {
			return v, err
		}
		origin = false
	}
	if v.dest, err = resolvePlace("destination", in.DestinationCity, in.DestinationAddress, in.DestinationLat, in.DestinationLng); err != nil {
		if !p.AddErr(err) {
			return v, err
		}
		dest = false
	}
	if origin && dest && geo.DistanceMeters(v.origin.Lat, v.origin.Lng, v.dest.Lat, v.dest.Lng) < 50 &&
		strings.EqualFold(v.origin.Address, v.dest.Address) {
		p.Add("destination_city", "The destination is the same as the origin.")
	}

	v.customerName = strings.TrimSpace(in.CustomerName)
	switch {
	case v.customerName == "":
		p.Add("customer_name", "Enter the customer's name.")
	case utf8.RuneCountInString(v.customerName) > 200:
		p.Add("customer_name", "That name is too long.")
	}
	if v.customerPhone, err = phone.Normalize(in.CustomerPhone); err != nil {
		p.Add("customer_phone", err.Error())
	}
	name, number := strings.TrimSpace(in.ConsigneeName), strings.TrimSpace(in.ConsigneePhone)
	switch {
	case name == "" && number == "":
	case name == "":
		p.Add("consignee_name", "Enter the receiver's name, or clear their phone number.")
	case utf8.RuneCountInString(name) > 200:
		p.Add("consignee_name", "That name is too long.")
	case number == "":
		p.Add("consignee_phone", "Enter the receiver's phone number, or clear their name.")
	default:
		if number, err = phone.Normalize(number); err != nil {
			p.Add("consignee_phone", err.Error())
		} else if number == v.customerPhone {
			p.Add("consignee_phone", "That is the customer's number. Leave the receiver empty when the customer takes delivery.")
		} else {
			v.consigneeName, v.consigneePhone = &name, &number
		}
	}

	if in.CargoWeightKg < 0 || math.IsNaN(in.CargoWeightKg) || in.CargoWeightKg > 200000 {
		p.Add("cargo_weight", "Enter a weight between 0 and 200,000 kg.")
	}
	if v.value, err = ParseBirr(in.CargoValue); err != nil || v.value < 0 || v.value >= maxCargoValue {
		p.Add("cargo_value", "Enter the value in birr, with at most two decimals.")
	}
	pieces := true
	if in.CargoPiecesText != "" {
		if in.CargoPieces, in.CargoUnit, err = ParsePieces(in.CargoPiecesText); err != nil {
			if !p.AddErr(err) {
				return v, err
			}
			pieces = false
		}
	}
	unit := strings.TrimSpace(in.CargoUnit)
	switch {
	case !pieces:
	case in.CargoPieces < 0 || in.CargoPieces > 1_000_000:
		p.Add("cargo_pieces", "Enter a number of pieces up to 1,000,000.")
	case in.CargoPieces > 0 && utf8.RuneCountInString(unit) > 30:
		p.Add("cargo_pieces", "Name the pieces in 30 letters or fewer, e.g. bags or bales.")
	case in.CargoPieces > 0:
		n := int32(in.CargoPieces)
		v.pieces = &n
		v.unit = toText(unit)
	case unit != "":
		p.Add("cargo_pieces", "Enter how many, e.g. 152 bales.")
	}
	v.weight = toNumericOmitZero(in.CargoWeightKg)
	v.cargo = toText(strings.TrimSpace(truncate(in.CargoDescription, 500)))
	v.instructions = toText(strings.TrimSpace(truncate(in.SpecialInstructions, 1000)))

	if in.PlannedPickup != nil && !in.PlannedPickup.IsZero() {
		if in.PlannedPickup.After(now.AddDate(1, 0, 0)) {
			p.Add("planned_pickup", "The pickup is more than a year away.")
		} else {
			t := *in.PlannedPickup
			v.pickup = &t
		}
	}
	if in.EstimatedDelivery != nil && !in.EstimatedDelivery.IsZero() {
		switch {
		case !in.dueKept && in.EstimatedDelivery.Before(now.Add(-24*time.Hour)):
			p.Add("estimated_delivery", "The estimated delivery is in the past.")
		case v.pickup != nil && in.EstimatedDelivery.Before(*v.pickup):
			p.Add("estimated_delivery", "The estimated delivery is before the pickup.")
		default:
			t := *in.EstimatedDelivery
			v.etaManual = &t
		}
	}
	return v, p.Err()
}

// estimateArrival predicts delivery for a shipment leaving at start, from the
// tenant's history on the route when there is enough of it.
func (s *ShipmentService) estimateArrival(ctx context.Context, q *db.Queries, tenantID uuid.UUID,
	originCity, destCity *string, oLat, oLng, dLat, dLng float64, start time.Time) time.Time {
	var history []float64
	if originCity != nil && destCity != nil {
		h, err := s.shipmentData.RouteTransitHours(ctx, q.Conn(), shipments.Route{TenantID: tenantID, OriginCity: originCity, DestinationCity: destCity})
		if err == nil {
			history = h
		}
	}
	return start.Add(geo.EstimateTransit(oLat, oLng, dLat, dLng, history)).Truncate(time.Minute)
}

// Estimate is what the booking form's summary shows while a shipment is
// being filled in: the distance by road and when it would arrive.
type Estimate struct {
	RoadKM float64   `json:"road_km"`
	Hours  float64   `json:"hours"`
	Start  time.Time `json:"start"`
	Arrive time.Time `json:"arrive"`
	// FromHistory: the time is the company's own median on this route.
	FromHistory bool `json:"from_history"`
}

// Estimate works out an Estimate between two known towns, leaving at start
// (now, when start is zero or past). ok is false when either town is unknown.
func (s *ShipmentService) Estimate(ctx context.Context, tenantID uuid.UUID, from, to string, start time.Time) (Estimate, bool, error) {
	a, okA := geo.Lookup(from)
	b, okB := geo.Lookup(to)
	if !okA || !okB {
		return Estimate{}, false, nil
	}
	if now := s.now(); start.Before(now) {
		start = now
	}
	history, err := s.shipmentData.RouteTransitHours(ctx, s.q.Conn(), shipments.Route{TenantID: tenantID, OriginCity: &a.Name, DestinationCity: &b.Name})
	if err != nil {
		return Estimate{}, false, err
	}
	transit := geo.EstimateTransit(a.Lat, a.Lng, b.Lat, b.Lng, history)
	return Estimate{
		RoadKM: math.Round(geo.RoadKM(a.Lat, a.Lng, b.Lat, b.Lng)), Hours: math.Round(transit.Hours()*10) / 10,
		Start: start, Arrive: start.Add(transit).Truncate(time.Minute), FromHistory: len(history) >= geo.MinHistorySamples,
	}, true, nil
}

// Create books a shipment, optionally assigning it straight away.
func (s *ShipmentService) Create(ctx context.Context, a Actor, in ShipmentInput) (shipments.Shipment, error) {
	now := s.now()
	v, err := validateShipment(in, now)
	if err != nil {
		return shipments.Shipment{}, err
	}

	var out shipments.Shipment
	err = s.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		tenant, err := s.tenantIn(ctx, q, tx, a.TenantID)
		if err != nil {
			return err
		}
		if err := s.requireWritable(ctx, q, tenant); err != nil {
			return err
		}
		out, err = s.book(ctx, q, tx, a, tenant, in, v, now)
		return err
	})
	return out, err
}

// book books a shipment that has been checked (validateShipment), within
// the caller's transaction.
func (s *ShipmentService) book(ctx context.Context, q *db.Queries, tx *database.Tx, a Actor, tenant db.Tenant, in ShipmentInput, v validShipment, now time.Time) (out shipments.Shipment, err error) {
	var driver *db.User
	var vehicleID uuid.UUID
	status := model.StatusPending
	if strings.TrimSpace(in.DriverID) != "" {
		d, err := s.assignableDriver(ctx, q, tenant, in.DriverID, uuid.Nil)
		if err != nil {
			return out, err
		}
		driver = &d
		if vehicleID, err = s.assignableVehicle(ctx, q, a.TenantID, in.VehicleID, d, uuid.Nil, in.CargoWeightKg); err != nil {
			return out, err
		}
		status = model.StatusAssigned
	}

	eta := v.etaManual
	if eta == nil {
		e := s.estimateArrival(ctx, q, a.TenantID, v.origin.City, v.dest.City, v.origin.Lat, v.origin.Lng, v.dest.Lat, v.dest.Lng, v.start(now))
		eta = &e
	}

	params := shipments.NewShipment{
		TenantID:            a.TenantID,
		Priority:            v.priority,
		OriginCity:          v.origin.City,
		OriginAddress:       v.origin.Address,
		OriginLat:           &v.origin.Lat,
		OriginLng:           &v.origin.Lng,
		DestinationCity:     v.dest.City,
		DestinationAddress:  v.dest.Address,
		DestinationLat:      &v.dest.Lat,
		DestinationLng:      &v.dest.Lng,
		DestinationPrecise:  v.dest.Precise,
		CustomerName:        v.customerName,
		CustomerPhone:       v.customerPhone,
		ConsigneeName:       v.consigneeName,
		ConsigneePhone:      v.consigneePhone,
		CargoDescription:    v.cargo,
		CargoWeight:         v.weight,
		CargoValueSantim:    v.value,
		CargoPieces:         v.pieces,
		CargoUnit:           v.unit,
		SpecialInstructions: v.instructions,
		VehicleID:           database.OrNull(vehicleID),
		Status:              status,
		EstimatedDelivery:   database.OrNull(*eta),
		EtaManual:           v.etaManual != nil,
		CreatedBy:           database.OrNull(a.UserID),
		PlannedPickupAt:     v.pickup,
	}
	if driver != nil {
		params.DriverID = database.OrNull(driver.ID)
	}
	// Ten characters drawn at random: two the same on one day is a
	// 1-in-2^50 event, refused by the table's unique key.
	params.TrackingNumber = newTrackingNumber(now.In(s.cfg.Location))
	if out, err = s.shipmentData.Create(ctx, q.Conn(), params); err != nil {
		return out, err
	}

	if err := s.event(ctx, q, tx, a, out, shipments.Change{Type: "created", To: model.StatusPending, Public: true}); err != nil {
		return out, err
	}
	if driver != nil {
		if err := s.event(ctx, q, tx, a, out, shipments.Change{Type: "assigned", To: model.StatusAssigned, DriverID: driver.ID, Public: true, NewDriver: true}); err != nil {
			return out, err
		}
	}
	return out, nil
}

// Update edits a shipment's details: change is given them as they are, on
// the locked shipment, and leaves them as they should be. Delivered and
// cancelled shipments are records and stay as they were.
func (s *ShipmentService) Update(ctx context.Context, a Actor, id uuid.UUID, change func(*ShipmentInput)) (shipments.Shipment, error) {
	now := s.now()
	var out shipments.Shipment
	err := s.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		cur, err := s.lock(ctx, q, a.TenantID, id)
		if err != nil {
			return err
		}
		if model.IsFinalStatus(cur.Status) {
			return conflict(fmt.Sprintf("A %s shipment can't be edited.", strings.ToLower(model.StatusLabel(cur.Status))))
		}
		in := InputOf(cur)
		change(&in)
		// The form writes times to the minute.
		in.dueKept = cur.EtaManual && in.EstimatedDelivery != nil &&
			in.EstimatedDelivery.Truncate(time.Minute).Equal(database.OrZero(cur.EstimatedDelivery).Truncate(time.Minute))
		v, err := validateShipment(in, now)
		if err != nil {
			return err
		}

		eta := v.etaManual
		manual := eta != nil
		if !manual {
			start := v.start(now)
			if cur.PickedUpAt != nil {
				start = *cur.PickedUpAt
			}
			routeChanged := deref(cur.OriginCity) != deref(v.origin.City) || deref(cur.DestinationCity) != deref(v.dest.City) ||
				deref(cur.DestinationLat) != v.dest.Lat || deref(cur.DestinationLng) != v.dest.Lng
			pickupChanged := cur.PickedUpAt == nil && !sameTime(cur.PlannedPickupAt, v.pickup)
			if cur.EtaManual || routeChanged || pickupChanged || cur.EstimatedDelivery == nil {
				e := s.estimateArrival(ctx, q, a.TenantID, v.origin.City, v.dest.City, v.origin.Lat, v.origin.Lng, v.dest.Lat, v.dest.Lng, start)
				eta = &e
			} else {
				e := *cur.EstimatedDelivery
				eta = &e
			}
		}

		out, err = s.shipmentData.UpdateDetails(ctx, q.Conn(), shipments.Details{
			ID:                  id,
			TenantID:            a.TenantID,
			Priority:            v.priority,
			OriginCity:          v.origin.City,
			OriginAddress:       v.origin.Address,
			OriginLat:           &v.origin.Lat,
			OriginLng:           &v.origin.Lng,
			DestinationCity:     v.dest.City,
			DestinationAddress:  v.dest.Address,
			DestinationLat:      &v.dest.Lat,
			DestinationLng:      &v.dest.Lng,
			DestinationPrecise:  v.dest.Precise,
			CustomerName:        v.customerName,
			CustomerPhone:       v.customerPhone,
			ConsigneeName:       v.consigneeName,
			ConsigneePhone:      v.consigneePhone,
			CargoDescription:    v.cargo,
			CargoWeight:         v.weight,
			CargoValueSantim:    v.value,
			CargoPieces:         v.pieces,
			CargoUnit:           v.unit,
			SpecialInstructions: v.instructions,
			EstimatedDelivery:   database.OrNull(*eta),
			EtaManual:           manual,
			PlannedPickupAt:     v.pickup,
		})
		if err != nil {
			return err
		}

		changed := changedFields(cur, out)
		if len(changed) == 0 {
			return nil
		}
		ev := shipments.Change{Type: "edited", Details: map[string]any{"fields": changed}}
		// The driver needs to know when where they're going or who they're
		// meeting changes under them.
		if cur.DriverID != nil && driverRelevant(changed) {
			ev.DriverID = database.OrZero(cur.DriverID)
			ev.VisibleToDriver = true
			ev.Note = "Shipment details updated: " + strings.Join(changed, ", ")
		}
		if err := s.event(ctx, q, tx, a, out, ev); err != nil {
			return err
		}
		return nil
	})
	return out, err
}

func changedFields(a, b shipments.Shipment) []string {
	var out []string
	add := func(cond bool, name string) {
		if cond {
			out = append(out, name)
		}
	}
	add(a.Priority != b.Priority, "priority")
	add(deref(a.OriginCity) != deref(b.OriginCity) || a.OriginAddress != b.OriginAddress ||
		deref(a.OriginLat) != deref(b.OriginLat) || deref(a.OriginLng) != deref(b.OriginLng), "origin")
	add(deref(a.DestinationCity) != deref(b.DestinationCity) || a.DestinationAddress != b.DestinationAddress ||
		deref(a.DestinationLat) != deref(b.DestinationLat) || deref(a.DestinationLng) != deref(b.DestinationLng), "destination")
	add(a.CustomerName != b.CustomerName, "customer name")
	add(a.CustomerPhone != b.CustomerPhone, "customer phone")
	add(deref(a.ConsigneeName) != deref(b.ConsigneeName) || deref(a.ConsigneePhone) != deref(b.ConsigneePhone), "receiver")
	add(deref(a.CargoDescription) != deref(b.CargoDescription) || numericOr(a.CargoWeight) != numericOr(b.CargoWeight), "cargo")
	add(a.CargoValueSantim != b.CargoValueSantim, "cargo value")
	add(derefInt(a.CargoPieces) != derefInt(b.CargoPieces) || deref(a.CargoUnit) != deref(b.CargoUnit), "pieces")
	add(deref(a.SpecialInstructions) != deref(b.SpecialInstructions), "instructions")
	add(!sameTime(a.PlannedPickupAt, b.PlannedPickupAt), "pickup time")
	add(!sameTime(a.EstimatedDelivery, b.EstimatedDelivery), "ETA")
	return out
}

// sameTime compares two optional instants to the second.
func sameTime(a, b *time.Time) bool {
	return database.OrZero(a).Unix() == database.OrZero(b).Unix()
}

func driverRelevant(fields []string) bool {
	for _, f := range fields {
		switch f {
		case "origin", "destination", "customer name", "customer phone", "receiver", "cargo", "instructions", "priority", "pickup time":
			return true
		}
	}
	return false
}

// Assign gives a shipment to a driver, or hands it to another one. The
// vehicle defaults to the driver's usual truck.
func (s *ShipmentService) Assign(ctx context.Context, a Actor, id uuid.UUID, driverID, vehicleID string) (shipments.Shipment, error) {
	var out shipments.Shipment
	err := s.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		cur, err := s.lock(ctx, q, a.TenantID, id)
		if err != nil {
			return err
		}
		if !model.CanAssign(cur.Status) {
			return conflict(fmt.Sprintf("A %s shipment can't be reassigned.", strings.ToLower(model.StatusLabel(cur.Status))))
		}
		tenant, err := s.tenantIn(ctx, q, tx, a.TenantID)
		if err != nil {
			return err
		}
		// Read-only mode stops new work, not work under way: a load already
		// assigned can still change hands.
		if cur.Status == model.StatusPending {
			if err := s.requireWritable(ctx, q, tenant); err != nil {
				return err
			}
		}
		driver, err := s.assignableDriver(ctx, q, tenant, driverID, id)
		if err != nil {
			return err
		}
		weight, _ := numericFloat(cur.CargoWeight)
		vid, err := s.assignableVehicle(ctx, q, a.TenantID, vehicleID, driver, id, weight)
		if err != nil {
			return err
		}
		if database.OrZero(cur.DriverID) == driver.ID && database.OrZero(cur.VehicleID) == vid {
			out = cur
			return nil
		}

		status := cur.Status
		if status == model.StatusPending {
			status = model.StatusAssigned
		}
		out, err = s.shipmentData.SetAssignment(ctx, q.Conn(), shipments.Assignment{
			ID: id, TenantID: a.TenantID, DriverID: database.OrNull(driver.ID), VehicleID: database.OrNull(vid), Status: status,
		})
		if err != nil {
			return err
		}

		ev := shipments.Change{
			Type: "assigned", From: cur.Status, To: status, DriverID: driver.ID, Public: cur.Status == model.StatusPending,
			NewDriver: database.OrZero(cur.DriverID) != driver.ID,
		}
		if cur.DriverID != nil && database.OrZero(cur.DriverID) != driver.ID {
			ev.PreviousDriverID = database.OrZero(cur.DriverID)
		}
		if v, err := s.fleet.Vehicle(ctx, q.Conn(), a.TenantID, vid); err == nil {
			ev.Details = map[string]any{"vehicle": v.Plate}
		}
		if err := s.event(ctx, q, tx, a, out, ev); err != nil {
			return err
		}
		return nil
	})
	return out, err
}

// Unassign takes the driver off a shipment that has not left yet.
func (s *ShipmentService) Unassign(ctx context.Context, a Actor, id uuid.UUID) (shipments.Shipment, error) {
	var out shipments.Shipment
	err := s.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		cur, err := s.lock(ctx, q, a.TenantID, id)
		if err != nil {
			return err
		}
		if cur.DriverID == nil {
			out = cur
			return nil
		}
		if !model.CanUnassign(cur.Status) {
			return conflict("The shipment is already on the road. Reassign it to another driver instead.")
		}
		out, err = s.shipmentData.SetAssignment(ctx, q.Conn(), shipments.Assignment{
			ID: id, TenantID: a.TenantID, Status: model.StatusPending,
		})
		if err != nil {
			return err
		}
		if err := s.event(ctx, q, tx, a, out, shipments.Change{
			Type: "unassigned", From: cur.Status, To: model.StatusPending, PreviousDriverID: database.OrZero(cur.DriverID),
		}); err != nil {
			return err
		}
		return nil
	})
	return out, err
}

// assignableDriver loads a driver of this tenant who can take another
// shipment. exclude is the shipment being assigned, which does not count
// against the driver's limit if they already have it.
func (s *ShipmentService) assignableDriver(ctx context.Context, q *db.Queries, tenant db.Tenant, driverID string, exclude uuid.UUID) (db.User, error) {
	id, err := parseUUID(driverID)
	if err != nil {
		return db.User{}, invalid("driver_id", "Choose a driver.")
	}
	// The driver's row is held until the assignment commits, so that two
	// loads given at once are counted one after the other (audit D3).
	if err := s.fleet.LockDriver(ctx, q.Conn(), tenant.ID, id); errors.Is(err, fleet.ErrNoDriver) {
		return db.User{}, invalid("driver_id", "Choose a driver.")
	} else if err != nil {
		return db.User{}, err
	}
	d, err := s.user(ctx, q, tenant.ID, id)
	if err != nil || d.Role != model.RoleDriver {
		return db.User{}, invalid("driver_id", "Choose a driver.")
	}
	if !d.IsActive {
		return db.User{}, invalid("driver_id", d.FullName+" is deactivated.")
	}
	if err := fleetdomain.MayDrive(d.FullName, d.LicenceExpiresOn, s.Today()); err != nil {
		return db.User{}, err
	}
	active, err := s.shipmentData.CountActiveForDriver(ctx, q.Conn(), shipments.DriverCount{DriverID: database.OrNull(d.ID), TenantID: tenant.ID})
	if err != nil {
		return db.User{}, err
	}
	if exclude != uuid.Nil {
		if cur, err := s.shipmentData.Get(ctx, q.Conn(), tenant.ID, exclude); err == nil &&
			database.OrZero(cur.DriverID) == d.ID && model.IsActiveStatus(cur.Status) {
			active--
		}
	}
	if tenant.MaxActivePerDriver > 0 && active >= int64(tenant.MaxActivePerDriver) {
		return db.User{}, invalid("driver_id", fmt.Sprintf(
			"%s already has %d active shipments, the most your company allows. Complete or reassign one, or raise the limit in Settings.",
			d.FullName, active))
	}
	return d, nil
}

// assignableVehicle resolves the vehicle for an assignment of shipment (none
// yet when booking) weighing weightKg: the one chosen, or the driver's usual
// truck. A vehicle out of service, on another driver's trip, or that the
// load would take over its capacity is refused when chosen. The driver's
// usual truck in that state is left off instead, so that assigning the
// driver still works.
func (s *ShipmentService) assignableVehicle(ctx context.Context, q *db.Queries, tenantID uuid.UUID, vehicleID string, driver db.User, shipment uuid.UUID, weightKg float64) (uuid.UUID, error) {
	chosen := strings.TrimSpace(vehicleID) != ""
	refuse := func(msg string) (uuid.UUID, error) {
		if !chosen {
			return uuid.Nil, nil
		}
		return uuid.Nil, invalid("vehicle_id", msg)
	}
	id := database.OrZero(driver.VehicleID)
	if chosen {
		var err error
		if id, err = parseUUID(vehicleID); err != nil {
			return refuse("Choose a vehicle.")
		}
	}
	if id == uuid.Nil {
		return uuid.Nil, nil
	}
	v, err := s.fleet.Vehicle(ctx, q.Conn(), tenantID, id)
	if err != nil {
		return refuse("Choose a vehicle.")
	}
	if !v.InService {
		return refuse(v.Plate + " is out of service.")
	}
	load, err := q.GetVehicleLoad(ctx, db.GetVehicleLoadParams{TenantID: tenantID, VehicleID: database.OrNull(v.ID), DriverID: driver.ID, Exclude: database.OrNull(shipment)})
	if err != nil {
		return uuid.Nil, err
	}
	if load.OtherDriver != "" {
		return refuse(fmt.Sprintf("%s is on %s's trip. Choose another vehicle, or finish or reassign that trip first.", v.Plate, load.OtherDriver))
	}
	if v.CapacityKg > 0 && load.WeightKg+weightKg > v.CapacityKg {
		kg := func(x float64) string { return grouped(int64(math.Round(x))) }
		if load.WeightKg > 0 {
			return refuse(fmt.Sprintf("%s carries up to %s kg and already has %s kg on board: this load would take it to %s kg.",
				v.Plate, kg(v.CapacityKg), kg(load.WeightKg), kg(load.WeightKg+weightKg)))
		}
		return refuse(fmt.Sprintf("%s carries up to %s kg; this load is %s kg.", v.Plate, kg(v.CapacityKg), kg(weightKg)))
	}
	return v.ID, nil
}

func (s *ShipmentService) lock(ctx context.Context, q *db.Queries, tenantID, id uuid.UUID) (shipments.Shipment, error) {
	sh, err := s.shipmentData.GetForUpdate(ctx, q.Conn(), tenantID, id)
	if isNoRows(err) {
		return sh, notFound("Shipment not found.")
	}
	if err == nil {
		err = CheckVersion(ctx, sh.Version)
	}
	return sh, err
}

// ---------------------------------------------------------------------------
// Queries
// ---------------------------------------------------------------------------

// ShipmentFilter narrows the shipment list (FR-031).
type ShipmentFilter struct {
	Statuses    []string
	DriverID    string
	VehicleID   string
	Priority    string
	From, To    *time.Time
	Origin      string
	Destination string
	Query       string
	Sort        string
	Page        int
	PerPage     int
}

// ShipmentSorts are the accepted sort keys: those of ListShipments, and
// created_desc, its order without one.
var ShipmentSorts = []string{
	"created_desc", "created_asc", "updated_desc", "eta_asc", "eta_desc", "status", "status_desc", "priority",
	"customer", "customer_desc", "tracking", "tracking_desc", "driver", "driver_desc", "route", "route_desc",
}

// exportPage is how many shipments a file of them all is read at a time. Each
// page sorts them all again, so it is large.
const exportPage = 5000

// Exported is every shipment a filter finds, in its order, for a file of them,
// from the copy of the database when there is one. Its page is left out. An
// error is the last thing it gives.
func (s *ShipmentService) Exported(ctx context.Context, tenantID uuid.UUID, f ShipmentFilter) iter.Seq2[db.ListShipmentsRow, error] {
	return func(yield func(db.ListShipmentsRow, error) bool) {
		list := listParams(tenantID, f)
		list.RowLimit, list.RowOffset = exportPage, 0
		for {
			var rows []db.ListShipmentsRow
			err := s.pool.FromCopy(ctx, func(ctx context.Context) (err error) {
				rows, err = s.q.ListShipments(ctx, list)
				return err
			})
			if err != nil {
				yield(db.ListShipmentsRow{}, err)
				return
			}
			for _, row := range rows {
				if !yield(row, nil) {
					return
				}
			}
			if len(rows) < exportPage {
				return
			}
			list.RowOffset += exportPage
		}
	}
}

// List returns a page of shipments and the total matching.
func (s *ShipmentService) List(ctx context.Context, tenantID uuid.UUID, f ShipmentFilter) ([]db.ListShipmentsRow, int64, error) {
	list := listParams(tenantID, f)
	rows, err := s.q.ListShipments(ctx, list)
	if err != nil {
		return nil, 0, err
	}
	total, err := s.q.CountShipments(ctx, db.CountShipmentsParams{
		TenantID: list.TenantID, Statuses: list.Statuses, DriverID: list.DriverID, VehicleID: list.VehicleID,
		Priority: list.Priority, DateFrom: list.DateFrom, DateTo: list.DateTo, Origin: list.Origin,
		Destination: list.Destination, Query: list.Query,
	})
	return rows, total, err
}

// listParams are a filter as ListShipments takes it.
func listParams(tenantID uuid.UUID, f ShipmentFilter) db.ListShipmentsParams {
	limit, offset := pageBounds(f.Page, f.PerPage)
	statuses := []string{}
	for _, st := range f.Statuses {
		if model.IsValidStatus(st) {
			statuses = append(statuses, st)
		}
	}
	if !contains(ShipmentSorts, f.Sort) {
		f.Sort = "created_desc"
	}
	var from, to *time.Time
	if f.From != nil {
		from = database.OrNull(*f.From)
	}
	if f.To != nil {
		to = database.OrNull(*f.To)
	}
	var priority *string
	if contains(model.Priorities, f.Priority) {
		priority = &f.Priority
	}
	// Phones are stored as 09…: a number typed as +251… finds them too.
	query := strings.TrimSpace(f.Query)
	if local, err := phone.Normalize(query); err == nil {
		query = local
	}

	return db.ListShipmentsParams{
		TenantID:    tenantID,
		Statuses:    statuses,
		DriverID:    database.OrNull(toUUID(f.DriverID)),
		VehicleID:   database.OrNull(toUUID(f.VehicleID)),
		Priority:    priority,
		DateFrom:    from,
		DateTo:      to,
		Origin:      toText(strings.TrimSpace(f.Origin)),
		Destination: toText(strings.TrimSpace(f.Destination)),
		Query:       toText(escapeLike(query)),
		Sort:        f.Sort,
		RowLimit:    limit,
		RowOffset:   offset,
	}
}

// escapeLike neutralises LIKE wildcards in a search term.
func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// Get loads one shipment of a tenant.
func (s *ShipmentService) Get(ctx context.Context, tenantID, id uuid.UUID) (shipments.Shipment, error) {
	sh, err := s.shipmentData.Get(ctx, s.q.Conn(), tenantID, id)
	if isNoRows(err) {
		return sh, notFound("Shipment not found.")
	}
	return sh, err
}

// ByNumber finds a company's shipment by its tracking number.
func (s *ShipmentService) ByNumber(ctx context.Context, tenantID uuid.UUID, number string) (shipments.Shipment, error) {
	sh, err := s.shipmentData.ByTrackingNumber(ctx, s.q.Conn(), strings.ToUpper(strings.TrimSpace(number)))
	// Another company's shipment is no more to be found than one that
	// doesn't exist.
	if isNoRows(err) || (err == nil && sh.TenantID != tenantID) {
		return shipments.Shipment{}, notFound("Shipment not found.")
	}
	return sh, err
}

// InputOf is a shipment as the booking form would submit it unchanged, for
// Update's caller to change part of.
// A place keeps its coordinates only where they were pinned, so that
// changing a town moves the shipment to that town's centre.
func InputOf(sh shipments.Shipment) ShipmentInput {
	in := ShipmentInput{
		Priority:   sh.Priority,
		OriginCity: deref(sh.OriginCity), OriginAddress: sh.OriginAddress,
		DestinationCity: deref(sh.DestinationCity), DestinationAddress: sh.DestinationAddress,
		CustomerName: sh.CustomerName, CustomerPhone: sh.CustomerPhone,
		ConsigneeName: deref(sh.ConsigneeName), ConsigneePhone: deref(sh.ConsigneePhone),
		CargoDescription: deref(sh.CargoDescription), CargoWeightKg: numericOr(sh.CargoWeight), CargoValue: BirrText(sh.CargoValueSantim),
		CargoPieces: int(derefInt(sh.CargoPieces)), CargoUnit: deref(sh.CargoUnit),
		SpecialInstructions: deref(sh.SpecialInstructions),
		PlannedPickup:       sh.PlannedPickupAt,
	}
	if sh.DestinationPrecise {
		in.DestinationLat, in.DestinationLng = sh.DestinationLat, sh.DestinationLng
	}
	if sh.OriginLat != nil && sh.OriginLng != nil {
		if p, ok := geo.Lookup(deref(sh.OriginCity)); !ok || p.Lat != *sh.OriginLat || p.Lng != *sh.OriginLng {
			in.OriginLat, in.OriginLng = sh.OriginLat, sh.OriginLng
		}
	}
	if sh.EtaManual {
		in.EstimatedDelivery = sh.EstimatedDelivery
	}
	return in
}

// ShipmentDetail is everything the shipment page shows.
type ShipmentDetail struct {
	Shipment shipments.Shipment
	Driver   *db.User
	// LastSync is when the driver's phone last synced.
	LastSync *time.Time
	Vehicle  *fleet.Vehicle
	Events   []shipments.Event
	POD      *db.GetPODByShipmentIDRow
	// Route is the trip's newest routePoints positions, oldest first.
	Route []db.ListShipmentRouteRow
	// RouteCapped says older positions were left out of Route.
	RouteCapped bool
	// Next lists the status changes a dispatcher can make from here.
	Next []string
}

// The shipment page draws a trip's newest 2,000 positions (about a day and a
// half of driving at one a minute). The CSV export has every one.
const (
	routePoints  = 2000
	exportPoints = 200000
)

// Detail assembles the shipment page.
func (s *ShipmentService) Detail(ctx context.Context, tenantID, id uuid.UUID) (*ShipmentDetail, error) {
	return s.detail(ctx, tenantID, id, routePoints)
}

// Overview is Detail with only the last position of the trail, for a
// client that draws the trail from Trail, once, and asks for the rest at
// every change.
func (s *ShipmentService) Overview(ctx context.Context, tenantID, id uuid.UUID) (*ShipmentDetail, error) {
	return s.detail(ctx, tenantID, id, 1)
}

func (s *ShipmentService) detail(ctx context.Context, tenantID, id uuid.UUID, points int32) (*ShipmentDetail, error) {
	sh, err := s.Get(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	d := &ShipmentDetail{Shipment: sh, Next: model.AllowedTransitions(sh.Status, model.ActorDispatcher)}
	if sh.DriverID != nil {
		if u, err := s.user(ctx, s.q, tenantID, *sh.DriverID); err == nil {
			d.Driver = &u
		} else if !IsNotFound(err) {
			return nil, err
		}
		if m, err := s.q.GetSyncMetadata(ctx, *sh.DriverID); err == nil {
			d.LastSync = m.LastSyncAt
		} else if !isNoRows(err) {
			return nil, err
		}
	}
	if sh.VehicleID != nil {
		if v, err := s.fleet.Vehicle(ctx, s.q.Conn(), tenantID, *sh.VehicleID); err == nil {
			d.Vehicle = &v
		} else if !IsNotFound(err) {
			return nil, err
		}
	}
	if d.Events, err = s.Events(ctx, tenantID, id); err != nil {
		return nil, err
	}
	if pod, err := s.q.GetPODByShipmentID(ctx, db.GetPODByShipmentIDParams{ShipmentID: id, TenantID: tenantID}); err == nil {
		d.POD = &pod
	} else if !isNoRows(err) {
		return nil, err
	}
	if d.Route, err = s.route(ctx, sh, points); err != nil {
		return nil, err
	}
	d.RouteCapped = len(d.Route) == int(points)
	return d, nil
}

// Events is a shipment's history, oldest first.
func (s *ShipmentService) Events(ctx context.Context, tenantID, id uuid.UUID) ([]shipments.Event, error) {
	return s.shipmentData.Events(ctx, s.q.Conn(), shipments.EventsQuery{ShipmentID: id, TenantID: tenantID})
}

// Positions is every recorded position of a shipment's trip, oldest first, for
// the location export (AC-030.7), from the copy of the database when there is
// one.
func (s *ShipmentService) Positions(ctx context.Context, tenantID, id uuid.UUID) (sh shipments.Shipment, pts []db.ListShipmentRouteRow, err error) {
	err = s.pool.FromCopy(ctx, func(ctx context.Context) error {
		if sh, err = s.Get(ctx, tenantID, id); err != nil {
			return err
		}
		pts, err = s.route(ctx, sh, exportPoints)
		return err
	})
	return sh, pts, err
}

// Trail is the shipment's GPS trail as its page draws it (the newest
// routePoints positions, oldest first), and whether older ones were left
// out.
func (s *ShipmentService) Trail(ctx context.Context, tenantID, id uuid.UUID) (pts []db.ListShipmentRouteRow, capped bool, err error) {
	sh, err := s.Get(ctx, tenantID, id)
	if err != nil {
		return nil, false, err
	}
	pts, err = s.route(ctx, sh, routePoints)
	return pts, len(pts) == routePoints, err
}

func (s *ShipmentService) route(ctx context.Context, sh shipments.Shipment, max int32) ([]db.ListShipmentRouteRow, error) {
	start, end := shipmentWindow(sh, s.now())
	since := start // the load may be booked after it left
	if sh.CreatedAt.Before(since) {
		since = sh.CreatedAt
	}
	return s.q.ListShipmentRoute(ctx, db.ListShipmentRouteParams{
		TenantID: sh.TenantID, ShipmentID: sh.ID, DriverID: sh.DriverID,
		NotBefore: since, WindowStart: start, WindowEnd: end, MaxPoints: max,
	})
}

// shipmentWindow is the span during which the shipment was on its driver's
// truck, for attributing the driver's GPS track to it.
func shipmentWindow(sh shipments.Shipment, now time.Time) (time.Time, time.Time) {
	start := sh.CreatedAt
	if sh.PickedUpAt != nil {
		start = *sh.PickedUpAt
	}
	end := now
	if sh.ActualDelivery != nil {
		end = *sh.ActualDelivery
	} else if model.IsFinalStatus(sh.Status) && sh.StatusChangedAt != nil {
		end = *sh.StatusChangedAt
	}
	return start, end
}

// Activity is the dashboard's recent-events feed.
func (s *ShipmentService) Activity(ctx context.Context, tenantID uuid.UUID, limit int32) ([]shipments.ActivityEntry, error) {
	return s.shipmentData.Activity(ctx, s.q.Conn(), shipments.ActivityQuery{TenantID: tenantID, Limit: limit})
}

// StatusCounts returns how many shipments are in each status.
func (s *ShipmentService) StatusCounts(ctx context.Context, tenantID uuid.UUID) (map[string]int64, error) {
	rows, err := s.shipmentData.CountByStatus(ctx, s.q.Conn(), tenantID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(rows))
	for _, r := range rows {
		out[r.Status] = r.Total
	}
	return out, nil
}

// DeliveredSince counts deliveries since a moment, for "delivered today".
func (s *ShipmentService) DeliveredSince(ctx context.Context, tenantID uuid.UUID, since time.Time) (int64, error) {
	return s.shipmentData.CountDeliveredSince(ctx, s.q.Conn(), shipments.DeliveredSince{TenantID: tenantID, ActualDelivery: database.OrNull(since)})
}

// ---------------------------------------------------------------------------
// History
// ---------------------------------------------------------------------------

// event records a change in a shipment's history and publishes it, in the
// transaction of the change, which fails without it. sh is the shipment as it
// is after the change.
func (s *ShipmentService) event(ctx context.Context, q *db.Queries, tx *database.Tx, a Actor, sh shipments.Shipment, e shipments.Change) error {
	_, err := s.record(ctx, q, tx, a, sh, e)
	return err
}

// record is event, and says whether the change is new: false when the device
// sent it before.
func (s *ShipmentService) record(ctx context.Context, q *db.Queries, tx *database.Tx, a Actor, sh shipments.Shipment, e shipments.Change) (bool, error) {
	if e.OccurredAt.IsZero() {
		e.OccurredAt = s.now()
	}
	// The company rides on the event, read once in the transaction
	// (audit D9).
	if e.Company.ID == uuid.Nil {
		t, err := s.tenantIn(ctx, q, tx, sh.TenantID)
		if err != nil {
			return false, err
		}
		e.Company = tenancy.Tenant(t)
	}
	fresh, err := s.shipmentData.Record(ctx, tx, a, sh, e)
	if err != nil {
		return false, fmt.Errorf("record shipment event %s: %w", e.Type, err)
	}
	return fresh, nil
}

// liveShipment tells the company's dashboards that a shipment changed,
// once the change has committed: it subscribes to shipment.* on the bus.
// change is what happened (the event's type); the dashboard fetches what
// it shows again.
func (c *core) liveShipment(_ context.Context, ev events.Event) {
	m, ok := ev.Payload.(shipments.Changed)
	if !ok {
		return
	}
	c.publish(ev.TenantID, "shipment", map[string]any{
		"id":              m.ShipmentID,
		"tracking_number": m.TrackingNumber,
		"status":          m.Status,
		"status_label":    model.StatusLabel(m.Status),
		"change":          m.Type,
	})
}

// Tracking numbers look like ET-20261028-7K3M9QX2PA. The ten-character code
// uses Crockford's alphabet, which drops letters easily misread or misheard
// between 1/I/L and 0/O: customers read these out over the phone and receive
// them by SMS. 32^10 (~2^50) codes per day keep them unguessable, which
// matters because the tracking page is public.
const trackingAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

func newTrackingNumber(day time.Time) string {
	code := make([]byte, 10)
	if _, err := rand.Read(code); err != nil {
		panic(fmt.Sprintf("crypto/rand: %v", err))
	}
	// 256 is a multiple of 32, so the modulo adds no bias.
	for i, b := range code {
		code[i] = trackingAlphabet[b%32]
	}
	return "ET-" + day.Format("20060102") + "-" + string(code)
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func derefInt(p *int32) int32 {
	if p == nil {
		return 0
	}
	return *p
}

// ParsePieces reads a piece count as people write it: "152 bales",
// "152", "1,200 bags". Empty is no count.
func ParsePieces(s string) (int, string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, "", nil
	}
	i := 0
	for i < len(s) && (s[i] >= '0' && s[i] <= '9' || s[i] == ',') {
		i++
	}
	n, err := strconv.Atoi(strings.ReplaceAll(s[:i], ",", ""))
	if err != nil || n <= 0 {
		return 0, "", invalid("cargo_pieces", "Start with how many, e.g. 152 bales.")
	}
	return n, strings.TrimSpace(s[i:]), nil
}

// FormatPieces writes a piece count back the way ParsePieces reads it.
func FormatPieces(n *int32, unit *string) string {
	if n == nil || *n <= 0 {
		return ""
	}
	out := strconv.FormatInt(int64(*n), 10)
	if u := deref(unit); u != "" {
		out += " " + u
	}
	return out
}
