package domain

import (
	"maps"
	"slices"
	"testing"
	"time"
)

func TestGroupDriver(t *testing.T) {
	for _, tt := range []struct {
		name   string
		active bool
		loads  int64
		onDuty bool
		want   DriverGroup
	}{
		{"deactivated with loads", false, 2, true, DriverInactive},
		{"off duty with a load", true, 1, false, DriverOnTrip},
		{"on duty", true, 0, true, DriverAvailable},
		{"off duty", true, 0, false, DriverOffDuty},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := GroupDriver(tt.active, tt.loads, tt.onDuty)
			if got != tt.want || !slices.Contains(DriverGroups, got) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// fleet is a company's vehicles, one in each group, and what they are doing.
func fleet() []ListedVehicle {
	return []ListedVehicle{
		{Vehicle: Vehicle{Plate: "3-A1 AA", CapacityKg: 1000, InService: true, InsuredUntil: dayOn(2026, time.December, 1)}, Drivers: "Abebe Kebede", Loads: 1, OnRoad: true},
		{Vehicle: Vehicle{Plate: "3-B2 AA", CapacityKg: 500.5, InService: true, InsuredUntil: dayOn(2026, time.November, 1), InspectionDue: dayOn(2026, time.November, 25)}, Loads: 1},
		{Vehicle: Vehicle{Plate: "3-C3 OR", InService: true, InsuredUntil: dayOn(2028, time.January, 1)}, Drivers: "Chala"},
		{Vehicle: Vehicle{Plate: "3-D4 OR", CapacityKg: 9000, InsuredUntil: dayOn(2020, time.January, 1)}, Loads: 1, OnRoad: true},
	}
}

func plates(vehicles []ListedVehicle) []string {
	out := []string{}
	for _, v := range vehicles {
		out = append(out, v.Plate)
	}
	return out
}

func TestListTabs(t *testing.T) {
	for _, tt := range []struct {
		tab    Tab
		search string
		want   []string
	}{
		{TabAll, "", []string{"3-A1 AA", "3-B2 AA", "3-C3 OR", "3-D4 OR"}},
		{Tab(VehicleOnRoad), "", []string{"3-A1 AA"}},
		{Tab(VehicleBooked), "", []string{"3-B2 AA"}},
		{Tab(VehicleAvailable), "", []string{"3-C3 OR"}},
		{Tab(VehicleOut), "", []string{"3-D4 OR"}},
		{TabPapers, "", []string{"3-A1 AA", "3-B2 AA"}},
		{TabAll, " or ", []string{"3-C3 OR", "3-D4 OR"}},
		{TabAll, "abebe", []string{"3-A1 AA"}},
		{TabPapers, "3-b", []string{"3-B2 AA"}},
		{TabAll, "nobody", []string{}},
	} {
		t.Run(string(tt.tab)+" "+tt.search, func(t *testing.T) {
			got := List(fleet(), tt.tab, tt.search, today)
			if shown := plates(got.Shown); !slices.Equal(shown, tt.want) {
				t.Errorf("shown %v, want %v", shown, tt.want)
			}
			// The rest of the page is the same whatever is searched for.
			count := map[Tab]int{TabAll: 4, "road": 1, "booked": 1, "available": 1, "out": 1, TabPapers: 2}
			if !maps.Equal(got.Count, count) {
				t.Errorf("count %v, want %v", got.Count, count)
			}
			if got.CapacityKg != 1500.5 {
				t.Errorf("%v kg, want the 1500.5 of those in service", got.CapacityKg)
			}
		})
	}
}

func TestListPapersDue(t *testing.T) {
	type due struct {
		plate string
		paper Paper
		state PaperState
	}
	var got []due
	for _, d := range List(fleet(), TabAll, "", today).PapersDue {
		got = append(got, due{d.Vehicle.Plate, d.Paper, d.State})
	}
	// The first to run out first; one out of service can wait.
	want := []due{{"3-B2 AA", Insurance, PaperLapsed}, {"3-B2 AA", Inspection, PaperDue}, {"3-A1 AA", Insurance, PaperDue}}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestTabs(t *testing.T) {
	want := []Tab{"all", "road", "booked", "available", "out", "papers"}
	if got := Tabs(); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
