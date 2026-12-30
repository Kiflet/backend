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

// Driver is a driver as whoever gives them loads knows them.
type Driver struct {
	ID     uuid.UUID
	Name   string
	Active bool
	// LicenceUntil is the last day that their licence holds; nil when it isn't
	// recorded.
	LicenceUntil *time.Time
	// VehicleID is their usual vehicle; nil for a driver without one.
	VehicleID *uuid.UUID
}

// MayDrive refuses to give a load to a driver whose licence has run out by
// today.
func (d Driver) MayDrive(today time.Time) error {
	return domain.MayDrive(d.Name, d.LicenceUntil, today)
}

// LicenceLapsed says whether the driver's licence has run out by today.
func (d Driver) LicenceLapsed(today time.Time) bool {
	return domain.StateOn(d.LicenceUntil, today) == domain.PaperLapsed
}

// DriverToAssign is an active driver, to choose from for a load.
type DriverToAssign struct {
	Driver
	// Loads are how many they have, on the road or waiting to leave.
	Loads int64
}

// Names are everyone who drives or has driven for a company, and every vehicle it
// has or had: what its loads can be looked for by.
type Names struct {
	Drivers  []DriverName
	Vehicles []VehicleName
}

// DriverName is a driver by name.
type DriverName struct {
	ID   uuid.UUID
	Name string
	// Active is false once they have left.
	Active bool
}

// VehicleName is a vehicle by its plate.
type VehicleName struct {
	ID    uuid.UUID
	Plate string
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

// Paper is one that a driver or a vehicle can't be on the road without.
type Paper = domain.Paper

// The papers: a driver's licence, and a vehicle's insurance and inspection.
const (
	Licence    = domain.Licence
	Insurance  = domain.Insurance
	Inspection = domain.Inspection
)

// PaperReminder is a paper that runs out, for the office to be told of.
type PaperReminder struct {
	domain.Reminder
	TenantID uuid.UUID
	Paper    Paper
	// SubjectID is the driver whose licence it is, or the vehicle.
	SubjectID uuid.UUID
}
