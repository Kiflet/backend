package domain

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
