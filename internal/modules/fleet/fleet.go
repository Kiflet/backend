// Package fleet is the fleet module (docs/architecture.md, section 4): the
// vehicles, their papers, and the drivers' profile (their usual vehicle, their
// licence and the settings of their app). It owns vehicles and those columns
// of users; the rest of users is identity's.
//
// This package is what other modules may use of it: its types and errors. The
// rules are in domain, the use cases in app and the API's operations in http.
package fleet

import (
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/platform/apperror"
)

var (
	// ErrNoVehicle is a vehicle that isn't there, or isn't the company's.
	ErrNoVehicle = apperror.NotFound("Vehicle not found.")
	// ErrNoDriver is a driver who isn't there, or isn't the company's.
	ErrNoDriver = apperror.NotFound("Driver not found.")
)

// Vehicle is a company's vehicle.
type Vehicle struct {
	domain.Vehicle
	ID uuid.UUID
	// Version is raised by every change (internal/platform/versions).
	Version int32
}

// AppSettings are the settings a driver chooses in their app. Nil leaves one
// as it is.
type AppSettings struct {
	Language     *string
	BatterySaver *bool
	Vibrate      *bool
}

// Load is a load that a vehicle or a driver has carried.
type Load struct {
	ID             uuid.UUID
	TrackingNumber string
	Customer       string
	// Driver is empty for a load no driver was given.
	Driver              *string
	Origin, Destination string
	Status              string
	CreatedAt           time.Time
	DeliveredAt         *time.Time
}

// DriverRecord is what a driver has carried, and how it went.
type DriverRecord struct {
	// Active are the loads they have now.
	Active             int64
	DeliveredToday     int64
	DeliveredThisMonth int64
	DeliveredInAll     int64
	// Lately is their work of the last while.
	Lately Work
}

// Work is how the loads that a driver was given over a while went.
type Work struct {
	Delivered int64
	// WithDueTime are those delivered that were due at a time, and OnTime those
	// of them that weren't late.
	WithDueTime int64
	OnTime      int64
	// Issues are those that something went wrong with on the road.
	Issues int64
	// AverageHours is how long one was on the road; zero when none was
	// delivered.
	AverageHours float64
}

// OnTimeRate is the share of what was due at a time that wasn't late; nil when
// nothing was.
func (w Work) OnTimeRate() *float64 {
	if w.WithDueTime == 0 {
		return nil
	}
	return new(float64(w.OnTime) / float64(w.WithDueTime))
}

// Position is where a driver's phone last was.
type Position struct {
	Lat, Lng float64
	// SpeedKph is nil when the phone didn't say.
	SpeedKph *float64
	At       time.Time
}

// Places are how many active drivers a company's plan allows it.
type Places struct {
	Used    int64
	Allowed int32
	// Plan is what the plan is called.
	Plan string
}

// PaperReminder is a paper that runs out, for the office to be told of.
type PaperReminder struct {
	domain.Reminder
	TenantID uuid.UUID
	Paper    domain.Paper
	// SubjectID is the driver whose licence it is, or the vehicle.
	SubjectID uuid.UUID
}
