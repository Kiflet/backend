package domain

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
)

var found = Found{ID: loadID, TenantID: company, DriverID: kebede, TrackingNumber: "KF-1", Episode: "1798650000"}

func TestWhatTheChecksSay(t *testing.T) {
	due := time.Date(2026, 12, 30, 14, 5, 0, 0, addis)
	stands := func(lat, lng float64) Alert {
		a, outside := StandingStill(found, lat, lng, 61*time.Minute)
		if !outside {
			t.Errorf("a stop at %v, %v is in a town", lat, lng)
		}
		return a
	}
	for _, c := range []struct {
		got           Alert
		kind, message string
	}{
		{Late(found, due), "eta_exceeded", "KF-1 is past its estimated delivery of Wed 30 Dec 14:05."},
		{NotCollected(found, due, false), "pickup_overdue", "KF-1 was due for pickup at Wed 30 Dec 14:05 and no driver is assigned."},
		{NotCollected(found, due, true), "pickup_overdue", "KF-1 was due for pickup at Wed 30 Dec 14:05 and the driver has not set off."},
		{OffTheRoute(found, new("Mekelle"), 212340, 180000), "route_deviation", "KF-1 is moving away from Mekelle: 212.3 km from it now, 180.0 km an hour earlier."},
		{OffTheRoute(found, nil, 1000, 999.4), "route_deviation", "KF-1 is moving away from its destination: 1.0 km from it now, 999 m an hour earlier."},
		{NotRecording(found, "Hana", "always", 25*time.Minute), "recording_stopped", "Hana's phone hasn't recorded the trip of KF-1 for 25 minutes. Ask them to open Kiflet."},
		{NotRecording(found, "Hana", "denied", 3*time.Hour), "recording_stopped", "Hana's phone hasn't recorded the trip of KF-1 for 3 hours. " +
			"The phone doesn't let Kiflet use its location: ask them to allow it in the phone's settings."},
		{stands(10.30, 40.00), "long_stop", "KF-1 has stood still for an hour, 48.6 km from Kemise."},
	} {
		want := Alert{
			TenantID: company, ShipmentID: loadID, DriverID: kebede, Type: c.kind, Severity: "warning", Message: c.message, Episode: "1798650000",
		}
		if c.got != want {
			t.Errorf("got  %+v\nwant %+v", c.got, want)
		}
	}
	quiet := Alert{
		TenantID: company, DriverID: kebede, Type: "driver_offline", Severity: "warning", Episode: "1798650000",
		Message: "Hana has not been in touch for 2 days while carrying KF-1.",
	}
	if got := NotInTouch(found, "Hana", 50*time.Hour); got != quiet {
		t.Errorf("got  %+v\nwant %+v", got, quiet)
	}
}

// A truck stands in a town for good reasons.
func TestStandingInATown(t *testing.T) {
	if a, outside := StandingStill(found, 8.54, 39.27, time.Hour); outside || a != (Alert{}) {
		t.Errorf("in Adama: %+v", a)
	}
}

func TestDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		59 * time.Minute: "59 minutes", time.Hour: "an hour", 119 * time.Minute: "an hour", 2 * time.Hour: "2 hours",
		48*time.Hour - time.Second: "47 hours", 48 * time.Hour: "2 days", 73 * time.Hour: "3 days",
	} {
		if got := duration(d); got != want {
			t.Errorf("%v is %q, want %q", d, got, want)
		}
	}
}

func TestPaperDue(t *testing.T) {
	subject := uuid.New()
	for paper, want := range map[fleet.Paper]Alert{
		fleet.Licence:    {TenantID: company, DriverID: subject, Type: "licence_due"},
		fleet.Insurance:  {TenantID: company, VehicleID: subject, Type: "insurance_due"},
		fleet.Inspection: {TenantID: company, VehicleID: subject, Type: "inspection_due"},
	} {
		if got := About(company, paper, subject); got != want {
			t.Errorf("%s: %+v", paper, got)
		}
		r := fleet.PaperReminder{TenantID: company, Paper: paper, SubjectID: subject}
		r.Message, r.Episode = "It runs out on Friday.", "due/2027-01-01"
		want.Severity, want.Message, want.Episode = "warning", r.Message, r.Episode
		if got := PaperDue(r); got != want {
			t.Errorf("%s that runs out: %+v", paper, got)
		}
		r.Lapsed, want.Severity = true, "critical"
		if got := PaperDue(r); got != want {
			t.Errorf("%s that has run out: %+v", paper, got)
		}
	}
}

func TestTextsPaused(t *testing.T) {
	got := TextsPaused(company, "No texts are left.", time.Date(2026, 12, 31, 1, 0, 0, 0, addis))
	if got != (Alert{TenantID: company, Type: "sms_paused", Severity: "warning", Message: "No texts are left.", Episode: "2026-12-31"}) {
		t.Errorf("%+v", got)
	}
}
