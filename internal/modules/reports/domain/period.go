// Package domain is the reports module's rules: which days a report covers, how they are put
// on a chart, and what its figures say.
package domain

import "time"

// Period is whole days, where the companies are.
type Period struct {
	// From is when the first day begins, and Until when the last is over.
	From, Until time.Time
}

// Last is the last day.
func (p Period) Last() time.Time { return p.Until.AddDate(0, 0, -1) }

const (
	usualDays = 30
	mostDays  = 366
)

// PeriodOf is the period from one day to another, both included, written as 2026-12-31. One
// that isn't a day is left out: a report covers the last 30 days up to its end, which is today,
// and a year at most. now is the time where the companies are.
func PeriodOf(from, to string, now time.Time) Period {
	p := Period{Until: startOfDay(now).AddDate(0, 0, 1)}
	if last, err := time.ParseInLocation(time.DateOnly, to, now.Location()); err == nil {
		p.Until = last.AddDate(0, 0, 1)
	}
	p.From = p.Until.AddDate(0, 0, -usualDays)
	if first, err := time.ParseInLocation(time.DateOnly, from, now.Location()); err == nil && first.Before(p.Until) {
		p.From = first
	}
	if p.Until.Sub(p.From) > mostDays*24*time.Hour {
		p.From = p.Until.AddDate(-1, 0, 0)
	}
	return p
}

func startOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// Preset is a period that people often want.
type Preset struct {
	Label       string
	First, Last time.Time
}

// Presets are the ones to offer.
func Presets(now time.Time) []Preset {
	today := startOfDay(now)
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	return []Preset{
		{"Last 7 days", today.AddDate(0, 0, -6), today},
		{"Last 30 days", today.AddDate(0, 0, -29), today},
		{"This month", month, today},
		{"Last month", month.AddDate(0, -1, 0), month.AddDate(0, 0, -1)},
		{"Last 90 days", today.AddDate(0, 0, -89), today},
		{"Last 12 months", today.AddDate(-1, 0, 1), today},
	}
}
