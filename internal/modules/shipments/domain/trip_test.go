package domain

import (
	"slices"
	"testing"
)

func TestOfficeMoves(t *testing.T) {
	for from, want := range map[string][]string{
		StatusPending:   {},
		StatusAssigned:  {StatusInTransit},
		StatusInTransit: {StatusDelayed, StatusArrived, StatusIssue, StatusDelivered},
		StatusDelayed:   {MoveResume, StatusArrived, StatusIssue, StatusDelivered},
		StatusArrived:   {MoveResume, StatusIssue, StatusDelivered},
		StatusDelivered: {},
		StatusCancelled: {},
	} {
		got := []string{}
		for _, m := range OfficeMoves(from) {
			got = append(got, m.Move.Move)
			if needs := m.To == StatusDelayed || m.To == StatusIssue; needs != (len(m.Reasons) > 0) {
				t.Errorf("%s to %s offers the reasons %v", from, m.To, m.Reasons)
			}
			if CheckTransition(from, m.To, ActorDispatcher) != nil {
				t.Errorf("%s to %s is offered and refused", from, m.To)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("from %s: %v, want %v", from, got, want)
		}
	}
}
