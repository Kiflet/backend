// Package domain is the fleet module's rules, without I/O.
package domain

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/text"
)

// VehicleTypes are the kinds of vehicle a fleet registers.
var VehicleTypes = []string{"pickup", "light_truck", "medium_truck", "heavy_truck", "trailer", "tanker", "refrigerated", "van"}

// VehicleTypeLabel is the display name of a vehicle type code.
func VehicleTypeLabel(code string) string {
	return text.Label(text.English, text.Office, text.KindVehicleType, code)
}

// VehicleForm is the add/edit vehicle form.
type VehicleForm struct {
	PlateNumber string
	VehicleType string
	CapacityKg  float64
	Active      bool
	// InsuranceExpires and InspectionDue are the last days the insurance
	// and the annual inspection (ቦሎ) are valid, as 2026-12-02; empty when
	// not recorded.
	InsuranceExpires string
	InspectionDue    string
}

// Vehicle is a vehicle form checked, as it is stored.
type Vehicle struct {
	Plate      string
	Type       *string
	CapacityKg pgtype.Numeric
	Active     bool
	Insurance  pgtype.Date
	Inspection pgtype.Date
}

// NormalisePlate is a plate number as stored: upper case, single spaces.
func NormalisePlate(s string) string {
	return strings.ToUpper(strings.Join(strings.Fields(s), " "))
}

// Clean checks a vehicle form, answering with every field at fault.
func (f VehicleForm) Clean() (Vehicle, error) {
	v := Vehicle{Plate: NormalisePlate(f.PlateNumber), Active: f.Active}
	var bad apperror.Problems
	switch {
	case v.Plate == "":
		bad.Add("plate_number", "Enter the plate number.")
	case utf8.RuneCountInString(v.Plate) > 20:
		bad.Add("plate_number", "That plate number is too long.")
	}
	if f.VehicleType != "" {
		if !slices.Contains(VehicleTypes, f.VehicleType) {
			bad.Add("vehicle_type", "Choose a vehicle type.")
		}
		vt := f.VehicleType
		v.Type = &vt
	}
	if f.CapacityKg < 0 || f.CapacityKg > 100000 {
		bad.Add("capacity_kg", "Enter a capacity between 0 and 100,000 kg.")
	}
	// None given is no capacity; so is a reading that isn't a number.
	if f.CapacityKg != 0 && !math.IsNaN(f.CapacityKg) {
		_ = v.CapacityKg.Scan(strconv.FormatFloat(f.CapacityKg, 'f', -1, 64))
	}
	var err error
	if v.Insurance, err = ParseDay("insurance_expires_on", "the insurance runs out", f.InsuranceExpires); err != nil {
		bad.AddErr(err)
	}
	if v.Inspection, err = ParseDay("inspection_due_on", "the inspection is due", f.InspectionDue); err != nil {
		bad.AddErr(err)
	}
	return v, bad.Err()
}

// ParseDay reads a date from a form (2026-12-02). Empty is no date; what
// says which date, for the message.
func ParseDay(field, what, s string) (pgtype.Date, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return pgtype.Date{}, nil
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil || t.Year() < 2000 || t.Year() > 2100 {
		return pgtype.Date{}, apperror.Invalid(field, "Enter the date "+what+" as a day, month and year.")
	}
	return pgtype.Date{Time: t, Valid: true}, nil
}
