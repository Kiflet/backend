package domain

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"testing"
	"time"
)

// TestSorts: every order that the list's query knows can be asked for, and no
// other. One that Sorts lacks would be the newest first, without a word.
func TestSorts(t *testing.T) {
	sql, err := os.ReadFile("../store/queries/board.sql")
	if err != nil {
		t.Fatal(err)
	}
	known := []string{NewestFirst} // the order without one
	for _, m := range regexp.MustCompile(`sqlc\.arg\(sort\)::text = '(\w+)'`).FindAllStringSubmatch(string(sql), -1) {
		known = append(known, m[1])
	}
	slices.Sort(known)
	known = slices.Compact(known)
	if got := slices.Sorted(slices.Values(Sorts)); !slices.Equal(got, known) {
		t.Errorf("Sorts are %v, the query's %v", got, known)
	}
}

func TestTabCounts(t *testing.T) {
	got := TabCounts(map[string]int{
		StatusPending: 1, StatusAssigned: 2, StatusInTransit: 4, StatusDelayed: 8, StatusArrived: 16, StatusIssue: 32,
		StatusDelivered: 64, StatusCancelled: 128,
	})
	want := map[string]int{"all": 255, "pending": 1, "active": 62, "attention": 40, "delivered": 64, "cancelled": 128}
	if !maps.Equal(got, want) {
		t.Errorf("counted %v, want %v", got, want)
	}
}

func TestOfficeActions(t *testing.T) {
	for _, c := range []struct {
		status string
		s      Standing
		want   []string
	}{
		{StatusPending, Standing{}, []string{ActionUpdate, ActionAssign, ActionCancel}},
		{StatusPending, Standing{ReadOnly: true}, []string{ActionUpdate, ActionCancel}},
		{StatusAssigned, Standing{ReadOnly: true}, []string{ActionUpdate, ActionAssign, ActionUnassign, ActionCancel}},
		{StatusCancelled, Standing{}, []string{ActionReopen}},
		{StatusCancelled, Standing{ReadOnly: true}, []string{}},
		{StatusCancelled, Standing{Forgotten: true}, []string{}},
		{StatusDelivered, Standing{}, []string{}},
	} {
		if got := OfficeActions(c.status, c.s); got == nil || !slices.Equal(got, c.want) {
			t.Errorf("%s, %+v: %v, want %v", c.status, c.s, got, c.want)
		}
	}
}

func TestLate(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	before, after := now.Add(-time.Minute), now.Add(time.Minute)
	for _, c := range []struct {
		status string
		due    *time.Time
		want   bool
	}{
		{StatusInTransit, &before, true}, {StatusPending, &before, true}, {StatusInTransit, &after, false},
		{StatusInTransit, &now, false}, {StatusInTransit, nil, false}, {StatusDelivered, &before, false},
		{StatusCancelled, &before, false},
	} {
		if got := Late(c.status, c.due, now); got != c.want {
			t.Errorf("%s, due %v: late %v", c.status, c.due, got)
		}
	}
}

func TestProgress(t *testing.T) {
	// Addis Ababa to Adama, about 75 km east.
	from, to, halfway := &Pin{Lat: 9.03, Lng: 38.74}, &Pin{Lat: 8.54, Lng: 39.27}, &Pin{Lat: 8.785, Lng: 39.005}
	for name, c := range map[string]struct {
		status       string
		from, to, at *Pin
		want         int // -1 for none
	}{
		"halfway":                        {StatusInTransit, from, to, halfway, 50},
		"halfway, and late":              {StatusDelayed, from, to, halfway, 50},
		"halfway, with a problem":        {StatusIssue, from, to, halfway, 50},
		"at the start, shown as begun":   {StatusInTransit, from, to, from, 1},
		"at the gate, but not arrived":   {StatusInTransit, from, to, to, 99},
		"driven the other way":           {StatusInTransit, from, to, &Pin{Lat: 9.6, Lng: 38}, 1},
		"arrived":                        {StatusArrived, from, to, nil, 100},
		"delivered":                      {StatusDelivered, nil, nil, nil, 100},
		"not under way":                  {StatusAssigned, from, to, halfway, -1},
		"cancelled":                      {StatusCancelled, from, to, halfway, -1},
		"never seen":                     {StatusInTransit, from, to, nil, -1},
		"from no known place":            {StatusInTransit, nil, to, halfway, -1},
		"to no known place":              {StatusInTransit, from, nil, halfway, -1},
		"too short a way to say half of": {StatusInTransit, from, &Pin{Lat: 9.031, Lng: 38.741}, from, -1},
	} {
		got := Progress(c.status, c.from, c.to, c.at)
		if (got == nil) != (c.want < 0) || got != nil && *got != c.want {
			t.Errorf("%s: %v, want %d", name, got, c.want)
		}
	}
}
