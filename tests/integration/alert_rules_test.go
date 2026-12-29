//go:build integration

package integration

import (
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/service"
)

const (
	alertsPath     = "/api/v1/alerts"
	alertRulesPath = "/api/v1/alert-rules"
)

// alertRules are the rules a company starts with, changed by over.
func alertRules(over fields) fields {
	rules := fields{
		"problems_on": true, "late_on": true, "late_minutes": 0, "offline_on": true, "offline_minutes": 240,
		"stop_on": true, "stop_minutes": 45, "route_on": true, "route_km": 20,
	}
	maps.Copy(rules, over)
	return rules
}

// TestAlertRules (FR-033): a company decides what it is alerted about, and
// when; an administrator sets the rules, and the checks follow them.
func TestAlertRules(t *testing.T) {
	e := newEnv(t)
	ctx := everyone
	office := e.company("Rulebook Transport")
	driverID, phone, pin := office.addDriver("Kebede Alemu")
	id, _ := office.book("Addis Ababa", "Hawassa", driverID)
	d := e.signIn(phone, pin)
	if r := d.status(clientID(), id, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}
	count := func(kind string) int64 {
		return scalar[int64](t, `SELECT count(*) FROM alerts WHERE shipment_id = $1 AND alert_type = $2`, id, kind)
	}

	// Out of bounds, and not for a dispatcher.
	if why := office.invalid("a two-minute long stop", "stop_minutes", "PUT", alertRulesPath, alertRules(fields{"stop_minutes": 2})); !strings.Contains(why, "10 to 720 minutes") {
		t.Errorf("a two-minute long stop: %q", why)
	}
	office.dispatcher().refused("a dispatcher changing the rules", http.StatusForbidden, "forbidden", "PUT", alertRulesPath, nil, alertRules(nil))

	// Late only after an hour; problems reported by drivers off.
	office.call(http.StatusOK, "PUT", alertRulesPath, alertRules(fields{"late_minutes": 60, "problems_on": false}), nil)
	if rules := read[api.AlertRules](office, alertRulesPath); rules.LateMinutes != 60 || rules.ProblemsOn {
		t.Errorf("the rules saved: %+v", rules)
	}
	exec(t, `UPDATE shipments SET estimated_delivery = NOW() - INTERVAL '30 minutes' WHERE id = $1`, id)
	if err := e.svc.Jobs.CheckETAs(ctx); err != nil {
		t.Fatal(err)
	}
	if n := count("eta_exceeded"); n != 0 {
		t.Errorf("alerted %d times 30 minutes past the ETA, with the rule at an hour", n)
	}
	exec(t, `UPDATE shipments SET estimated_delivery = NOW() - INTERVAL '61 minutes' WHERE id = $1`, id)
	if err := e.svc.Jobs.CheckETAs(ctx); err != nil {
		t.Fatal(err)
	}
	if n := count("eta_exceeded"); n != 1 {
		t.Errorf("%d late alerts an hour past the ETA, want 1", n)
	}
	resp, code := d.sync(service.SyncRequest{Statuses: []service.SyncStatus{{
		ClientID: clientID(), ShipmentID: id, Status: "delayed", Reason: "traffic", RecordedAt: time.Now(),
	}}})
	if code != http.StatusOK || !resp.Results[0].OK {
		t.Fatalf("delay: %d %+v", code, resp.Results)
	}
	if n := count("delay_reported"); n != 0 {
		t.Error("a reported delay was alerted with the rule off")
	}
	if got := scalar[string](t, `SELECT status FROM shipments WHERE id = $1`, id); got != "delayed" {
		t.Errorf("the delay itself should still be recorded: %q", got)
	}

	// Phone offline after the company's time.
	office.call(http.StatusOK, "PUT", alertRulesPath, alertRules(fields{"offline_minutes": 30}), nil)
	exec(t, `UPDATE sync_metadata SET last_sync_at = NOW() - INTERVAL '40 minutes' WHERE driver_id = $1`, driverID)
	exec(t, `UPDATE shipments SET status_changed_at = NOW() - INTERVAL '40 minutes', created_at = NOW() - INTERVAL '1 hour' WHERE id = $1`, id)
	if err := e.svc.Jobs.CheckDrivers(ctx); err != nil {
		t.Fatal(err)
	}
	if n := scalar[int64](t, `SELECT count(*) FROM alerts WHERE driver_id = $1 AND alert_type = 'driver_offline'`, driverID); n != 1 {
		t.Errorf("%d offline alerts after 40 minutes with the rule at 30, want 1", n)
	}
}

