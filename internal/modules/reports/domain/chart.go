package domain

import "time"

// Group is what one column of the deliveries' chart covers (FR-034 AC-034.1).
type Group string

// The groups.
const (
	ByDay   Group = "day"
	ByWeek  Group = "week"
	ByMonth Group = "month"
)

// mostColumns is how many days a chart shows one by one. The columns of more are too thin to
// read, so it shows weeks.
const mostColumns = 92

// GroupOf is the group that is asked for, or the one to read so many days by.
func GroupOf(asked string, days int) Group {
	switch {
	case asked == string(ByWeek) || asked == string(ByMonth):
		return Group(asked)
	case days <= mostColumns:
		return ByDay
	default:
		return ByWeek
	}
}

// Column is a day of the chart, or a week or a month of it.
type Column struct {
	Start     time.Time
	Delivered int64
	OnTime    int64
}

// By folds days into weeks, which begin on Monday, or into months. A column starts on its first
// day in the period, so the first and the last can be cut short.
func (g Group) By(days []Column) []Column {
	var of func(time.Time) int
	switch g {
	case ByDay:
		return days
	case ByWeek:
		of = func(t time.Time) int { year, week := t.ISOWeek(); return year*100 + week }
	case ByMonth:
		of = func(t time.Time) int { return t.Year()*100 + int(t.Month()) }
	}
	var out []Column
	current := -1
	for _, day := range days {
		if n := of(day.Start); n != current {
			out, current = append(out, Column{Start: day.Start}), n
		}
		column := &out[len(out)-1]
		column.Delivered += day.Delivered
		column.OnTime += day.OnTime
	}
	return out
}
