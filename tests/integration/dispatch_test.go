//go:build integration

package integration

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/service"
)

// TestDeliveredAlertCanBeTurnedOff (FR-033): a delivery shows as an info
// alert unless the company turns that off in Settings.
func TestDeliveredAlertCanBeTurnedOff(t *testing.T) {
	e := newEnv(t)
	office := e.company("Delivered Alerts")
	driverID, phone, pin := office.addDriver("Hiwot Assefa")
	first, _ := office.book("Addis Ababa", "Adama", driverID)
	second, _ := office.book("Addis Ababa", "Adama", driverID)
	d := e.signIn(phone, pin)
	deliver := func(id string) {
		t.Helper()
		if r := d.status(clientID(), id, "in_transit"); !r.OK {
			t.Fatalf("depart: %+v", r)
		}
		if r := d.pod(service.SyncPOD{ShipmentID: id, RecipientName: "Store keeper"}); !r.OK {
			t.Fatalf("proof of delivery: %+v", r)
		}
	}
	deliver(first)
	if n := scalar[int64](t, `SELECT count(*) FROM alerts WHERE shipment_id = $1 AND alert_type = 'delivered' AND severity = 'info'`, first); n != 1 {
		t.Fatalf("%d delivered alerts, want 1", n)
	}

	office.call(http.StatusOK, "PATCH", "/api/v1/settings", fields{"alert_on_delivery": false}, nil)
	deliver(second)
	if n := scalar[int64](t, `SELECT count(*) FROM alerts WHERE shipment_id = $1 AND alert_type = 'delivered'`, second); n != 0 {
		t.Errorf("%d delivered alerts with the setting off, want 0", n)
	}
}

// TestAlertEmails (FR-033): staff choose which alerts reach them by email;
// only a confirmed address gets them.
func TestAlertEmails(t *testing.T) {
	e := newEnv(t)
	office := e.company("Email Alerts")
	office.call(http.StatusOK, "PUT", "/api/v1/me/alert-emails", fields{"codes": []string{"issue_reported"}}, nil)
	driverID, phone, pin := office.addDriver("Getachew Mamo")
	shipmentID, tracking := office.book("Addis Ababa", "Gondar", driverID)
	d := e.signIn(phone, pin)
	report := func(status, reason string) {
		t.Helper()
		resp, code := d.sync(service.SyncRequest{Statuses: []service.SyncStatus{{
			ClientID: clientID(), ShipmentID: shipmentID, Status: status, Reason: reason, RecordedAt: time.Now(),
		}}})
		if code != http.StatusOK || len(resp.Results) != 1 || !resp.Results[0].OK {
			t.Fatalf("report %s: %d %+v", status, code, resp.Results)
		}
	}
	report("in_transit", "")
	report("issue", "breakdown")
	time.Sleep(300 * time.Millisecond)
	for _, it := range e.inbox.Items() {
		if it.Kind == "email" && it.To == office.email && strings.Contains(it.Title, tracking) {
			t.Fatal("an alert was emailed to an address that isn't confirmed")
		}
	}

	office.confirmEmail()
	report("delayed", "traffic")
	report("issue", "accident")
	// The accident is news though the breakdown's alert was still open.
	if n := scalar[int64](t, `SELECT count(*) FROM alerts WHERE shipment_id = $1 AND alert_type = 'issue_reported'`, shipmentID); n != 2 {
		t.Errorf("%d problem alerts, want 2", n)
	}
	if n := scalar[int64](t, `SELECT count(*) FROM alerts WHERE shipment_id = $1 AND alert_type = 'issue_reported' AND acknowledged_at IS NULL`, shipmentID); n != 1 {
		t.Errorf("%d open problem alerts, want only the newest", n)
	}
	mail := e.received("email", office.email, tracking)
	if !strings.HasPrefix(mail.Title, "Issue reported") || !strings.Contains(mail.Body, "/app/shipments/"+shipmentID) {
		t.Errorf("alert email %q should name the alert and link to the shipment:\n%s", mail.Title, mail.Body)
	}
	for _, it := range e.inbox.Items() {
		if it.Kind == "email" && it.To == office.email && strings.HasPrefix(it.Title, "Delay") {
			t.Errorf("a delay was emailed, though only problems were chosen: %q", it.Title)
		}
	}
}

