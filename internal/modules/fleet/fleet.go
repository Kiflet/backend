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

// Load is a load that a vehicle has carried.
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

// PaperReminder is a paper that runs out, for the office to be told of.
type PaperReminder struct {
	domain.Reminder
	TenantID uuid.UUID
	Paper    domain.Paper
	// SubjectID is the driver whose licence it is, or the vehicle.
	SubjectID uuid.UUID
}
