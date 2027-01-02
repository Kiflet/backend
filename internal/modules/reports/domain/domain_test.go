package domain

import (
	"slices"
	"testing"
	"time"
)

var (
	addis = time.FixedZone("EAT", 3*60*60)
	now   = time.Date(2026, 12, 30, 9, 30, 0, 0, addis)
)

func day(written string) time.Time {
	t, err := time.ParseInLocation(time.DateOnly, written, addis)
	if err != nil {
		panic(err)
	}
	return t
}

func TestPeriodOf(t *testing.T) {
	for name, c := range map[string]struct{ from, to, first, last string }{
		"the last 30 days":              {"", "", "2026-12-01", "2026-12-30"},
		"both days":                     {"2020-01-01", "2020-01-07", "2020-01-01", "2020-01-07"},
		"one day":                       {"2026-12-24", "2026-12-24", "2026-12-24", "2026-12-24"},
		"up to a day":                   {"", "2026-11-30", "2026-11-01", "2026-11-30"},
		"since a day":                   {"2026-12-25", "", "2026-12-25", "2026-12-30"},
		"what aren't days":              {"yesterday", "31/12/2026", "2026-12-01", "2026-12-30"},
		"one that begins after its end": {"2026-12-25", "2026-12-20", "2026-11-21", "2026-12-20"},
		"a leap year whole":             {"2024-01-01", "2024-12-31", "2024-01-01", "2024-12-31"},
		"a year at most":                {"2020-01-01", "2026-12-30", "2025-12-31", "2026-12-30"},
	} {
		p := PeriodOf(c.from, c.to, now)
		if !p.From.Equal(day(c.first)) || !p.Last().Equal(day(c.last)) || p.From.Location() != addis {
			t.Errorf("%s: %s to %s, want %s to %s", name, p.From, p.Last(), c.first, c.last)
		}
	}
}

func TestPresets(t *testing.T) {
	want := map[string][2]string{
		"Last 7 days": {"2026-12-24", "2026-12-30"}, "Last 30 days": {"2026-12-01", "2026-12-30"},
		"This month": {"2026-12-01", "2026-12-30"}, "Last month": {"2026-11-01", "2026-11-30"},
		"Last 90 days": {"2026-10-02", "2026-12-30"}, "Last 12 months": {"2025-12-31", "2026-12-30"},
	}
	got := Presets(now)
	if len(got) != len(want) {
		t.Errorf("%d periods to offer, want %d", len(got), len(want))
	}
	for _, p := range got {
		if w := want[p.Label]; !p.First.Equal(day(w[0])) || !p.Last.Equal(day(w[1])) {
			t.Errorf("%s: %s to %s, want %v", p.Label, p.First, p.Last, w)
		}
	}
}

func TestGroupOf(t *testing.T) {
	for _, c := range []struct {
		asked string
		days  int
		want  Group
	}{
		{"", 30, ByDay}, {"", 92, ByDay}, {"", 93, ByWeek}, {"day", 200, ByWeek}, {"day", 30, ByDay},
		{"week", 7, ByWeek}, {"month", 7, ByMonth}, {"year", 7, ByDay},
	} {
		if got := GroupOf(c.asked, c.days); got != c.want {
			t.Errorf("%d days, asked by %q, are by %s, want %s", c.days, c.asked, got, c.want)
		}
	}
}

func TestBy(t *testing.T) {
	// 120 days of two deliveries, one of them on time, from Thursday 1 January 2026.
	var days []Column
	for i := range 120 {
		days = append(days, Column{Start: day("2026-01-01").AddDate(0, 0, i), Delivered: 2, OnTime: 1})
	}
	if got := ByDay.By(days); len(got) != 120 {
		t.Errorf("%d days by day", len(got))
	}
	// A first and a last week that are cut short, and sixteen whole ones.
	weeks := ByWeek.By(days)
	if len(weeks) != 18 || weeks[0].Delivered != 8 || weeks[1] != (Column{Start: day("2026-01-05"), Delivered: 14, OnTime: 7}) {
		t.Errorf("by week: %d of them, %+v", len(weeks), weeks[:2])
	}
	months := ByMonth.By(days)
	if len(months) != 4 || months[1] != (Column{Start: day("2026-02-01"), Delivered: 56, OnTime: 28}) {
		t.Errorf("by month: %+v", months)
	}
	if got := ByMonth.By(nil); len(got) != 0 {
		t.Errorf("no days by month: %+v", got)
	}
	// The same week of another year is another week.
	years := []Column{{Start: day("2025-01-06"), Delivered: 1}, {Start: day("2026-01-05"), Delivered: 1}}
	if got := ByWeek.By(years); !slices.Equal(got, years) {
		t.Errorf("a year apart: %+v", got)
	}
}

func TestTown(t *testing.T) {
	for typed, want := range map[string]string{
		"nazret": "Adama", "  Addis   Ababa ": "Addis Ababa", "Nowhere  Town": "Nowhere Town", "": "",
	} {
		if got := Town(typed); got != want {
			t.Errorf("Town(%q) = %q, want %q", typed, got, want)
		}
	}
}

func TestTrips(t *testing.T) {
	some := Trips{Delivered: 5, WithDueTime: 4, OnTime: 3, Hours: 6.5}
	if rate := some.OnTimeRate(); rate == nil || *rate != 0.75 {
		t.Errorf("on time: %v", rate)
	}
	if hours := some.AverageHours(); hours == nil || *hours != 6.5 {
		t.Errorf("hours: %v", hours)
	}
	if none := (Trips{}); none.OnTimeRate() != nil || none.AverageHours() != nil {
		t.Error("nothing delivered has a rate or an average")
	}
}
