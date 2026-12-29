// Package domain is the fleet module's rules: what a vehicle is, how long its
// papers and a driver's licence hold, and what each of them is doing now. It
// reads no database, no request and no clock.
package domain

import (
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// VehicleType is a kind of vehicle. Its words are internal/platform/text's
// (office.vehicle_type.*), as for every code.
type VehicleType string

// The kinds of vehicle a fleet registers.
const (
	Pickup       VehicleType = "pickup"
	LightTruck   VehicleType = "light_truck"
	MediumTruck  VehicleType = "medium_truck"
	HeavyTruck   VehicleType = "heavy_truck"
	Trailer      VehicleType = "trailer"
	Tanker       VehicleType = "tanker"
	Refrigerated VehicleType = "refrigerated"
	Van          VehicleType = "van"
)

// VehicleTypes are every kind, in the order they are offered.
var VehicleTypes = []VehicleType{
	Pickup, LightTruck, MediumTruck, HeavyTruck, Trailer, Tanker, Refrigerated, Van,
}

const (
	maxPlate      = 20
	maxCapacityKg = 100_000
)

// Vehicle is what is recorded about a vehicle.
type Vehicle struct {
	Plate string
	// Type is empty when it isn't recorded, and CapacityKg zero.
	Type       VehicleType
	CapacityKg float64
	// InService is false for a vehicle that no load can be given to.
	InService bool
	// InsuredUntil and InspectionDue are the last days its insurance and its
	// annual inspection (ቦሎ) hold; nil when not recorded.
	InsuredUntil  *time.Time
	InspectionDue *time.Time
}

// Details are what the office gives of a vehicle, not checked yet. A date is
// a day (2026-12-02), empty for none.
type Details struct {
	Plate         string
	Type          string
	CapacityKg    float64
	InService     bool
	InsuredUntil  string
	InspectionDue string
}

// Details are the vehicle's as the office would give them, for a change to
// some of them.
func (v Vehicle) Details() Details {
	return Details{
		Plate: v.Plate, Type: string(v.Type), CapacityKg: v.CapacityKg, InService: v.InService,
		InsuredUntil: DateOnly(v.InsuredUntil), InspectionDue: DateOnly(v.InspectionDue),
	}
}

// Check is the vehicle the details describe, or an error that names every
// field at fault as the API calls it.
func (d Details) Check() (Vehicle, error) {
	v := Vehicle{
		Plate: normalisePlate(d.Plate), Type: VehicleType(d.Type), CapacityKg: d.CapacityKg, InService: d.InService,
	}
	var bad apperror.Problems
	switch {
	case v.Plate == "":
		bad.Add("plate", "Enter the plate number.")
	case utf8.RuneCountInString(v.Plate) > maxPlate:
		bad.Add("plate", "That plate number is too long.")
	}
	if v.Type != "" && !slices.Contains(VehicleTypes, v.Type) {
		bad.Add("type", "Choose a vehicle type.")
	}
	if d.CapacityKg < 0 || d.CapacityKg > maxCapacityKg {
		bad.Add("capacity_kg", "Enter a capacity between 0 and 100,000 kg.")
	}
	var err error
	if v.InsuredUntil, err = ParseDay("insurance_expires_on", "the insurance runs out", d.InsuredUntil); err != nil {
		bad.AddErr(err)
	}
	if v.InspectionDue, err = ParseDay("inspection_due_on", "the inspection is due", d.InspectionDue); err != nil {
		bad.AddErr(err)
	}
	return v, bad.Err()
}

// normalisePlate is a plate as it is kept: upper case, single spaces.
func normalisePlate(s string) string {
	return strings.ToUpper(strings.Join(strings.Fields(s), " "))
}
