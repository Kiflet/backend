package domain

import (
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/geo"
)

// Filter is what a report covers: a period and, when they are asked for, one driver and the
// loads from a town, to a town or both (FR-034 AC-034.5).
type Filter struct {
	Period
	// DriverID is zero for every driver.
	DriverID uuid.UUID
	// Origin and Destination are empty for every town.
	Origin, Destination string
}

// Town is a town as the loads have it, by any of its names: Nazret is Adama. One that we don't
// know stays as it was typed.
func Town(typed string) string {
	typed = strings.Join(strings.Fields(typed), " ")
	if known, ok := geo.Lookup(typed); ok {
		return known.Name
	}
	return typed
}

// Report is how the deliveries of a period went.
type Report struct {
	Filter  Filter
	Summary Summary
	// Days are every one of the period, those without a delivery too.
	Days []Column
	// Drivers are every active one, and any other who delivered.
	Drivers []Driver
	// Routes and Customers are the 20 with the most loads.
	Routes        []Route
	Customers     []Customer
	Cancellations []Cancellation
}

// Trips are some deliveries, and how they went.
type Trips struct {
	Delivered int64
	// WithDueTime are those that were due at a time, and OnTime those of them that weren't
	// late.
	WithDueTime int64
	OnTime      int64
	// Hours is how long one took from its departure, on average.
	Hours float64
}

// OnTimeRate is the share of what was due at a time that wasn't late; nil when nothing was.
func (t Trips) OnTimeRate() *float64 {
	if t.WithDueTime == 0 {
		return nil
	}
	return new(float64(t.OnTime) / float64(t.WithDueTime))
}

// AverageHours are Hours; nil when nothing was delivered.
func (t Trips) AverageHours() *float64 {
	if t.Hours <= 0 {
		return nil
	}
	return &t.Hours
}

// Summary is the whole period.
type Summary struct {
	Trips
	Booked int64
	// WithProof are the deliveries with a signature or a photo.
	WithProof int64
	// Issues are the loads that something went wrong with.
	Issues    int64
	Cancelled int64
}

// Driver is what one driver did.
type Driver struct {
	Trips
	ID     uuid.UUID
	Name   string
	Issues int64
}

// Route is what was carried from one town to another.
type Route struct {
	Trips
	Origin, Destination string
}

// Customer is what was carried for one.
type Customer struct {
	Name, Phone string
	Booked      int64
	Delivered   int64
	LastBooked  time.Time
}

// Cancellation is how many loads were cancelled for a reason.
type Cancellation struct {
	Reason string
	Loads  int64
	// OnRoad are those whose cargo had left: each cost a trip.
	OnRoad int64
}