// TestHeadingAwayFromTheDestination (FR-019, FR-033): a truck getting
// further from the drop-off over an hour raises one alert, and the trip's
// positions export as CSV.
func TestHeadingAwayFromTheDestination(t *testing.T) {
	e := newEnv(t)
	ctx := everyone
	office := e.company("Deviation Lines")
	driverID, phone, pin := office.addDriver("Kassa Worku")
	shipmentID, _ := office.book("Addis Ababa", "Adama", driverID)
	d := e.signIn(phone, pin)
	now := time.Now()
	if r := d.status(clientID(), shipmentID, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}
	// The truck left two hours ago.
	exec(t, `UPDATE shipments SET picked_up_at = NOW() - INTERVAL '2 hours' WHERE id = $1`, shipmentID)
	ping := func(lat, lng float64, at time.Time) {
		t.Helper()
		if _, code := d.sync(service.SyncRequest{Locations: []service.SyncLocation{{
			ClientID: clientID(), ShipmentID: shipmentID, Lat: lat, Lng: lng, RecordedAt: at,
		}}}); code != http.StatusOK {
			t.Fatalf("sync position: %d", code)
		}
	}
	// An hour ago near Mojo, 17 km from Adama; now back in Addis Ababa, 75 km away.
	ping(8.5833, 39.1167, now.Add(-60*time.Minute))
	ping(9.03, 38.74, now.Add(-5*time.Minute))
	for range 2 {
		if err := e.svc.Jobs.CheckRoutes(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := scalar[int64](t, `SELECT count(*) FROM alerts WHERE shipment_id = $1 AND alert_type = 'route_deviation'`, shipmentID); n != 1 {
		t.Fatalf("%d route alerts, want 1", n)
	}
	if msg := scalar[string](t, `SELECT message FROM alerts WHERE shipment_id = $1 AND alert_type = 'route_deviation'`, shipmentID); !strings.Contains(msg, "moving away from Adama") {
		t.Errorf("alert %q should say the truck is moving away from Adama", msg)
	}

	if _, list := office.fetch(shipmentsPath + "/" + shipmentID + "/positions.csv"); !strings.Contains(string(list), "Recorded,Latitude,Longitude") || !strings.Contains(string(list), "9.030000,38.740000") {
		t.Errorf("the positions as CSV:\n%s", list)
	}

	// The phone was quiet for 55 minutes while the truck moved 75 km: a
	// gap, which the map draws dashed rather than as road driven.
	trail := read[api.Trail](office, shipmentsPath+"/"+shipmentID+"/trail")
	if len(trail.Points) != 2 || len(trail.Gaps) != 1 || trail.Gaps[0].At != 1 || trail.Gaps[0].Minutes != 55 {
		t.Errorf("trail = %+v, want two positions with a 55-minute gap before the second", trail)
	}
}

// TestALongTripEndsWhereTheTruckIs: the shipment page draws a long trip's
// newest positions, so the line ends at the truck, and the CSV still has
// every one (AC-030.7).
func TestALongTripEndsWhereTheTruckIs(t *testing.T) {
	e := newEnv(t)
	office := e.company("Long Haul Logistics")
	driverID, phone, pin := office.addDriver("Tesfaye Mamo")
	shipmentID, _ := office.book("Addis Ababa", "Mekelle", driverID)
	d := e.signIn(phone, pin)
	if r := d.status(clientID(), shipmentID, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}
	exec(t, `UPDATE shipments SET picked_up_at = NOW() - INTERVAL '3 days' WHERE id = $1`, shipmentID)
	// 2,500 positions a minute apart heading north; the newest is at 9.25 N.
	exec(t, `INSERT INTO tracking_events (tenant_id, shipment_id, driver_id, client_id, latitude, longitude, recorded_at)
		SELECT s.tenant_id, s.id, s.driver_id, gen_random_uuid(), 9.0 + i * 0.0001, 38.74,
		       NOW() - (2500 - i) * INTERVAL '1 minute'
		FROM shipments s, generate_series(1, 2500) i WHERE s.id = $1`, shipmentID)

	load := shipmentsPath + "/" + shipmentID
	trail := read[api.Trail](office, load+"/trail")
	if n := len(trail.Points); n != 2000 || trail.Points[n-1][0] != 9.25 || !trail.Capped {
		t.Errorf("the map has %d positions ending at %v, capped %t, want 2000 ending at 9.25 N", n, trail.Points[n-1], trail.Capped)
	}
	list := read[api.TripPositions](office, load+"/positions")
	if n := len(list.Positions); n != 200 || list.Positions[0].Lat != 9.25 || !list.Capped {
		t.Errorf("%d positions are listed from %v, capped %t, want the newest 200", n, list.Positions[0], list.Capped)
	}
	if _, csv := office.fetch(load + "/positions.csv"); strings.Count(string(csv), "\n")-1 != 2500 {
		t.Errorf("the CSV has %d positions, want all 2500", strings.Count(string(csv), "\n")-1)
	}
}

// TestNewDestinationTextsTheDriver (FR-011): moving an assigned load's
// drop-off texts the driver, who may be driving with the app closed, and
// shows in the app.
func TestNewDestinationTextsTheDriver(t *testing.T) {
	e := newEnv(t)
	office := e.company("Redirect Cargo")
	driverID, phone, pin := office.addDriver("Lemlem Desta")
	shipmentID, tracking := office.book("Addis Ababa", "Adama", driverID)
	d := e.signIn(phone, pin)
	office.edit(shipmentID, fields{"destination": fields{"city": "Hawassa", "address": "Customer warehouse"}})
	sms := e.received("sms", phone, "now goes to Hawassa")
	if !strings.Contains(sms.Body, shipments.ShortRef(tracking)) {
		t.Errorf("SMS %q should name the shipment", sms.Body)
	}
	resp, _ := d.sync(service.SyncRequest{})
	shown := false
	for _, m := range resp.Messages {
		shown = shown || strings.Contains(m.Text, "destination")
	}
	if !shown {
		t.Errorf("the app should say the destination changed: %+v", resp.Messages)
	}
}

// TestSearchByPhoneInAnyForm (FR-009): a customer's number finds their
// shipments however it is typed.
func TestSearchByPhoneInAnyForm(t *testing.T) {
	e := newEnv(t)
	office := e.company("Phone Search")
	id, _ := office.book("Addis Ababa", "Adama", "")
	local := scalar[string](t, `SELECT customer_phone FROM shipments WHERE id = $1`, id)
	intl := "+251 " + local[1:4] + " " + local[4:7] + " " + local[7:]
	if !office.lists("q="+url.QueryEscape(intl), id) {
		t.Errorf("searching %q didn't find the shipment", intl)
	}
	if office.lists("q="+url.QueryEscape("+251 900 000 000"), id) {
		t.Error("another number found the shipment")
	}
}

// TestPlannedPickup (FR-006, FR-033): a load booked days ahead is not late
// before it leaves, its ETA counts from the pickup, and a missed pickup is
// flagged.
func TestPlannedPickup(t *testing.T) {
	e := newEnv(t)
	ctx := everyone
	office := e.company("Pickup Freight")
	driverID, phone, pin := office.addDriver("Hana Girma")
	load := booking()
	load["driver_id"], load["planned_pickup"] = driverID, time.Now().Add(72*time.Hour)
	shipmentID, _ := office.bookLoad(load)

	if !scalar[bool](t, `SELECT estimated_delivery > planned_pickup_at FROM shipments WHERE id = $1`, shipmentID) {
		t.Error("the booking ETA should count from the planned pickup")
	}
	if err := e.svc.Jobs.CheckPickups(ctx); err != nil {
		t.Fatal(err)
	}
	// Even with its ETA in the past, a load not yet on the road is not "late".
	exec(t, `UPDATE shipments SET estimated_delivery = NOW() - INTERVAL '1 hour' WHERE id = $1`, shipmentID)
	if err := e.svc.Jobs.CheckETAs(ctx); err != nil {
		t.Fatal(err)
	}
	if n := scalar[int64](t, `SELECT count(*) FROM alerts WHERE shipment_id = $1`, shipmentID); n != 0 {
		t.Fatalf("%d alerts for a load that isn't due yet, want 0", n)
	}

	exec(t, `UPDATE shipments SET planned_pickup_at = NOW() - INTERVAL '3 hours' WHERE id = $1`, shipmentID)
	if err := e.svc.Jobs.CheckPickups(ctx); err != nil {
		t.Fatal(err)
	}
	msg := scalar[string](t, `SELECT message FROM alerts WHERE shipment_id = $1 AND alert_type = 'pickup_overdue' AND acknowledged_at IS NULL`, shipmentID)
	if !strings.Contains(msg, "the driver has not set off") {
		t.Errorf("pickup alert %q should say the driver hasn't left", msg)
	}

	d := e.signIn(phone, pin)
	if r := d.status(clientID(), shipmentID, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}
	if err := e.svc.Jobs.CheckPickups(ctx); err != nil {
		t.Fatal(err)
	}
	if n := scalar[int64](t, `SELECT count(*) FROM alerts WHERE shipment_id = $1 AND alert_type = 'pickup_overdue' AND acknowledged_at IS NULL`, shipmentID); n != 0 {
		t.Errorf("pickup alert still open after departure")
	}
}

// TestDismissedAlertsStayDismissed (FR-033): the checks run every minute, so
// an alert the office dismissed must not come straight back. A new ETA is a
// new situation and alerts again.
func TestDismissedAlertsStayDismissed(t *testing.T) {
	e := newEnv(t)
	ctx := everyone
	office := e.company("Episode Transport")
	driverID, phone, pin := office.addDriver("Kebede Alemu")
	shipmentID, _ := office.book("Addis Ababa", "Adama", driverID)
	d := e.signIn(phone, pin)
	if r := d.status(clientID(), shipmentID, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}

	exec(t, `UPDATE shipments SET estimated_delivery = NOW() - INTERVAL '1 hour' WHERE id = $1`, shipmentID)
	if err := e.svc.Jobs.CheckETAs(ctx); err != nil {
		t.Fatal(err)
	}
	alertID := scalar[string](t, `SELECT id::text FROM alerts WHERE shipment_id = $1 AND alert_type = 'eta_exceeded' AND acknowledged_at IS NULL`, shipmentID)
	office.call(http.StatusOK, "POST", alertsPath+"/"+alertID+"/resolve", fields{}, nil)

	for range 3 {
		if err := e.svc.Jobs.CheckETAs(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := scalar[int64](t, `SELECT count(*) FROM alerts WHERE shipment_id = $1 AND alert_type = 'eta_exceeded'`, shipmentID); n != 1 {
		t.Errorf("%d ETA alerts after dismissing one, want 1", n)
	}

	exec(t, `UPDATE shipments SET estimated_delivery = NOW() - INTERVAL '10 minutes' WHERE id = $1`, shipmentID)
	if err := e.svc.Jobs.CheckETAs(ctx); err != nil {
		t.Fatal(err)
	}
	if n := scalar[int64](t, `SELECT count(*) FROM alerts WHERE shipment_id = $1 AND alert_type = 'eta_exceeded' AND acknowledged_at IS NULL`, shipmentID); n != 1 {
		t.Errorf("%d open ETA alerts after the ETA moved, want 1", n)
	}

	// Back on time: the alert closes itself.
	exec(t, `UPDATE shipments SET estimated_delivery = NOW() + INTERVAL '2 hours' WHERE id = $1`, shipmentID)
	if err := e.svc.Jobs.CheckETAs(ctx); err != nil {
		t.Fatal(err)
	}
	if n := scalar[int64](t, `SELECT count(*) FROM alerts WHERE shipment_id = $1 AND alert_type = 'eta_exceeded' AND acknowledged_at IS NULL`, shipmentID); n != 0 {
		t.Errorf("%d open ETA alerts once back on time, want 0", n)
	}
}

// TestRepeatDelayIsRecorded (FR-018, FR-033): a second delay report with a
// new cause is news for the office, though the customer isn't texted again.
func TestRepeatDelayIsRecorded(t *testing.T) {
	e := newEnv(t)
	office := e.company("Delay Logistics")
	driverID, phone, pin := office.addDriver("Dawit Bekele")
	shipmentID, _ := office.book("Addis Ababa", "Bahir Dar", driverID)
	exec(t, `UPDATE tenants SET sms_on_delayed = true WHERE id = (SELECT tenant_id FROM shipments WHERE id = $1)`, shipmentID)
	d := e.signIn(phone, pin)
	if r := d.status(clientID(), shipmentID, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}
	report := func(id, reason, note string) service.SyncResult {
		t.Helper()
		resp, code := d.sync(service.SyncRequest{Statuses: []service.SyncStatus{{
			ClientID: id, ShipmentID: shipmentID, Status: "delayed", Reason: reason, Note: note, RecordedAt: time.Now(),
		}}})
		if code != http.StatusOK || len(resp.Results) != 1 {
			t.Fatalf("sync: %d %+v", code, resp.Results)
		}
		return resp.Results[0]
	}

	if r := report(clientID(), "traffic", ""); !r.OK {
		t.Fatalf("first delay: %+v", r)
	}
	second := clientID()
	for range 2 { // the second time is a replay
		if r := report(second, "mechanical_issue", "Gearbox"); !r.OK {
			t.Fatalf("second delay: %+v", r)
		}
	}
	if r := report(clientID(), "mechanical_issue", ""); !r.OK {
		t.Fatalf("same delay again: %+v", r)
	}

	if n := scalar[int64](t, `SELECT count(*) FROM shipment_events WHERE shipment_id = $1 AND event_type = 'status_updated'`, shipmentID); n != 1 {
		t.Errorf("%d delay updates recorded, want 1", n)
	}
	if got := scalar[string](t, `SELECT status_reason FROM shipments WHERE id = $1`, shipmentID); got != "mechanical_issue" {
		t.Errorf("status reason %q, want the new cause", got)
	}
	open := scalar[string](t, `SELECT message FROM alerts WHERE shipment_id = $1 AND alert_type = 'delay_reported' AND acknowledged_at IS NULL`, shipmentID)
	if !strings.Contains(open, "updated the delay") || !strings.Contains(open, "Gearbox") {
		t.Errorf("open delay alert %q should describe the new cause", open)
	}
	if n := scalar[int64](t, `SELECT count(*) FROM sms_messages WHERE shipment_id = $1 AND body LIKE '%is delayed%'`, shipmentID); n != 1 {
		t.Errorf("customer texted %d times about the delay, want 1", n)
	}
	if h := office.timeline(shipmentID); !slices.ContainsFunc(h, func(it api.TimelineItem) bool { return it.Title == "Delay updated" }) {
		t.Errorf("the timeline should show the delay update: %+v", h)
	}
}

// TestCancelReasonsFollowTheRoad (FR-012, FR-034): a load that has left is
// cancelled for what happened on the trip, and reports count the reasons.
func TestCancelReasonsFollowTheRoad(t *testing.T) {
	e := newEnv(t)
	office := e.company("Refusal Road")
	driverID, phone, pin := office.addDriver("Fikru Tola")
	waiting, _ := office.book("Addis Ababa", "Adama", driverID)
	rolling, _ := office.book("Addis Ababa", "Hawassa", driverID)

	office.invalid("a load that hasn't left returned to origin", "reason", "POST", shipmentsPath+"/"+waiting+"/cancel", fields{"reason": "returned_to_origin"})
	d := e.signIn(phone, pin)
	if r := d.status(clientID(), rolling, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}
	office.invalid("a load on the road cancelled as a duplicate booking", "reason", "POST", shipmentsPath+"/"+rolling+"/cancel", fields{"reason": "duplicate"})
	office.cancel(rolling, "recipient_refused")
	office.cancel(waiting, "customer_request")

	// The customer and the driver are told of each, the driver with why,
	// in the order they were cancelled.
	for _, c := range []struct{ id, why string }{{rolling, "Recipient refused delivery"}, {waiting, "Customer request"}} {
		if n := scalar[int64](t, `SELECT count(*) FROM sms_messages WHERE shipment_id = $1 AND body LIKE '%has been cancelled%'`, c.id); n != 1 {
			t.Errorf("customer texted %d times of the cancellation, want 1", n)
		}
		if got := e.received("sms", phone, "CANCELLED: "+c.why).Body; !strings.Contains(got, "Do not deliver it") {
			t.Errorf("the driver's text: %q", got)
		}
	}

	counted := map[string]int{}
	for _, row := range read[api.Report](office, "/api/v1/reports").Cancellations {
		counted[row.Reason.Label] = row.Cancelled
	}
	if counted["Recipient refused delivery"] != 1 || counted["Customer request"] != 1 {
		t.Errorf("reports should count cancellations by reason: %v", counted)
	}
}

// TestAlertBadgeIsPerPerson (FR-033; W3): one dispatcher opening the alert
// list clears their own badge, not a colleague's.
func TestAlertBadgeIsPerPerson(t *testing.T) {
	e := newEnv(t)
	admin := e.company("Badge Logistics")
	disp := admin.dispatcher()
	badge := func(b *browser) int { return b.me().Counts.Alerts }
	exec(t, `INSERT INTO alerts (tenant_id, alert_type, severity, message) VALUES ($1, 'driver_offline', 'warning', 'Quiet driver')`, admin.tenant())
	if a, d := badge(admin), badge(disp); a != 1 || d != 1 {
		t.Fatalf("badges %d and %d, want 1 each", a, d)
	}
	admin.call(http.StatusOK, "POST", alertsPath+"/read", nil, nil)
	if a, d := badge(admin), badge(disp); a != 0 || d != 1 {
		t.Errorf("after the admin opened the list: badges %d and %d, want 0 and 1", a, d)
	}
	// A new alert shows on both again.
	exec(t, `INSERT INTO alerts (tenant_id, alert_type, severity, message, created_at) VALUES ($1, 'sms_paused', 'warning', 'Texts paused', NOW() + INTERVAL '1 second')`, admin.tenant())
	if a, d := badge(admin), badge(disp); a != 1 || d != 2 {
		t.Errorf("after a new alert: badges %d and %d, want 1 and 2", a, d)
	}
}

// TestAmharicNamesFit (FR-006, FR-031; W9): name limits count letters, not
// bytes. An Amharic letter takes three bytes, so 50 letters used to be
// refused as "too long".
func TestAmharicNamesFit(t *testing.T) {
	e := newEnv(t)
	office := e.company("Amharic Names")
	name := strings.Repeat("ሀ", 100) // 300 bytes
	office.addDriver(name)
	if n := scalar[int64](t, `SELECT count(*) FROM users WHERE tenant_id = $1 AND full_name = $2`, office.tenant(), name); n != 1 {
		t.Errorf("%d drivers with the name, want 1", n)
	}
	office.invalid("a name of 121 letters", "full_name", "POST", "/api/v1/drivers", fields{"full_name": strings.Repeat("ሀ", 121), "phone": phoneNumber()})
}

// TestReopenFollowsTheRules (FR-012; L2): reopening is new work. A driver at
// their limit doesn't get the load back, and a read-only company can't
// reopen.
func TestReopenFollowsTheRules(t *testing.T) {
	e := newEnv(t)
	office := e.company("Reopen Rules")
	driverID, _, _ := office.addDriver("Mulu Alemu")
	exec(t, `UPDATE tenants SET max_active_per_driver = 1 WHERE id = $1`, office.tenant())
	first, _ := office.book("Addis Ababa", "Adama", driverID)
	office.cancel(first, "customer_request")
	office.book("Addis Ababa", "Hawassa", driverID) // the driver's one place

	reopen := shipmentsPath + "/" + first + "/reopen"
	office.call(http.StatusOK, "POST", reopen, nil, nil)
	if !scalar[bool](t, `SELECT status = 'pending' AND driver_id IS NULL FROM shipments WHERE id = $1`, first) {
		t.Error("a driver at their limit should not get the reopened load back")
	}
	if note := scalar[string](t, `SELECT note FROM shipment_events WHERE shipment_id = $1 AND event_type = 'unassigned'`, first); !strings.Contains(note, "Mulu Alemu already has 1 active") {
		t.Errorf("unassigned note %q should say why", note)
	}

	office.cancel(first, "customer_request")
	exec(t, `UPDATE tenants SET trial_ends_at = NOW() - INTERVAL '1 minute' WHERE id = $1`, office.tenant())
	if f := office.refused("reopening, read-only", http.StatusPaymentRequired, "plan_limit", "POST", reopen, nil, nil); !strings.Contains(f.Error.Message, "read-only") {
		t.Errorf("reopening, read-only: %q", f.Error.Message)
	}
}

// TestVehicleOnOneTripWithinCapacity (FR-007, FR-032; L3): a truck on one
// driver's trip can't be given to another, nor loaded past its capacity. A
// driver's usual truck in that state is left off rather than blocking the
// assignment.
func TestVehicleOnOneTripWithinCapacity(t *testing.T) {
	e := newEnv(t)
	office := e.company("One Truck Freight")
	var added api.VehicleDetail
	office.call(http.StatusCreated, "POST", "/api/v1/vehicles", fields{"plate": "3-B22222", "type": "heavy_truck", "capacity_kg": 15000}, &added)
	truck := added.Id.String()
	first, _, _ := office.addDriver("Girma Wolde")
	second, _, _ := office.addDriver("Hirut Bekele")

	a, _ := office.book("Addis Ababa", "Adama", "") // 10,000 kg
	office.call(http.StatusOK, "POST", shipmentsPath+"/"+a+"/assign", fields{"driver_id": first, "vehicle_id": truck}, nil)
	b, _ := office.book("Addis Ababa", "Hawassa", "")
	for driver, want := range map[string]string{second: "on Girma Wolde's trip", first: "carries up to 15,000 kg"} {
		if why := office.invalid("a truck already taken or full", "vehicle_id", "POST", shipmentsPath+"/"+b+"/assign", fields{"driver_id": driver, "vehicle_id": truck}); !strings.Contains(why, want) {
			t.Errorf("the refusal should say %q: %q", want, why)
		}
	}

	// The truck is the second driver's usual one: assigning them still works,
	// without it.
	exec(t, `UPDATE users SET vehicle_id = $1 WHERE id = $2`, truck, second)
	office.assign(b, second)
	if !scalar[bool](t, `SELECT driver_id = $2 AND vehicle_id IS NULL FROM shipments WHERE id = $1`, b, second) {
		t.Error("the busy usual truck should have been left off")
	}
}

// TestLoadLimitUnderALock (FR-007; audit D3): two loads given at once to a
// driver with room for one: one is given, the other refused. The test holds
// the driver's row while both assignments start, so they reach the count
// together; without the lock both would count none and both be given.
func TestLoadLimitUnderALock(t *testing.T) {
	e := newEnv(t)
	office := e.company("Busy Driver Freight")
	driverID, _, _ := office.addDriver("Kebede Mekonnen")
	exec(t, `UPDATE tenants SET max_active_per_driver = 1 WHERE id = $1`, office.tenant())
	first, _ := office.book("Addis Ababa", "Adama", "")
	second, _ := office.book("Addis Ababa", "Hawassa", "")

	ctx := context.Background()
	hold, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Rollback(ctx) //nolint:errcheck // no-op after commit
	if _, err := hold.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, driverID); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, id := range []string{first, second} {
		wg.Go(func() {
			office.api("POST", shipmentsPath+"/"+id+"/assign", nil, fields{"driver_id": driverID}, nil)
		})
	}
	time.Sleep(300 * time.Millisecond)
	if n := scalar[int64](t, `SELECT count(*) FROM shipments WHERE driver_id = $1`, driverID); n != 0 {
		t.Fatalf("%d loads given while the driver's row was held: the assignment doesn't wait for it", n)
	}
	if err := hold.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if n := scalar[int64](t, `SELECT count(*) FROM shipments WHERE driver_id = $1 AND status = 'assigned'`, driverID); n != 1 {
		t.Errorf("%d loads given to a driver with room for one", n)
	}
}
