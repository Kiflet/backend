package domain

import (
	"slices"
	"time"

	"github.com/kiflet/backend/internal/platform/geo"
)

// Stages are a trip's, in order, each by the status that begins it. A
// delay or a problem is part of the way.
var Stages = []string{StatusPending, StatusAssigned, StatusInTransit, StatusArrived, StatusDelivered}

// OfficeMove is one of the office's buttons for a shipment: the status it
// leads to, the code of its words (text.KindMove), and the reasons to
// choose from, if it needs one.
type OfficeMove struct {
	Move
	Reasons []string
}

// OfficeMoves are the office's buttons for a shipment in this status, for
// what a driver reported by phone. Assigning and cancelling are not among
// them: they are actions of their own (Actions).
func OfficeMoves(from string) []OfficeMove {
	out := []OfficeMove{}
	for _, to := range AllowedTransitions(from, ActorDispatcher) {
		m := OfficeMove{Move: Move{To: to, Move: to}, Reasons: ReasonsFor(to)}
		if to == StatusInTransit && from != StatusAssigned {
			m.Move.Move = MoveResume
		}
		out = append(out, m)
	}
	return out
}

// Stage is a stage of a load's trip.
type Stage struct {
	// Code is the status that begins it, and At when it did: nil for one that the
	// load isn't at yet.
	Code string
	At   *time.Time
	Done bool
	// Current is the stage that the load is at, until its last.
	Current bool
}

// StagesOf are the stages of a load in this status. reached is when it got to each
// status for the first time.
func StagesOf(status string, reached map[string]time.Time) []Stage {
	now := stageAt(status)
	stages := make([]Stage, len(Stages))
	for i, code := range Stages {
		stages[i] = Stage{Code: code, Current: i == now && i < len(Stages)-1}
		// A cancelled load has been where it has been.
		if at, ok := reached[code]; ok && (i <= now || status == StatusCancelled) {
			stages[i].Done, stages[i].At = true, &at
		}
	}
	return stages
}

// stageAt is which of the Stages a load in this status is at; -1 for a cancelled
// one.
func stageAt(status string) int { return slices.Index(Stages, StageOf(status)) }

// StageOf is the status that began the stage which this one is part of.
func StageOf(status string) string {
	if status == StatusDelayed || status == StatusIssue {
		return StatusInTransit
	}
	return status
}

// Way is how long a trip is and what is left of it, in kilometres as the crow
// flies.
type Way struct{ TotalKM, LeftKM float64 }

// WayOf is the way of a load in this status: nil when an end isn't on the map, or
// both are the same place. at, which may be nil, is where its driver's phone last
// was.
func WayOf(status string, from, to, at *Pin) *Way {
	if from == nil || to == nil {
		return nil
	}
	total := geo.DistanceMeters(from.Lat, from.Lng, to.Lat, to.Lng) / 1000
	if total < shortestTrip/1000 {
		return nil
	}
	way := Way{TotalKM: total, LeftKM: total}
	switch StageOf(status) {
	case StatusArrived, StatusDelivered:
		way.LeftKM = 0
	case StatusInTransit:
		if at != nil {
			way.LeftKM = min(total, geo.DistanceMeters(at.Lat, at.Lng, to.Lat, to.Lng)/1000)
		}
	}
	return &way
}

// speedFor is how long the speed that a phone sent is news.
const speedFor = 30 * time.Minute

// ShowsSpeed says whether the speed that a driver's phone sent then is still that
// of a load in this status.
func ShowsSpeed(status string, sent, now time.Time) bool {
	return StageOf(status) == StatusInTransit && now.Sub(sent) < speedFor
}

// QuickMessages are what the office writes to drivers most, to choose from (FR-035
// AC-035.5).
var QuickMessages = []string{
	"Call the office as soon as you can.",
	"Open the driver app so we can see where you are.",
	"Report your status in the app or by SMS.",
	"The road ahead is closed. Wait for instructions.",
	"Checkpoint delays reported ahead. Drive carefully.",
	"Return to the depot after your delivery.",
}
