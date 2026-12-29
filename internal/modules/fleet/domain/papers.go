package domain

import (
	"fmt"
	"strings"
	"time"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// Paper is one of the papers needed on the road: the driver's licence, and
// the vehicle's insurance and annual inspection (ቦሎ). Each is kept as the
// last day it holds.
type Paper string

// The papers.
const (
	Licence    Paper = "licence"
	Insurance  Paper = "insurance"
	Inspection Paper = "inspection"
)

// PaperState is how long a paper still holds.
type PaperState string

// The states of a paper.
const (
	PaperNone   PaperState = ""       // no date recorded
	PaperValid  PaperState = "valid"  // more than PapersNotice to go
	PaperDue    PaperState = "due"    // runs out within PapersNotice
	PaperLapsed PaperState = "lapsed" // its last day has passed
)

// PapersNotice is how long before a paper runs out the office is reminded.
const PapersNotice = 30 * 24 * time.Hour

// Urgent reports whether the paper has to be renewed now.
func (s PaperState) Urgent() bool { return s == PaperDue || s == PaperLapsed }

// StateOn is the state on today of a paper that holds until the end of a day;
// nil is one that isn't recorded.
func StateOn(until *time.Time, today time.Time) PaperState {
	if until == nil {
		return PaperNone
	}
	last, now := day(*until), day(today)
	switch {
	case now.After(last):
		return PaperLapsed
	case !last.After(now.Add(PapersNotice)):
		return PaperDue
	default:
		return PaperValid
	}
}

// MayDrive refuses to give a load to a driver whose licence has run out.
func MayDrive(name string, licence *time.Time, today time.Time) error {
	if StateOn(licence, today) != PaperLapsed {
		return nil
	}
	return apperror.Invalid("driver_id", fmt.Sprintf(
		"%s's driving licence ran out on %s. Record the renewed licence on their page before giving them a trip.",
		name, FormatDay(licence)))
}

// Reminder is what the office is told about a paper that runs out.
type Reminder struct {
	Message string
	// Episode is what the reminder is about: this paper, until this day, and
	// whether it has lapsed. The office is told of each once.
	Episode string
	Lapsed  bool
}

// Remind is the reminder on today about whose paper, which holds until a day.
// whose is the driver's name or the vehicle's plate.
func Remind(p Paper, whose string, until, today time.Time) Reminder {
	r := Reminder{Episode: until.Format(time.DateOnly), Lapsed: StateOn(&until, today) == PaperLapsed}
	if r.Lapsed {
		r.Episode += "/lapsed"
	}
	on := FormatDay(&until)
	switch {
	case p == Licence && r.Lapsed:
		r.Message = fmt.Sprintf("%s's driving licence ran out on %s. "+
			"They can't be given trips until the renewed one is recorded.", whose, on)
	case p == Licence:
		r.Message = fmt.Sprintf("%s's driving licence runs out on %s. After that they can't be given trips.", whose, on)
	case p == Insurance && r.Lapsed:
		r.Message = fmt.Sprintf("The insurance on %s ran out on %s.", whose, on)
	case p == Insurance:
		r.Message = fmt.Sprintf("The insurance on %s runs out on %s.", whose, on)
	case r.Lapsed:
		r.Message = fmt.Sprintf("The annual inspection (ቦሎ) of %s was due on %s.", whose, on)
	default:
		r.Message = fmt.Sprintf("The annual inspection (ቦሎ) of %s is due on %s.", whose, on)
	}
	return r
}

// ParseDay reads a day as it is given (2026-12-02); empty is none. A refusal
// names field, and says what happens on the day.
func ParseDay(field, what, s string) (*time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	t, err := time.Parse(time.DateOnly, s)
	if err != nil || t.Year() < 2000 || t.Year() > 2100 {
		return nil, apperror.Invalid(field, "Enter the date "+what+" as a day, month and year.")
	}
	return &t, nil
}

// FormatDay writes a day as "2 Dec 2026"; none is empty.
func FormatDay(d *time.Time) string {
	if d == nil {
		return ""
	}
	return d.Format("2 Jan 2006")
}

// DateOnly writes a day as ParseDay reads it.
func DateOnly(d *time.Time) string {
	if d == nil {
		return ""
	}
	return d.Format(time.DateOnly)
}

// day is the start of t's day, whatever its time zone, for comparing days.
func day(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}
