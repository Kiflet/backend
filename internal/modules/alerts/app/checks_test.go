package app

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/alerts/domain"
	"github.com/kiflet/backend/internal/modules/alerts/store"
)

// check is one of the checks, with a load that it finds something about, and one that it
// finds in a town if it looks for those.
type check struct {
	run  func(*Checks, context.Context) error
	asks string
	row  any
	// settles is the query that closes what is settled: before the loads are looked for,
	// or with the new alerts for the checks that know which ones are still so.
	settles string
	with    bool
	want    domain.Alert
}

func checks() map[string]check {
	due := now.Add(-30 * time.Hour)
	said := func(kind, message string) domain.Alert {
		return domain.Alert{
			TenantID: company, ShipmentID: loadID, DriverID: kebede, Type: kind, Severity: "warning", Message: message, Episode: "e",
		}
	}
	quiet := said("driver_offline", "Hana has not been in touch for 5 hours while carrying KF-1.")
	quiet.ShipmentID = uuid.Nil
	return map[string]check{
		"drivers": {
			run: (*Checks).Drivers, asks: "ListStaleActiveDrivers",
			row: store.ListStaleActiveDriversRow{
				TenantID: company, DriverID: &kebede, ShipmentID: loadID, TrackingNumber: "KF-1", DriverName: "Hana",
				LastContact: now.Add(-5 * time.Hour), Episode: "e",
			},
			want: quiet,
		},
		"ETAs": {
			run: (*Checks).ETAs, asks: "ListOverdueShipments", settles: "AcknowledgeStaleETAAlerts",
			row: store.ListOverdueShipmentsRow{
				ID: loadID, TenantID: company, TrackingNumber: "KF-1", DriverID: &kebede, EstimatedDelivery: &due, Episode: "e",
			},
			want: said("eta_exceeded", "KF-1 is past its estimated delivery of Mon 28 Dec 19:00."),
		},
		"pickups": {
			run: (*Checks).Pickups, asks: "ListPickupOverdue", settles: "AcknowledgeStalePickupAlerts",
			row: store.ListPickupOverdueRow{
				ID: loadID, TenantID: company, TrackingNumber: "KF-1", DriverID: &kebede, Status: "assigned", PlannedPickupAt: &due, Episode: "e",
			},
			want: said("pickup_overdue", "KF-1 was due for pickup at Mon 28 Dec 19:00 and the driver has not set off."),
		},
		"routes": {
			run: (*Checks).Routes, asks: "ListRouteDeviations",
			row: store.ListRouteDeviationsRow{
				ID: loadID, TenantID: company, TrackingNumber: "KF-1", DriverID: &kebede, DistanceNow: 90000, DistanceBefore: 60000, Episode: "e",
			},
			want: said("route_deviation", "KF-1 is moving away from its destination: 90.0 km from it now, 60.0 km an hour earlier."),
		},
		"stops": {
			run: (*Checks).Stops, asks: "ListLongStops", settles: "AcknowledgeMovedStops", with: true,
			row: store.ListLongStopsRow{
				ID: loadID, TenantID: company, TrackingNumber: "KF-1", DriverID: &kebede, Latitude: 10.30, Longitude: 40,
				StoppedSince: now.Add(-50 * time.Minute), Episode: "e",
			},
			want: said("long_stop", "KF-1 has stood still for 50 minutes, 48.6 km from Kemise."),
		},
		"recording": {
			run: (*Checks).Recording, asks: "ListRecordingStopped", settles: "AcknowledgeRecordingAgain", with: true,
			row: store.ListRecordingStoppedRow{
				ID: loadID, TenantID: company, TrackingNumber: "KF-1", DriverID: &kebede, DriverName: "Hana",
				StoppedAt: now.Add(-20 * time.Minute), LocationPermission: "always", Episode: "e",
			},
			want: said("recording_stopped", "Hana's phone hasn't recorded the trip of KF-1 for 20 minutes. Ask them to open Kiflet."),
		},
	}
}

func (p *played) checks(to raiser) *Checks {
	return NewChecks(ChecksDeps{DB: p, Alerts: to, Zone: addis, Now: p.clock})
}

func TestChecks(t *testing.T) {
	for name, c := range checks() {
		p, to := newPlayed(), &raising{}
		p.finds[c.asks] = []any{c.row}
		if err := c.run(p.checks(to), t.Context()); err != nil || !p.committed || !slices.Equal(to.got, []domain.Alert{c.want}) {
			t.Errorf("%s: %v\n got %+v\nwant %+v", name, err, to.got, c.want)
		}
		if c.with && !reflect.DeepEqual(p.gave[c.settles], [][]any{{[]uuid.UUID{loadID}}}) {
			t.Errorf("%s: closed all but %v", name, p.gave[c.settles])
		}

		// Nothing found: what is settled is closed all the same.
		p, to = newPlayed(), &raising{}
		if err := c.run(p.checks(to), t.Context()); err != nil || len(to.got) != 0 || p.committed != c.with {
			t.Errorf("%s, with nothing found: %v, raised %v", name, err, to.got)
		}
		if c.settles != "" && !slices.Contains(p.ran, c.settles) {
			t.Errorf("%s, with nothing found: only %v ran", name, p.ran)
		}

		for _, step := range []string{c.settles, c.asks, "the end", "raising"} {
			p, to = newPlayed(), &raising{}
			p.finds[c.asks] = []any{c.row}
			p.fails[step] = errDown
			if step == "raising" {
				to.err = errDown
			}
			if err := c.run(p.checks(to), t.Context()); step != "" && (!errors.Is(err, errDown) || p.committed) {
				t.Errorf("%s, when %s fails: %v", name, step, err)
			}
		}
	}
}

// A truck that stands in a town isn't on a long stop, so an alert about it is closed.
func TestStopInATown(t *testing.T) {
	p, to := newPlayed(), &raising{}
	p.finds["ListLongStops"] = []any{store.ListLongStopsRow{ID: loadID, TenantID: company, Latitude: 8.54, Longitude: 39.27}}
	if err := p.checks(to).Stops(t.Context()); err != nil || len(to.got) != 0 ||
		!reflect.DeepEqual(p.gave["AcknowledgeMovedStops"], [][]any{{[]uuid.UUID{}}}) {
		t.Errorf("%v: raised %v, closed all but %v", err, to.got, p.gave["AcknowledgeMovedStops"])
	}
}

func TestPickupGrace(t *testing.T) {
	p := newPlayed()
	if err := p.checks(&raising{}).Pickups(t.Context()); err != nil ||
		!reflect.DeepEqual(p.gave["ListPickupOverdue"], [][]any{{new(now.Add(-2 * time.Hour))}}) {
		t.Errorf("%v: looked before %v", err, p.gave["ListPickupOverdue"])
	}
}
