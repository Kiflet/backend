package domain

import (
	"math"
	"slices"
	"testing"
	"time"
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

func TestStagesOf(t *testing.T) {
	booked := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)
	reached := map[string]time.Time{
		StatusPending: booked, StatusAssigned: booked.Add(time.Hour), StatusInTransit: booked.Add(2 * time.Hour),
		StatusArrived: booked.Add(3 * time.Hour), StatusDelivered: booked.Add(4 * time.Hour),
	}
	for status, want := range map[string]struct {
		done    int
		current string
	}{
		StatusPending:   {1, StatusPending},
		StatusAssigned:  {2, StatusAssigned},
		StatusInTransit: {3, StatusInTransit},
		StatusDelayed:   {3, StatusInTransit},
		StatusIssue:     {3, StatusInTransit},
		StatusArrived:   {4, StatusArrived},
		StatusDelivered: {5, ""},
		// A cancelled load shows how far it had come.
		StatusCancelled: {5, ""},
	} {
		stages := StagesOf(status, reached)
		if len(stages) != len(Stages) {
			t.Fatalf("%s has %d stages", status, len(stages))
		}
		current := ""
		for i, s := range stages {
			if s.Code != Stages[i] || s.Done != (i < want.done) || (s.At != nil) != s.Done {
				t.Errorf("%s: %+v", status, s)
			}
			if s.Done && !s.At.Equal(reached[s.Code]) {
				t.Errorf("%s: %s at %s", status, s.Code, s.At)
			}
			if s.Current {
				current += s.Code
			}
		}
		if current != want.current {
			t.Errorf("%s is at %q, want %q", status, current, want.current)
		}
	}
	// A stage that no one said it got to isn't done.
	if s := StagesOf(StatusArrived, map[string]time.Time{StatusPending: booked}); s[1].Done || s[1].At != nil || !s[3].Current {
		t.Errorf("passed over: %+v", s)
	}
}

func TestWayOf(t *testing.T) {
	addis, adama, mojo := &Pin{Lat: 8.98, Lng: 38.76}, &Pin{Lat: 8.54, Lng: 39.27}, &Pin{Lat: 8.59, Lng: 39.12}
	const whole, fromMojo = 74.5, 17.4
	for name, c := range map[string]struct {
		status       string
		from, to, at *Pin
		left         float64
	}{
		"not left yet":            {StatusAssigned, addis, adama, mojo, whole},
		"on the way":              {StatusInTransit, addis, adama, mojo, fromMojo},
		"delayed on the way":      {StatusDelayed, addis, adama, mojo, fromMojo},
		"on the way, never seen":  {StatusInTransit, addis, adama, nil, whole},
		"farther than it started": {StatusInTransit, mojo, adama, addis, fromMojo},
		"there":                   {StatusArrived, addis, adama, mojo, 0},
		"delivered":               {StatusDelivered, addis, adama, mojo, 0},
		"cancelled":               {StatusCancelled, addis, adama, mojo, whole},
	} {
		way := WayOf(c.status, c.from, c.to, c.at)
		if way == nil || math.Abs(way.LeftKM-c.left) > 0.5 || way.TotalKM < way.LeftKM {
			t.Errorf("%s: %+v, want %v left", name, way, c.left)
		}
	}
	for name, ends := range map[string][2]*Pin{"no origin": {nil, adama}, "no destination": {addis, nil}, "nowhere to go": {addis, addis}} {
		if way := WayOf(StatusInTransit, ends[0], ends[1], mojo); way != nil {
			t.Errorf("%s: %+v", name, way)
		}
	}
}

func TestShowsSpeed(t *testing.T) {
	now := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		status string
		ago    time.Duration
		want   bool
	}{
		{StatusInTransit, time.Minute, true},
		{StatusIssue, 29 * time.Minute, true},
		{StatusInTransit, 30 * time.Minute, false},
		{StatusAssigned, time.Minute, false},
		{StatusArrived, time.Minute, false},
	} {
		if got := ShowsSpeed(c.status, now.Add(-c.ago), now); got != c.want {
			t.Errorf("%s, sent %s ago: %v", c.status, c.ago, got)
		}
	}
}
