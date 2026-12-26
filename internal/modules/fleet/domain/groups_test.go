package domain

import (
	"slices"
	"testing"
)

func TestDriverGroup(t *testing.T) {
	for _, c := range []struct {
		active bool
		loads  int64
		onDuty bool
		want   string
	}{
		{false, 2, true, DriverInactive},
		{true, 1, false, DriverOnTrip},
		{true, 0, true, DriverAvailable},
		{true, 0, false, DriverOffDuty},
	} {
		got := DriverGroup(c.active, c.loads, c.onDuty)
		if got != c.want || !slices.Contains(DriverGroups, got) {
			t.Errorf("DriverGroup(%v, %d, %v) = %q, want %q", c.active, c.loads, c.onDuty, got, c.want)
		}
	}
}

func TestVehicleGroup(t *testing.T) {
	for _, c := range []struct {
		active, onRoad bool
		loads          int64
		want           string
	}{
		{false, true, 1, VehicleOut},
		{true, true, 1, VehicleOnRoad},
		{true, false, 1, VehicleBooked},
		{true, false, 0, VehicleAvailable},
	} {
		got := VehicleGroup(c.active, c.onRoad, c.loads)
		if got != c.want || !slices.Contains(VehicleGroups, got) {
			t.Errorf("VehicleGroup(%v, %v, %d) = %q, want %q", c.active, c.onRoad, c.loads, got, c.want)
		}
	}
}

func TestVehicleFormNamesEveryFault(t *testing.T) {
	_, err := VehicleForm{VehicleType: "rocket", CapacityKg: -1, InsuranceExpires: "soon"}.Clean()
	e, ok := err.(interface{ FieldMessages() map[string]string })
	if !ok {
		t.Fatalf("got %v", err)
	}
	for _, f := range []string{"plate_number", "vehicle_type", "capacity_kg", "insurance_expires_on"} {
		if e.FieldMessages()[f] == "" {
			t.Errorf("%s isn't named: %v", f, e.FieldMessages())
		}
	}
}
