package domain

import (
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ListedVehicle is a vehicle with what it is doing.
type ListedVehicle struct {
	Vehicle
	ID uuid.UUID
	// Drivers are the names of the drivers whose usual vehicle it is.
	Drivers string
	// Loads are the loads it has, on the road or waiting to leave.
	Loads  int64
	OnRoad bool
}

// Group is the group the vehicle is in.
func (v ListedVehicle) Group() VehicleGroup {
	switch {
	case !v.InService:
		return VehicleOut
	case v.OnRoad:
		return VehicleOnRoad
	case v.Loads > 0:
		return VehicleBooked
	default:
		return VehicleAvailable
	}
}

// papersDue are the vehicle's papers that have to be renewed. Those of a
// vehicle out of service can wait.
func (v ListedVehicle) papersDue(today time.Time) (due []PaperOnList) {
	if !v.InService {
		return nil
	}
	for _, p := range []struct {
		paper Paper
		until *time.Time
	}{{Insurance, v.InsuredUntil}, {Inspection, v.InspectionDue}} {
		if state := StateOn(p.until, today); state.Urgent() {
			due = append(due, PaperOnList{Vehicle: v, Paper: p.paper, Until: *p.until, State: state})
		}
	}
	return due
}

// PaperOnList is a vehicle's paper that has to be renewed.
type PaperOnList struct {
	Vehicle ListedVehicle
	Paper   Paper
	Until   time.Time
	State   PaperState
}

// Tab is a tab of the vehicles page: all of them, those with a paper due, or
// one group.
type Tab string

// The tabs that aren't a group.
const (
	TabAll    Tab = "all"
	TabPapers Tab = "papers"
)

// Tabs are the vehicles page's tabs, in its order.
func Tabs() []Tab {
	out := []Tab{TabAll}
	for _, g := range VehicleGroups {
		out = append(out, Tab(g))
	}
	return append(out, TabPapers)
}

// VehicleList is the vehicles page.
type VehicleList struct {
	// Shown are the vehicles of the tab that the search finds.
	Shown []ListedVehicle
	// PapersDue are every vehicle's papers to renew, the first to run out
	// first.
	PapersDue []PaperOnList
	// Count is how many vehicles each tab has, whatever is searched for.
	Count map[Tab]int
	// CapacityKg is what the vehicles in service carry together.
	CapacityKg float64
}

// List puts a company's vehicles on their page: those of a tab, narrowed to
// the plates and drivers' names that search is part of.
func List(all []ListedVehicle, tab Tab, search string, today time.Time) VehicleList {
	out := VehicleList{Count: map[Tab]int{}}
	search = strings.ToLower(strings.TrimSpace(search))
	for _, v := range all {
		tabs := []Tab{TabAll, Tab(v.Group())}
		if due := v.papersDue(today); len(due) > 0 {
			out.PapersDue = append(out.PapersDue, due...)
			tabs = append(tabs, TabPapers)
		}
		for _, t := range tabs {
			out.Count[t]++
		}
		if v.InService {
			out.CapacityKg += v.CapacityKg
		}
		if slices.Contains(tabs, tab) && strings.Contains(strings.ToLower(v.Plate+" "+v.Drivers), search) {
			out.Shown = append(out.Shown, v)
		}
	}
	slices.SortStableFunc(out.PapersDue, func(a, b PaperOnList) int { return a.Until.Compare(b.Until) })
	return out
}
