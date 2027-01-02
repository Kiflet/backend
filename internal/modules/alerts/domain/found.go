package domain

import (
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/platform/text"
)

// PickupGrace is how long after its planned pickup a load may still wait before the
// office is told.
const PickupGrace = 2 * time.Hour

// townRadius is how near a town's centre a truck stands in the town, in metres: there
// trucks load, unload and wait with nothing wrong.
const townRadius = 3000.0

// Found is a load that a timed check found something about.
type Found struct {
	ID             uuid.UUID
	TenantID       uuid.UUID
	DriverID       uuid.UUID // uuid.Nil for a load without one
	TrackingNumber string
	Episode        string
}

func (f Found) alert(kind, message string, args ...any) Alert {
	return Alert{
		TenantID: f.TenantID, ShipmentID: f.ID, DriverID: f.DriverID, Type: kind, Severity: Warning,
		Message: fmt.Sprintf(message, args...), Episode: f.Episode,
	}
}

// Late is for a load on the road after it was due, a time where the company is.
func Late(f Found, due time.Time) Alert {
	return f.alert(ETAExceeded, "%s is past its estimated delivery of %s.",
		f.TrackingNumber, text.ShortWhen(text.English, due))
}

// NotCollected is for a load that still waits PickupGrace after its planned pickup, a
// time where the company is.
func NotCollected(f Found, planned time.Time, assigned bool) Alert {
	why := "no driver is assigned"
	if assigned {
		why = "the driver has not set off"
	}
	return f.alert(PickupOverdue, "%s was due for pickup at %s and %s.",
		f.TrackingNumber, text.ShortWhen(text.English, planned), why)
}

// OffTheRoute is for a truck that is so many metres from where it goes, further than it
// was an hour earlier.
func OffTheRoute(f Found, destination *string, now, before float64) Alert {
	where := "its destination"
	if destination != nil {
		where = *destination
	}
	return f.alert(RouteDeviation, "%s is moving away from %s: %s from it now, %s an hour earlier.",
		f.TrackingNumber, where, distance(now), distance(before))
}

// StandingStill is for a truck that hasn't moved for so long; false for one in a town.
func StandingStill(f Found, lat, lng float64, since time.Duration) (Alert, bool) {
	town, away := geo.Nearest(lat, lng)
	if away < townRadius {
		return Alert{}, false
	}
	where := "on the road"
	if town.Name != "" {
		where = fmt.Sprintf("%s from %s", distance(away), town.Name)
	}
	return f.alert(LongStop, "%s has stood still for %s, %s.", f.TrackingNumber, duration(since), where), true
}

// NotRecording is for a trip that the driver's app hasn't recorded for so long, though
// the load is on the road: the map shows an old position, with nothing to say why.
// permission is what the phone lets the app know of where it is.
func NotRecording(f Found, driver, permission string, since time.Duration) Alert {
	what := "Ask them to open Kiflet."
	if permission == driversync.LocationDenied {
		what = "The phone doesn't let Kiflet use its location: ask them to allow it in the phone's settings."
	}
	return f.alert(RecordingStopped, "%s's phone hasn't recorded the trip of %s for %s. %s",
		driver, f.TrackingNumber, duration(since), what)
}

// NotInTouch is for a driver who hasn't been heard from for so long, with a load on the
// road. It is about them, whatever they carry.
func NotInTouch(f Found, driver string, since time.Duration) Alert {
	a := f.alert(DriverOffline, "%s has not been in touch for %s while carrying %s.",
		driver, duration(since), f.TrackingNumber)
	a.ShipmentID = uuid.Nil
	return a
}

// papers are the types of the alerts about each paper.
var papers = map[fleet.Paper]string{
	fleet.Licence: LicenceDue, fleet.Insurance: InsuranceDue, fleet.Inspection: InspectionDue,
}

// About is an alert about a paper of a driver's or a vehicle's, with nothing to say yet:
// what the ones that are open are found by.
func About(tenantID uuid.UUID, p fleet.Paper, subject uuid.UUID) Alert {
	a := Alert{TenantID: tenantID, Type: papers[p]}
	if p == fleet.Licence {
		a.DriverID = subject
	} else {
		a.VehicleID = subject
	}
	return a
}

// PaperDue is for a paper that runs out, or has.
func PaperDue(r fleet.PaperReminder) Alert {
	a := About(r.TenantID, r.Paper, r.SubjectID)
	a.Severity, a.Message, a.Episode = Warning, r.Message, r.Episode
	if r.Lapsed {
		a.Severity = Critical
	}
	return a
}

// TextsPaused is for a company that has sent all the texts it may, on a day where it is.
func TextsPaused(tenantID uuid.UUID, why string, day time.Time) Alert {
	return Alert{
		TenantID: tenantID, Type: SMSPaused, Severity: Warning, Message: why, Episode: day.Format(time.DateOnly),
	}
}

// distance writes so many metres.
func distance(m float64) string {
	if m < 1000 {
		return fmt.Sprintf("%.0f m", m)
	}
	return fmt.Sprintf("%.1f km", m/1000)
}

// duration writes how long something has lasted, as one says it.
func duration(d time.Duration) string {
	switch hours := int(d.Hours()); {
	case d < time.Hour:
		return fmt.Sprintf("%d minutes", int(d.Minutes()))
	case hours == 1:
		return "an hour"
	case hours < 48:
		return fmt.Sprintf("%d hours", hours)
	default:
		return fmt.Sprintf("%d days", hours/24)
	}
}
