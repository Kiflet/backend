package domain

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/platform/money"
	"github.com/kiflet/backend/internal/platform/phone"
)

// What a booking may hold.
const (
	maxName         = 200
	maxWeightKg     = 200_000
	maxPieces       = 1_000_000
	maxUnit         = 30
	maxDescription  = 500
	maxInstructions = 1000
	// maxCargoValue is what a load's cargo must be worth less than, in santim: a
	// trillion birr.
	maxCargoValue = 100_000_000_000_000
	// samePlaceMetres is how near two pins are the same place, when their
	// addresses are the same too.
	samePlaceMetres = 50
	// nearTownMetres is how near a town a pin is said to be in it.
	nearTownMetres = 30_000
)

// Booking is what the office gives of a shipment, not checked yet.
type Booking struct {
	// Priority is one of Priorities; empty is PriorityNormal.
	Priority            string
	Origin, Destination Place
	Customer            Party
	// Receiver is who takes delivery, when that isn't the customer: their name
	// and their number, or neither.
	Receiver     Party
	Cargo        Cargo
	Instructions string
	// Pickup is when the load is to be collected, if that is agreed. The arrival
	// is estimated from then.
	Pickup *time.Time
	// Due is when it must arrive; without it, that is estimated.
	Due *time.Time

	// dueKept: Due is the one the shipment had, which may have passed (KeepDue).
	dueKept bool
}

// Place is where a load is collected or delivered: a town, an address in it, and
// a pin on the map if there is one.
type Place struct {
	Town    string
	Address string
	Pin     *Pin
}

// Pin is a point on the map.
type Pin struct{ Lat, Lng float64 }

// PinAt is the pin at a point; none unless both halves are given. Zero and zero,
// which is in the sea, is how a form sends none.
func PinAt(lat, lng *float64) *Pin {
	if lat == nil || lng == nil || *lat == 0 && *lng == 0 {
		return nil
	}
	return &Pin{Lat: *lat, Lng: *lng}
}

// Party is a customer or a receiver.
type Party struct{ Name, Phone string }

// Cargo is what is carried, as it is typed.
type Cargo struct {
	Description string
	WeightKg    float64
	// Value is what it is worth, in birr as typed ("2,875.50"); empty when that
	// isn't said.
	Value string
	// Pieces is how many pieces it is, 0 when they weren't counted, and Unit what
	// they are ("bales").
	Pieces int
	Unit   string
	// Counted is the pieces as typed ("152 bales"), in place of the two.
	Counted string
}

// Details are a booking's, checked: what its shipment keeps.
type Details struct {
	Priority            string
	Origin, Destination Location
	Customer            Party
	// Receiver is nil when the customer takes delivery.
	Receiver     *Party
	Goods        Goods
	Instructions string
	Pickup       *time.Time
	// Due is when the office said it must arrive.
	Due *time.Time
}

// Location is a place found on the map.
type Location struct {
	// Town is empty for a pin far from any we know.
	Town     string
	Address  string
	Lat, Lng float64
	// Precise is whether it was pinned. A town alone is at its centre.
	Precise bool
}

// Goods are what is carried, checked. What wasn't said of them is zero.
type Goods struct {
	Description string
	WeightKg    float64
	ValueSantim int64
	Pieces      int
	Unit        string
}

// KeepDue lets the booking keep the time that its shipment is due at already,
// though that may have passed: a late load's other details can still be
// changed. A form writes times to the minute.
func (b *Booking) KeepDue(was *time.Time) {
	b.dueKept = was != nil && b.Due != nil && b.Due.Truncate(time.Minute).Equal(was.Truncate(time.Minute))
}

// Check is what the booking's shipment keeps, or an error that names every field
// at fault as the API calls it.
func (b Booking) Check(now time.Time) (Details, error) {
	var bad apperror.Problems
	d := Details{Priority: cmp.Or(strings.TrimSpace(b.Priority), PriorityNormal)}
	if !slices.Contains(Priorities, d.Priority) {
		bad.Add("priority", "Choose a priority.")
	}
	d.Origin, d.Destination = b.checkPlaces(&bad)
	d.Customer, d.Receiver = b.checkPeople(&bad)
	d.Goods = b.Cargo.check(&bad)
	d.Instructions = shorten(b.Instructions, maxInstructions)
	d.Pickup, d.Due = b.checkTimes(now, &bad)
	return d, bad.Err()
}

func (b Booking) checkPlaces(bad *apperror.Problems) (origin, destination Location) {
	origin, from := b.Origin.locate("origin_city", bad)
	destination, to := b.Destination.locate("destination_city", bad)
	if from && to && strings.EqualFold(origin.Address, destination.Address) &&
		geo.DistanceMeters(origin.Lat, origin.Lng, destination.Lat, destination.Lng) < samePlaceMetres {
		bad.Add("destination_city", "The destination is the same as the origin.")
	}
	return origin, destination
}

// locate finds the place on the map. A pin is used as it is given; a town alone
// is its centre, which is enough for the map, for the arrival and to check a
// delivery to the town. False is a place that can't be found, which bad says of
// the field.
func (p Place) locate(field string, bad *apperror.Problems) (Location, bool) {
	town, address := strings.TrimSpace(p.Town), strings.TrimSpace(p.Address)
	known, ok := geo.Lookup(town)
	if p.Pin == nil {
		switch {
		case town == "":
			bad.Add(field, "Choose a town.")
			return Location{}, false
		case !ok:
			bad.Add(field, fmt.Sprintf("We don't have %q in our list of towns. "+
				"Pick one from the list, or drop a pin on the map.", town))
			return Location{}, false
		}
		return Location{Town: known.Name, Address: cmp.Or(address, known.Name), Lat: known.Lat, Lng: known.Lng}, true
	}
	if !geo.InServiceArea(p.Pin.Lat, p.Pin.Lng) {
		bad.Add(field, "That map point is outside the area we serve.")
		return Location{}, false
	}
	if ok {
		town = known.Name
	} else if near, metres := geo.Nearest(p.Pin.Lat, p.Pin.Lng); metres < nearTownMetres {
		town = near.Name
	}
	return Location{Town: town, Address: cmp.Or(address, town), Lat: p.Pin.Lat, Lng: p.Pin.Lng, Precise: true}, true
}