// TestLongStop (FR-033): a truck standing still outside a town is alerted
// once per stop, and the alert resolves itself when the truck moves on.
func TestLongStop(t *testing.T) {
	e := newEnv(t)
	ctx := everyone
	office := e.company("Standstill Freight")
	driverID, phone, pin := office.addDriver("Hana Girma")
	id, _ := office.book("Addis Ababa", "Mekelle", driverID)
	d := e.signIn(phone, pin)
	if r := d.status(clientID(), id, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}
	exec(t, `UPDATE shipments SET picked_up_at = NOW() - INTERVAL '3 hours' WHERE id = $1`, id)
	ping := func(lat, lng float64, ago time.Duration) { e.position(id, lat, lng, ago) }
	open := func() int64 {
		return scalar[int64](t, `SELECT count(*) FROM alerts WHERE shipment_id = $1 AND alert_type = 'long_stop' AND acknowledged_at IS NULL`, id)
	}
	// Moving, then an hour on one spot in the open country of Afar.
	ping(10.20, 39.95, 90*time.Minute)
	for m := 60; m >= 0; m -= 5 {
		ping(10.30, 40.00, time.Duration(m)*time.Minute)
	}
	for range 2 {
		if err := e.svc.Jobs.CheckStops(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := open(); n != 1 {
		t.Fatalf("%d open long-stop alerts, want 1", n)
	}
	if msg := scalar[string](t, `SELECT message FROM alerts WHERE shipment_id = $1 AND alert_type = 'long_stop'`, id); !strings.Contains(msg, "stood still for an hour") {
		t.Errorf("message %q", msg)
	}

	// It moves on.
	ping(10.33, 40.00, 0)
	if err := e.svc.Jobs.CheckStops(ctx); err != nil {
		t.Fatal(err)
	}
	if n := open(); n != 0 {
		t.Errorf("the alert stayed open after the truck moved: %d", n)
	}
	if l := read[api.AlertList](office, alertsPath+"?tab=resolved"); len(l.Alerts) != 1 || l.Alerts[0].Resolved == nil || l.Alerts[0].Resolved.By != nil {
		t.Errorf("the alert should be listed as resolved by nobody: %+v", l.Alerts)
	}

	// With the rule off, a stop raises nothing.
	office.call(http.StatusOK, "PUT", alertRulesPath, alertRules(fields{"stop_on": false}), nil)
	exec(t, `DELETE FROM alerts WHERE shipment_id = $1`, id)
	exec(t, `DELETE FROM driver_positions WHERE driver_id = $1`, driverID)
	for m := 60; m >= 0; m -= 5 {
		ping(10.30, 40.00, time.Duration(m)*time.Minute)
	}
	if err := e.svc.Jobs.CheckStops(ctx); err != nil {
		t.Fatal(err)
	}
	if n := open(); n != 0 {
		t.Error("a long stop was alerted with the rule off")
	}
}

// TestResolveAndRecipients (FR-033): an alert is resolved with a note of
// what was done, and an administrator chooses who also gets alerts by SMS.
func TestResolveAndRecipients(t *testing.T) {
	e := newEnv(t)
	ctx := everyone
	office := e.company("Notified Logistics")
	owner := scalar[string](t, `SELECT id::text FROM users WHERE phone = $1`, office.phone)
	driverID, phone, pin := office.addDriver("Abebe Kebede")
	id, _ := office.book("Addis Ababa", "Adama", driverID)
	d := e.signIn(phone, pin)
	if r := d.status(clientID(), id, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}

	// Problems only, by SMS, to the owner.
	var who api.AlertRecipients
	office.call(http.StatusOK, "PUT", "/api/v1/alert-recipients", fields{"people": []any{fields{"id": owner, "emails": "none", "texts": "problems"}}}, &who)
	if len(who.People) != 1 || who.People[0].Name != "Owner of Notified Logistics" || who.People[0].Texts.Code != "problems" {
		t.Errorf("who gets alerts: %+v", who.People)
	}
	texts := func() int64 {
		return scalar[int64](t, `SELECT count(*) FROM sms_messages WHERE phone = $1 AND purpose = 'alert'`, office.phone)
	}
	exec(t, `UPDATE shipments SET estimated_delivery = NOW() - INTERVAL '5 minutes' WHERE id = $1`, id)
	if err := e.svc.Jobs.CheckETAs(ctx); err != nil {
		t.Fatal(err)
	}
	if n := texts(); n != 0 {
		t.Errorf("a late load was texted to someone who wants problems only (%d)", n)
	}
	resp, code := d.sync(service.SyncRequest{Statuses: []service.SyncStatus{{
		ClientID: clientID(), ShipmentID: id, Status: "issue", Reason: "breakdown", Note: "Flat tyre", RecordedAt: time.Now(),
	}}})
	if code != http.StatusOK || !resp.Results[0].OK {
		t.Fatalf("problem: %d %+v", code, resp.Results)
	}
	if n := texts(); n != 1 {
		t.Errorf("%d problem alerts texted, want 1", n)
	}

	// Resolved with a note.
	alertID := scalar[string](t, `SELECT id::text FROM alerts WHERE shipment_id = $1 AND alert_type = 'issue_reported'`, id)
	other := e.company("Meddling Logistics")
	resolve := alertsPath + "/" + alertID + "/resolve"
	other.refused("another company's alert", http.StatusNotFound, "not_found", "POST", resolve, nil, fields{"note": "Not mine"})
	office.call(http.StatusOK, "POST", resolve, fields{"note": "Tyre changed, back on the road"}, nil)
	l := read[api.AlertList](office, alertsPath+"?tab=resolved")
	if len(l.Alerts) != 1 || l.Alerts[0].Resolved == nil || l.Alerts[0].Resolved.Note != "Tyre changed, back on the road" || orEmpty(l.Alerts[0].Resolved.By) != "Owner of Notified Logistics" {
		t.Errorf("the resolved alert, its note and who resolved it: %+v", l.Alerts)
	}
}

// TestAlertsFromTheRoad (FR-033, FR-035): what a driver sends the office
// raises an alert: a message, a report that arrived after the office had
// moved the load on, and a delivery texted in without proof, which the proof
// then clears.
func TestAlertsFromTheRoad(t *testing.T) {
	e := newEnv(t)
	office := e.company("Road Alerts")
	driverID, phone, pin := office.addDriver("Tsegaye Mamo")
	first, _ := office.book("Addis Ababa", "Adama", driverID)
	second, tracking := office.book("Addis Ababa", "Bishoftu", driverID)
	d := e.signIn(phone, pin)
	alert := func(id, typ string) string {
		t.Helper()
		return scalar[string](t, `SELECT coalesce(max(message), '') FROM alerts WHERE shipment_id = $1 AND alert_type = $2 AND acknowledged_at IS NULL`, id, typ)
	}

	resp, _ := d.sync(service.SyncRequest{Messages: []service.SyncMessage{{ClientID: clientID(), ShipmentID: first, Text: "Loading bay closed until noon"}}})
	if len(resp.Results) != 1 || !resp.Results[0].OK {
		t.Fatalf("message: %+v", resp.Results)
	}
	if got := alert(first, "driver_message"); !strings.Contains(got, "Tsegaye Mamo") || !strings.Contains(got, "Loading bay closed") {
		t.Errorf("driver message alert %q", got)
	}

	if r := d.status(clientID(), first, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}
	d.statusAt(clientID(), first, "delayed", time.Now().Add(-time.Hour))
	if got := alert(first, "sync_conflict"); !strings.Contains(got, "while offline") {
		t.Errorf("an offline report the office had overtaken: alert %q", got)
	}

	if r := d.status(clientID(), second, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}
	office.call(http.StatusOK, "POST", "/api/v1/sms/simulate", fields{"from": phone, "body": "ET " + shipments.ShortRef(tracking) + " 4"}, nil)
	if got := alert(second, "delivered_without_pod"); !strings.Contains(got, "without a signature") {
		t.Fatalf("delivered by SMS: alert %q", got)
	}
	if r := d.pod(service.SyncPOD{ShipmentID: second, RecipientName: "Store keeper"}); !r.OK {
		t.Fatalf("proof after the text: %+v", r)
	}
	if got := alert(second, "delivered_without_pod"); got != "" {
		t.Errorf("the proof should clear the alert, still open: %q", got)
	}
}
