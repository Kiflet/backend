package domain

import "time"

// Period is what an invoice for a plan pays for.
type Period struct{ Start, End time.Time }

// PeriodEnd is when a period that starts at start ends: a month or a year later, on the
// company's billing day, or on the last day of a month too short for it. A month from 31
// January ends on 28 February, not 3 March, and the next on 31 March, not 28 March: the day
// doesn't drift. A billing day of 0 is start's own. Days are counted in start's location,
// at start's time of day.
func PeriodEnd(start time.Time, cycle string, billingDay int32) time.Time {
	months := 1
	if cycle == Annual {
		months = 12
	}
	day := int(billingDay)
	if day < 1 || day > 31 {
		day = start.Day()
	}
	y, m, _ := start.Date()
	hour, minute, second := start.Clock()
	first := time.Date(y, m+time.Month(months), 1, hour, minute, second, start.Nanosecond(), start.Location())
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(day, last)-1)
}

// BillingDay is the billing day of a company whose day wasn't recorded: the day that its
// current period started, unless that is the last day of a short month that the company's
// first day was later than, as when a period from 31 January ended on 28 February.
func BillingDay(periodStart, subscribedAt time.Time) int32 {
	day := periodStart.Day()
	lastOfMonth := periodStart.AddDate(0, 0, 1).Day() == 1
	if lastOfMonth && !subscribedAt.IsZero() && subscribedAt.Day() > day {
		day = subscribedAt.Day()
	}
	return int32(day)
}

// MonthStart is the first moment of t's calendar month.
func MonthStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
}

// StoredDay is t's day as the database keeps a date, and DayIn such a date's start in a
// place.
func StoredDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// DayIn is the start, in a place, of a day as the database keeps it.
func DayIn(day time.Time, zone *time.Location) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, zone)
}

// date and moment write a time for people, where the companies are.
func date(t time.Time, zone *time.Location) string { return t.In(zone).Format("2 Jan 2006") }

func moment(t time.Time, zone *time.Location) string { return t.In(zone).Format("2 Jan 2006 at 15:04") }

// daysUntil counts whole days, rounded up.
func daysUntil(now, then time.Time) int {
	const day = 24 * time.Hour
	return int((then.Sub(now) + day - 1) / day)
}

// orZero is a time that may be missing, or the zero one.
func orZero(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}
