package web

import (
	"testing"
	"time"

	"github.com/kiflet/backend/internal/service"
)

// days returns n days of two deliveries, one on time, from 1 January 2026,
// a Thursday.
func days(n int) []service.DailyDeliveries {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var out []service.DailyDeliveries
	for i := range n {
		out = append(out, service.DailyDeliveries{Day: start.AddDate(0, 0, i), Delivered: 2, OnTime: 1})
	}
	return out
}

// A long range is told in weeks, from Monday: too many days to draw.
func TestReportsFoldLongRangesIntoWeeks(t *testing.T) {
	if by := chartGroup("", 120); by != groupWeek {
		t.Errorf("120 days are grouped by %s, want weeks", by)
	}
	if by := chartGroup("", 30); by != groupDay {
		t.Errorf("30 days are grouped by %s, want days", by)
	}
	if by := chartGroup(groupDay, 200); by != groupWeek {
		t.Errorf("200 days, asked by day, are grouped by %s, want weeks", by)
	}

	// Thursday 1 January to Thursday 30 April: a partial first and last
	// week around sixteen whole ones.
	weeks := group(days(120), groupWeek)
	if len(weeks) != 18 {
		t.Fatalf("120 days are %d weeks, want 18", len(weeks))
	}
	if weeks[0].Delivered != 8 || weeks[1].Delivered != 14 || weeks[1].OnTime != 7 {
		t.Errorf("weeks = %d, %d/%d; want 8 (Thu–Sun), then 14/7", weeks[0].Delivered, weeks[1].Delivered, weeks[1].OnTime)
	}
	if monday := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC); !weeks[1].Day.Equal(monday) {
		t.Errorf("the second week starts %s, want Monday 5 January", weeks[1].Day)
	}

	months := group(days(120), groupMonth)
	if len(months) != 4 || months[1].Delivered != 56 {
		t.Errorf("120 days by month: %+v, want 4 with 56 deliveries in February", months)
	}
}
