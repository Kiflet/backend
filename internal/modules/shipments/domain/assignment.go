package domain

import (
	"fmt"
	"math"

	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/text"
)

// Why a driver can't be given another load, as the API says it.
const (
	CannotTakeLicence = "licence_lapsed"
	CannotTakeLimit   = "load_limit"
)

// CannotTake is why a driver with so many loads can't be given another, or
// empty. most is how many their company lets one have; zero is no limit.
func CannotTake(licenceLapsed bool, loads int64, most int) string {
	switch {
	case licenceLapsed:
		return CannotTakeLicence
	case atLimit(loads, most):
		return CannotTakeLimit
	default:
		return ""
	}
}

// CheckLoads refuses another load to a driver who has as many as their company
// lets one have.
func CheckLoads(driver string, loads int64, most int) error {
	if !atLimit(loads, most) {
		return nil
	}
	return apperror.Invalid("driver_id", fmt.Sprintf(
		"%s already has %d active shipments, the most your company allows. "+
			"Complete or reassign one, or raise the limit in Settings.", driver, loads))
}

func atLimit(loads int64, most int) bool { return most > 0 && loads >= int64(most) }

// Vehicle is a vehicle about to be given a load.
type Vehicle struct {
	Plate     string
	InService bool
	// CapacityKg is zero when it isn't recorded.
	CapacityKg float64
	// AboardKg is what it carries already.
	AboardKg float64
	// OtherDriver is who else is on a trip with it; empty for no one.
	OtherDriver string
}

// CanTake refuses a load that the vehicle can't be given.
func (v Vehicle) CanTake(weightKg float64) error {
	total := v.AboardKg + weightKg
	switch {
	case !v.InService:
		return v.refuse("%s is out of service.", v.Plate)
	case v.OtherDriver != "":
		return v.refuse("%s is on %s's trip. Choose another vehicle, or finish or reassign that trip first.",
			v.Plate, v.OtherDriver)
	case v.CapacityKg <= 0 || total <= v.CapacityKg:
		return nil
	case v.AboardKg > 0:
		return v.refuse("%s carries up to %s kg and already has %s kg on board: this load would take it to %s kg.",
			v.Plate, kilograms(v.CapacityKg), kilograms(v.AboardKg), kilograms(total))
	default:
		return v.refuse("%s carries up to %s kg; this load is %s kg.",
			v.Plate, kilograms(v.CapacityKg), kilograms(weightKg))
	}
}

func (Vehicle) refuse(format string, args ...any) error {
	return apperror.Invalid("vehicle_id", fmt.Sprintf(format, args...))
}

func kilograms(kg float64) string { return text.Number(int64(math.Round(kg))) }