func (b Booking) checkPeople(bad *apperror.Problems) (customer Party, receiver *Party) {
	customer.Name = strings.TrimSpace(b.Customer.Name)
	switch {
	case customer.Name == "":
		bad.Add("customer_name", "Enter the customer's name.")
	case utf8.RuneCountInString(customer.Name) > maxName:
		bad.Add("customer_name", "That name is too long.")
	}
	var err error
	if customer.Phone, err = phone.Normalize(b.Customer.Phone); err != nil {
		bad.Add("customer_phone", err.Error())
	}
	return customer, b.checkReceiver(customer, bad)
}

func (b Booking) checkReceiver(customer Party, bad *apperror.Problems) *Party {
	name, number := strings.TrimSpace(b.Receiver.Name), strings.TrimSpace(b.Receiver.Phone)
	switch {
	case name == "" && number == "":
		return nil
	case name == "":
		bad.Add("consignee_name", "Enter the receiver's name, or clear their phone number.")
		return nil
	case utf8.RuneCountInString(name) > maxName:
		bad.Add("consignee_name", "That name is too long.")
		return nil
	case number == "":
		bad.Add("consignee_phone", "Enter the receiver's phone number, or clear their name.")
		return nil
	}
	number, err := phone.Normalize(number)
	if err != nil {
		bad.Add("consignee_phone", err.Error())
		return nil
	}
	if number == customer.Phone {
		bad.Add("consignee_phone", "That is the customer's number. "+
			"Leave the receiver empty when the customer takes delivery.")
		return nil
	}
	return &Party{Name: name, Phone: number}
}

func (c Cargo) check(bad *apperror.Problems) Goods {
	g := Goods{Description: shorten(c.Description, maxDescription), WeightKg: c.WeightKg}
	if c.WeightKg < 0 || math.IsNaN(c.WeightKg) || c.WeightKg > maxWeightKg {
		bad.Add("cargo_weight", "Enter a weight between 0 and 200,000 kg.")
	}
	var err error
	if g.ValueSantim, err = money.Parse(c.Value); err != nil || g.ValueSantim < 0 || g.ValueSantim >= maxCargoValue {
		bad.Add("cargo_value", "Enter the value in birr, with at most two decimals.")
	}
	g.Pieces, g.Unit = c.count(bad)
	return g
}

// count is how many pieces the cargo is, and what they are.
func (c Cargo) count(bad *apperror.Problems) (pieces int, unit string) {
	if c.Counted != "" {
		var err error
		if c.Pieces, c.Unit, err = ParsePieces(c.Counted); err != nil {
			bad.Add("cargo_pieces", err.Error())
			return 0, ""
		}
	}
	unit = strings.TrimSpace(c.Unit)
	switch {
	case c.Pieces < 0 || c.Pieces > maxPieces:
		bad.Add("cargo_pieces", "Enter a number of pieces up to 1,000,000.")
	case c.Pieces > 0 && utf8.RuneCountInString(unit) > maxUnit:
		bad.Add("cargo_pieces", "Name the pieces in 30 letters or fewer, e.g. bags or bales.")
	case c.Pieces == 0 && unit != "":
		bad.Add("cargo_pieces", "Enter how many, e.g. 152 bales.")
	}
	return c.Pieces, unit
}

// ParsePieces reads a count of pieces as people write it: "152 bales", "152",
// "1,200 bags". Empty is no count.
func ParsePieces(typed string) (pieces int, unit string, err error) {
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return 0, "", nil
	}
	unit = strings.TrimLeft(typed, "0123456789,")
	count := strings.ReplaceAll(strings.TrimSuffix(typed, unit), ",", "")
	pieces, err = strconv.Atoi(count)
	if err != nil || pieces <= 0 {
		return 0, "", apperror.Invalid("cargo_pieces", "Start with how many, e.g. 152 bales.")
	}
	return pieces, strings.TrimSpace(unit), nil
}

func (b Booking) checkTimes(now time.Time, bad *apperror.Problems) (pickup, due *time.Time) {
	if b.Pickup != nil && !b.Pickup.IsZero() {
		if b.Pickup.After(now.AddDate(1, 0, 0)) {
			bad.Add("planned_pickup", "The pickup is more than a year away.")
		} else {
			pickup = b.Pickup
		}
	}
	if b.Due == nil || b.Due.IsZero() {
		return pickup, nil
	}
	switch {
	case !b.dueKept && b.Due.Before(now.Add(-24*time.Hour)):
		bad.Add("estimated_delivery", "The estimated delivery is in the past.")
	case pickup != nil && b.Due.Before(*pickup):
		bad.Add("estimated_delivery", "The estimated delivery is before the pickup.")
	default:
		due = b.Due
	}
	return pickup, due
}

// Leaves is when the trip is expected to begin: at the pickup that was agreed,
// unless that has passed.
func (d Details) Leaves(now time.Time) time.Time {
	if d.Pickup != nil && d.Pickup.After(now) {
		return *d.Pickup
	}
	return now
}

// shorten is a text without the space around it, cut at a number of letters.
func shorten(s string, letters int) string {
	if utf8.RuneCountInString(s) > letters {
		s = string([]rune(s)[:letters])
	}
	return strings.TrimSpace(s)
}
