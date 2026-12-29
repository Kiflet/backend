package domain

import (
	"math"
	"slices"
	"time"

	"github.com/kiflet/backend/internal/platform/geo"
)

// NewestFirst is the order of a list that isn't asked for another.
const NewestFirst = "created_desc"

// Sorts are the orders that a list of shipments can be in.
var Sorts = []string{
	NewestFirst, "created_asc", "updated_desc", "eta_asc", "eta_desc", "status", "status_desc", "priority",
	"customer", "customer_desc", "tracking", "tracking_desc", "driver", "driver_desc", "route", "route_desc",
}

// TabCounts are how many shipments each of the Tabs holds, of a company that has
// so many in each status.
func TabCounts(statuses map[string]int) map[string]int {
	counts := map[string]int{}
	for _, n := range statuses {
		counts["all"] += n
	}
	for _, tab := range Tabs {
		for _, status := range TabStatuses(tab) {
			counts[tab] += statuses[status]
		}
	}
	return counts
}

// Standing is what limits the office's actions on a shipment, beside its status.
type Standing struct {
	// ReadOnly is a company that hasn't paid: work under way goes on, and new
	// work doesn't.
	ReadOnly bool
	// Forgotten is a shipment whose people's details have been removed.
	Forgotten bool
}

// OfficeActions are what the office may do to a shipment now (Actions).
func OfficeActions(status string, s Standing) []string {
	return slices.DeleteFunc(Actions(status), func(action string) bool {
		switch action {
		case ActionReopen:
			return s.ReadOnly || s.Forgotten
		case ActionAssign:
			return s.ReadOnly && status == StatusPending
		default:
			return false
		}
	})
}

// Late says whether a shipment is past its due time, and still to be delivered.
func Late(status string, due *time.Time, now time.Time) bool {
	return due != nil && !IsFinalStatus(status) && now.After(*due)
}

// shortestTrip is how long a trip is, in metres, for a part of it to mean
// anything.
const shortestTrip = 1000

// Progress is how far along its way a shipment is, in percent: nil before it
// leaves, and when nothing says. from, to and at may be nil; at is where its
// driver's phone last was.
func Progress(status string, from, to, at *Pin) *int {
	switch status {
	case StatusArrived, StatusDelivered:
		return new(100)
	case StatusInTransit, StatusDelayed, StatusIssue:
	default:
		return nil
	}
	if from == nil || to == nil || at == nil {
		return nil
	}
	whole := geo.DistanceMeters(from.Lat, from.Lng, to.Lat, to.Lng)
	if whole < shortestTrip {
		return nil
	}
	left := geo.DistanceMeters(at.Lat, at.Lng, to.Lat, to.Lng)
	// Short of arriving, a load is never shown as done, nor as not started.
	return new(max(1, min(int(math.Round(100*(1-left/whole))), 99)))
}
