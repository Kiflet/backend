package domain

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ImportColumn is a column that an import reads.
type ImportColumn struct {
	// Name is its heading, as the template and the shipments' own export spell it.
	Name     string
	Required bool
	Help     string

	// field is what the check of a booking calls it, if it can be at fault.
	field string
	// aliases are other headings it goes by, in plain letters and digits.
	aliases []string
	// example is what the template has under it.
	example string
	// read puts a cell in the booking, or says what is wrong with it.
	read func(b *Booking, cell string, zone *time.Location) (problem string)
}

// is says whether a heading, in plain letters and digits, is the column's.
func (c ImportColumn) is(heading string) bool {
	return plain(c.Name) == heading || slices.Contains(c.aliases, heading)
}

func (c ImportColumn) same(other *ImportColumn) bool { return other != nil && other.Name == c.Name }

// ImportColumns are the columns of an import file, in the template's order. Any
// other column of a file is ignored, so that the shipments' own export can be
// edited and sent back.
func ImportColumns() []ImportColumn {
	return slices.Concat(importRoute, importPeople, importCargo, importTimes)
}

var importRoute = []ImportColumn{
	{
		Name: "Origin", Required: true, Help: "A town from the list, as on the booking form",
		field: "origin_city", aliases: []string{"origincity", "from", "fromcity"}, example: "Addis Ababa",
		read: words(func(b *Booking, cell string) { b.Origin.Town = cell }),
	},
	{
		Name: "Origin address", Help: "Where in the town to collect",
		aliases: []string{"fromaddress"}, example: "Kality depot, gate 2",
		read: words(func(b *Booking, cell string) { b.Origin.Address = cell }),
	},
	{
		Name: "Destination", Required: true, Help: "A town from the list",
		field: "destination_city", aliases: []string{"destinationcity", "to", "tocity"}, example: "Hawassa",
		read: words(func(b *Booking, cell string) { b.Destination.Town = cell }),
	},
	{
		Name: "Destination address", Help: "Where in the town to deliver",
		aliases: []string{"toaddress"}, example: "Lakeside store",
		read: words(func(b *Booking, cell string) { b.Destination.Address = cell }),
	},
}

var importPeople = []ImportColumn{
	{
		Name: "Customer", Required: true, Help: "Who booked the shipment",
		field: "customer_name", aliases: []string{"customername"}, example: "Abyssinia Traders",
		read: words(func(b *Booking, cell string) { b.Customer.Name = cell }),
	},
	{
		Name: "Customer phone", Required: true, Help: "09… or +251…",
		field: "customer_phone", example: "0911223344",
		read: words(func(b *Booking, cell string) { b.Customer.Phone = cell }),
	},
	{
		Name: "Receiver", Help: "Who takes delivery, if not the customer",
		field: "consignee_name", aliases: []string{"receivername", "consignee", "consigneename"},
		example: "Lakeside Hardware",
		read:    words(func(b *Booking, cell string) { b.Receiver.Name = cell }),
	},
	{
		Name: "Receiver phone", Help: "Needed with a receiver",
		field: "consignee_phone", aliases: []string{"consigneephone"}, example: "0913220011",
		read: words(func(b *Booking, cell string) { b.Receiver.Phone = cell }),
	},
}

var importCargo = []ImportColumn{
	{
		Name: "Cargo", Help: "What is carried",
		aliases: []string{"cargodescription"}, example: "Cement",
		read: words(func(b *Booking, cell string) { b.Cargo.Description = cell }),
	},
	{
		Name: "Pieces", Help: "How many, and of what: 152 bales",
		field: "cargo_pieces", aliases: []string{"piececount", "cargopieces", "quantity", "qty"}, example: "200 bags",
		read: words(func(b *Booking, cell string) { b.Cargo.Counted = cell }),
	},
	{
		Name: "Weight (kg)", field: "cargo_weight", aliases: []string{"weight", "cargoweight"}, example: "10000",
		read: func(b *Booking, cell string, _ *time.Location) string {
			var err error
			if b.Cargo.WeightKg, err = strconv.ParseFloat(strings.ReplaceAll(cell, ",", ""), 64); err != nil {
				b.Cargo.WeightKg = 0
				return fmt.Sprintf("The weight %q is not a number.", cell)
			}
			return ""
		},
	},
	{
		Name: "Value (ETB)", field: "cargo_value", aliases: []string{"value", "cargovalue"}, example: "180000",
		read: words(func(b *Booking, cell string) { b.Cargo.Value = cell }),
	},
}

var importTimes = []ImportColumn{
	{
		Name: "Priority", Help: "normal, high or urgent; normal when empty", field: "priority", example: "normal",
		read: words(func(b *Booking, cell string) { b.Priority = strings.ToLower(cell) }),
	},
	{
		Name: "Pickup", Help: "When the load is collected, as 2026-11-20 08:00",
		field: "planned_pickup", aliases: []string{"plannedpickup"}, example: "2026-11-20 08:00",
		read: moment("The pickup time", func(b *Booking) **time.Time { return &b.Pickup }),
	},
	{
		Name: "Due", Help: "When it must arrive; estimated from the route when empty", field: "estimated_delivery",
		read: moment("The due time", func(b *Booking) **time.Time { return &b.Due }),
	},
	{
		Name: "Instructions", Help: "For the driver",
		aliases: []string{"specialinstructions"}, example: "Call before arriving",
		read: words(func(b *Booking, cell string) { b.Instructions = cell }),
	},
}

// words reads a cell that is kept as it is.
func words(set func(b *Booking, cell string)) func(*Booking, string, *time.Location) string {
	return func(b *Booking, cell string, _ *time.Location) string {
		set(b, cell)
		return ""
	}
}

// moment reads a cell with a date and a time in it, which a spreadsheet may write
// in several ways. what is what it says the time of.
func moment(what string, of func(b *Booking) **time.Time) func(*Booking, string, *time.Location) string {
	return func(b *Booking, cell string, zone *time.Location) string {
		for _, layout := range []string{
			"2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02T15:04:05",
			"02/01/2006 15:04", "2006-01-02",
		} {
			if t, err := time.ParseInLocation(layout, cell, zone); err == nil {
				*of(b) = &t
				return ""
			}
		}
		return fmt.Sprintf("%s %q is not a date and time: write it as 2026-11-20 08:00.", what, cell)
	}
}
