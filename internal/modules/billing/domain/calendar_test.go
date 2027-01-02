package domain

import (
	"testing"
	"time"
)

func TestPeriodEnd(t *testing.T) {
	for _, c := range []struct {
		start time.Time
		cycle string
		on    int32
		want  time.Time
	}{
		{day(2026, 11, 2), Monthly, 0, day(2026, 12, 2)},
		{day(2026, 12, 15), Monthly, 0, day(2027, 1, 15)},
		{day(2027, 1, 31), Monthly, 0, day(2027, 2, 28)},
		{day(2028, 1, 31), Monthly, 0, day(2028, 2, 29)},
		{day(2027, 3, 31), Monthly, 0, day(2027, 4, 30)},
		{day(2027, 1, 30), Monthly, 0, day(2027, 2, 28)},
		{day(2026, 11, 2), Annual, 0, day(2027, 11, 2)},
		{day(2028, 2, 29), Annual, 29, day(2029, 2, 28)},
		{day(2027, 2, 28), Monthly, 31, day(2027, 3, 31)},
		{day(2027, 2, 28), Monthly, 40, day(2027, 3, 28)}, // no such day
	} {
		if got := PeriodEnd(c.start, c.cycle, c.on); !got.Equal(c.want) {
			t.Errorf("%s from %s on day %d ends %s, want %s", c.cycle, c.start, c.on, got, c.want)
		}
	}
}

// The billing day stays put through short months.
func TestPeriodEndKeepsTheDay(t *testing.T) {
	start := day(2027, 1, 31)
	for _, want := range []time.Time{day(2027, 2, 28), day(2027, 3, 31), day(2027, 4, 30), day(2027, 5, 31)} {
		if start = PeriodEnd(start, Monthly, 31); !start.Equal(want) {
			t.Fatalf("a month ends %s, want %s", start, want)
		}
	}
}

func TestBillingDay(t *testing.T) {
	for _, c := range []struct {
		name              string
		start, subscribed time.Time
		want              int32
	}{
		{"drifted to the end of February", day(2027, 2, 28), day(2027, 1, 31), 31},
		{"started again on the 15th", day(2027, 3, 15), day(2027, 1, 31), 15},
		{"the end of a month of 30 days", day(2027, 4, 30), day(2027, 1, 31), 31},
		{"a company that started on the 28th", day(2027, 2, 28), day(2027, 1, 15), 28},
		{"no first day known", day(2027, 2, 28), time.Time{}, 28},
	} {
		same(t, c.name, BillingDay(c.start, c.subscribed), c.want)
	}
	a := paying()
	same(t, "one that is recorded", a.billingDay(addis), 31)
	a.BillingDay, a.PeriodStart = nil, new(day(2026, time.November, 30))
	a.SubscribedAt = new(day(2026, time.October, 31))
	same(t, "one that isn't", a.billingDay(addis), 31)
}
