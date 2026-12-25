//go:build integration

package integration

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/service"
)

// TestSyncReplayIsIdempotent (FR-039): a phone that loses the response
// resends the same change, which must not be applied twice.
func TestSyncReplayIsIdempotent(t *testing.T) {
	e := newEnv(t)
	office := e.company("Replay Logistics")
	driverID, phone, pin := office.addDriver("Tigist Haile")
	shipmentID, _ := office.book("Addis Ababa", "Hawassa", driverID)
	d := e.signIn(phone, pin)

	id := clientID()
	for i := range 2 {
		if r := d.status(id, shipmentID, "in_transit"); !r.OK {
			t.Fatalf("attempt %d: %+v", i+1, r)
		}
	}
	if n := scalar[int64](t, `SELECT count(*) FROM shipment_events WHERE shipment_id = $1 AND to_status = 'in_transit'`, shipmentID); n != 1 {
		t.Errorf("in_transit recorded %d times, want 1", n)
	}
}

// TestOfficeDecisionWinsOverStaleDriverUpdate (FR-040): once the office
// cancels, an update queued on a phone that was offline must not revive the
// shipment.
func TestOfficeDecisionWinsOverStaleDriverUpdate(t *testing.T) {
	e := newEnv(t)
	office := e.company("Conflict Haulage")
	driverID, phone, pin := office.addDriver("Mulugeta Alemu")
	shipmentID, _ := office.book("Addis Ababa", "Dire Dawa", driverID)
	d := e.signIn(phone, pin)

	tappedOffline := time.Now()
	time.Sleep(10 * time.Millisecond)
	office.mustPost("/app/shipments/"+shipmentID+"/cancel", url.Values{"reason": {"customer_request"}})

	// Made before the cancellation, sent after it.
	r := d.statusAt(clientID(), shipmentID, "in_transit", tappedOffline)
	if r.OK || r.Retry || r.Code != "stale" {
		t.Errorf("queued update: %+v, want a final STALE rejection", r)
	}
	if n := scalar[int64](t, `SELECT count(*) FROM shipment_events WHERE shipment_id = $1 AND event_type = 'conflict'`, shipmentID); n != 1 {
		t.Errorf("%d conflict events recorded, want 1", n)
	}

	// Made after it: not a move a driver can make on a cancelled shipment.
	if r := d.status(clientID(), shipmentID, "in_transit"); r.OK || r.Retry {
		t.Errorf("update after cancellation: %+v, want a final rejection", r)
	}
	if got := scalar[string](t, `SELECT status FROM shipments WHERE id = $1`, shipmentID); got != "cancelled" {
		t.Errorf("status %q, want cancelled", got)
	}
}

// TestSlowPhoneClock (FR-039; R2): a phone whose clock is a minute and a
// half slow can start a trip just assigned to it. Its times are corrected by
// the difference between its clock and the server's, however small.
func TestSlowPhoneClock(t *testing.T) {
	e := newEnv(t)
	office := e.company("Slow Clock Freight")
	driverID, phone, pin := office.addDriver("Hana Girma")
	shipmentID, _ := office.book("Addis Ababa", "Adama", driverID)
	d := e.signIn(phone, pin)

	slow := time.Now().Add(-90 * time.Second)
	resp, code := d.sync(service.SyncRequest{DeviceTime: &slow, Statuses: []service.SyncStatus{{
		ClientID: clientID(), ShipmentID: shipmentID, Status: "in_transit", RecordedAt: slow,
	}}})
	if code != http.StatusOK || len(resp.Results) != 1 || !resp.Results[0].OK {
		t.Fatalf("start trip from a slow phone: status %d, results %+v", code, resp.Results)
	}
	if got := scalar[string](t, `SELECT status FROM shipments WHERE id = $1`, shipmentID); got != "in_transit" {
		t.Errorf("status %q, want in_transit", got)
	}
}

// TestResentSyncIsNotAConflict (FR-040; R3): a phone that never got the
// answer to a sync sends it again. Each change gets the answer it got the
// first time, and nothing is recorded twice.
func TestResentSyncIsNotAConflict(t *testing.T) {
	e := newEnv(t)
	office := e.company("Resend Transport")
	driverID, phone, pin := office.addDriver("Dawit Alemu")
	shipmentID, _ := office.book("Addis Ababa", "Adama", driverID)
	d := e.signIn(phone, pin)

	// Recorded after the booking: anything before it is out of date.
	now := time.Now()
	req := service.SyncRequest{Statuses: []service.SyncStatus{
		{ClientID: clientID(), ShipmentID: shipmentID, Status: "in_transit", RecordedAt: now},
		{ClientID: clientID(), ShipmentID: shipmentID, Status: "arrived", RecordedAt: now.Add(time.Millisecond)},
	}}
	time.Sleep(5 * time.Millisecond)
	for i := range 2 {
		resp, code := d.sync(req)
		if code != http.StatusOK || len(resp.Results) != 2 {
			t.Fatalf("attempt %d: status %d, results %+v", i+1, code, resp.Results)
		}
		for _, r := range resp.Results {
			if !r.OK {
				t.Errorf("attempt %d: %+v, want ok", i+1, r)
			}
		}
	}
	if n := scalar[int64](t, `SELECT count(*) FROM shipment_events WHERE shipment_id = $1 AND event_type IN ('status_changed', 'conflict')`, shipmentID); n != 2 {
		t.Errorf("%d status events, want 2", n)
	}

	// A change refused as out of date is refused again, once.
	stale := clientID()
	office.mustPost("/app/shipments/"+shipmentID+"/status", url.Values{"status": {"in_transit"}})
	for i := range 2 {
		if r := d.statusAt(stale, shipmentID, "issue", now.Add(-time.Minute)); r.OK || r.Code != "stale" {
			t.Errorf("attempt %d: %+v, want STALE", i+1, r)
		}
	}
	if n := scalar[int64](t, `SELECT count(*) FROM shipment_events WHERE shipment_id = $1 AND event_type = 'conflict'`, shipmentID); n != 1 {
		t.Errorf("%d conflicts recorded, want 1", n)
	}
}

// TestDriverMessagesAreTheOffice (FR-035; R4): the driver's own notes don't
// come back as messages from the office, and a cancellation without a note
// still says something.
func TestDriverMessagesAreTheOffice(t *testing.T) {
	e := newEnv(t)
	office := e.company("Message Movers")
	driverID, phone, pin := office.addDriver("Tigist Bekele")
	shipmentID, _ := office.book("Addis Ababa", "Adama", driverID)
	d := e.signIn(phone, pin)

	resp, code := d.sync(service.SyncRequest{Messages: []service.SyncMessage{{
		ClientID: clientID(), ShipmentID: shipmentID, Text: "Loading now", RecordedAt: time.Now(),
	}}})
	if code != http.StatusOK || len(resp.Results) != 1 || !resp.Results[0].OK {
		t.Fatalf("send note: status %d, results %+v", code, resp.Results)
	}
	office.mustPost("/app/shipments/"+shipmentID+"/cancel", url.Values{"reason": {"customer_request"}})

	resp, _ = d.sync(service.SyncRequest{})
	var cancelled *service.DriverMessage
	for i, m := range resp.Messages {
		if strings.Contains(m.Text, "Loading now") {
			t.Errorf("the driver's own note came back from %q", m.From)
		}
		if m.Kind == "cancelled" {
			cancelled = &resp.Messages[i]
		}
	}
	if cancelled == nil {
		t.Fatalf("no cancellation among %+v", resp.Messages)
	}
	if cancelled.Text != "The office cancelled this shipment." || cancelled.Note != "" || cancelled.ShipmentID != shipmentID {
		t.Errorf("cancellation %+v", *cancelled)
	}
}

// TestManyMessagesArriveInPages (FR-035, FR-039; L8): more messages than one
// sync carries come in the next ones, none skipped.
func TestManyMessagesArriveInPages(t *testing.T) {
	e := newEnv(t)
	office := e.company("Chatty Cargo")
	driverID, phone, pin := office.addDriver("Meron Tadesse")
	shipmentID, _ := office.book("Addis Ababa", "Adama", driverID)
	d := e.signIn(phone, pin)
	first, _ := d.sync(service.SyncRequest{})
	notesToDriver(t, shipmentID, 650)

	got := map[string]bool{}
	since := first.Cursor
	for round := 1; ; round++ {
		if round > 5 {
			t.Fatal("still more messages after five syncs")
		}
		resp, code := d.sync(service.SyncRequest{Since: since})
		if code != http.StatusOK {
			t.Fatalf("sync %d: status %d", round, code)
		}
		for _, m := range resp.Messages {
			if strings.HasPrefix(m.Text, "Note ") {
				got[m.Text] = true
			}
		}
		since = resp.Cursor
		if !resp.More {
			break
		}
	}
	if len(got) != 650 {
		t.Errorf("%d of 650 messages arrived", len(got))
	}
}

// TestPositionsKeptAfterReassignment (FR-019; L9): positions a driver
// recorded offline for a load the office meanwhile gave to someone else are
// kept.
func TestPositionsKeptAfterReassignment(t *testing.T) {
	e := newEnv(t)
	office := e.company("Handover Positions")
	firstID, phone, pin := office.addDriver("Yonas Haile")
	secondID, _, _ := office.addDriver("Sara Mekonnen")
	shipmentID, _ := office.book("Addis Ababa", "Adama", firstID)
	d := e.signIn(phone, pin)
	if r := d.status(clientID(), shipmentID, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}
	office.mustPost("/app/shipments/"+shipmentID+"/assign", url.Values{"driver_id": {secondID}})

	resp, code := d.sync(service.SyncRequest{Locations: []service.SyncLocation{{
		ClientID: clientID(), ShipmentID: shipmentID, Lat: 8.75, Lng: 38.98, RecordedAt: time.Now().Add(-10 * time.Minute),
	}}})
	if code != http.StatusOK || resp.LocationsStored != 1 {
		t.Fatalf("sync: status %d, %d positions stored, want 1", code, resp.LocationsStored)
	}
	if n := scalar[int64](t, `SELECT count(*) FROM tracking_events WHERE shipment_id = $1 AND driver_id = $2`, shipmentID, firstID); n != 1 {
		t.Errorf("%d positions for the first driver, want 1", n)
	}

	// A load the driver never had takes no positions from them, nor does
	// another company's or one that isn't there; the rest of the sync does.
	other, _ := office.book("Addis Ababa", "Hawassa", secondID)
	theirs, _ := e.company("Next Door Positions").book("Addis Ababa", "Hawassa", "")
	var locs []service.SyncLocation
	for _, id := range []string{other, theirs, uuid.NewString(), "not-an-id", shipmentID} {
		locs = append(locs, service.SyncLocation{ClientID: clientID(), ShipmentID: id, Lat: 8.76, Lng: 38.98, RecordedAt: time.Now()})
	}
	resp, _ = d.sync(service.SyncRequest{Locations: locs})
	if resp.LocationsStored != 1 {
		t.Errorf("%d positions stored, want only the one of the driver's own load", resp.LocationsStored)
	}
	if n := scalar[int64](t, `SELECT count(*) FROM tracking_events WHERE shipment_id = ANY($1::uuid[])`, []string{other, theirs}); n != 0 {
		t.Errorf("%d positions stored for someone else's loads", n)
	}
}

// TestPositionsSentAgain (FR-019, FR-039): positions sent again, because the
// answer to them was lost, are stored once. The phone's clock is measured
// anew with each request, so the second time they are a moment apart from
// the first.
func TestPositionsSentAgain(t *testing.T) {
	e := newEnv(t)
	office := e.company("Lost Answers Freight")
	driverID, phone, pin := office.addDriver("Rahel Tesfaye")
	id, _ := office.book("Addis Ababa", "Adama", driverID)
	d := e.signIn(phone, pin)
	if r := d.status(clientID(), id, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}
	// A phone an hour fast, with positions 30 seconds apart. One it took
	// before it made UUIDs has no ID.
	clock := time.Now().Add(time.Hour)
	var locs []service.SyncLocation
	for i := range 20 {
		locs = append(locs, service.SyncLocation{
			ClientID: uuid.NewString(), ShipmentID: id, Lat: 8.75 + float64(i)*0.001, Lng: 38.98,
			RecordedAt: clock.Add(time.Duration(i-20) * 30 * time.Second),
		})
	}
	locs[3].ClientID, locs[4].ClientID = "", "loc-4"
	for _, late := range []time.Duration{0, 1700 * time.Millisecond, 9 * time.Second} {
		sent := clock.Add(-late) // on its way for longer
		if resp, code := d.sync(service.SyncRequest{DeviceTime: &sent, Locations: locs}); code != http.StatusOK || resp.LocationsStored != 20 {
			t.Fatalf("sync: status %d, %d positions stored, want 20", code, resp.LocationsStored)
		}
	}
	if n := scalar[int64](t, `SELECT count(*) FROM tracking_events WHERE shipment_id = $1`, id); n != 20 {
		t.Errorf("%d positions kept of 20 sent three times", n)
	}
}

// TestSyncNamesTheTruck (FR-009): a load reaches the phone with its truck's
// plate, also once the truck is out of service.
func TestSyncNamesTheTruck(t *testing.T) {
	e := newEnv(t)
	office := e.company("Named Trucks Freight")
	driverID, phone, pin := office.addDriver("Meseret Alemu")
	id, _ := office.book("Addis Ababa", "Adama", driverID)
	plain, _ := office.book("Addis Ababa", "Adama", driverID)
	exec(t, `WITH v AS (
		INSERT INTO vehicles (tenant_id, plate_number, vehicle_type, is_active)
		SELECT tenant_id, 'AA-3-99887', 'truck', false FROM shipments WHERE id = $1 RETURNING id
	) UPDATE shipments SET vehicle_id = v.id FROM v WHERE shipments.id = $1`, id)
	resp, code := e.signIn(phone, pin).sync(service.SyncRequest{})
	if code != http.StatusOK || len(resp.Shipments) != 2 {
		t.Fatalf("sync: status %d, %d loads, want 2", code, len(resp.Shipments))
	}
	for _, sh := range resp.Shipments {
		if want := map[string]string{id: "AA-3-99887", plain: ""}[sh.ID]; sh.Vehicle != want {
			t.Errorf("a load's truck is %q, want %q", sh.Vehicle, want)
		}
	}
}

// TestFleetMapKeepsTheNewestPosition (FR-028; O3): the map reads each
// driver's newest position from its own table, which the positions keep up
// to date as they arrive, thousands at a time and in any order.
func TestFleetMapKeepsTheNewestPosition(t *testing.T) {
	e := newEnv(t)
	office := e.company("Last Seen Logistics")
	driverID, phone, pin := office.addDriver("Mulugeta Bekele")
	shipmentID, _ := office.book("Addis Ababa", "Adama", driverID)
	d := e.signIn(phone, pin)
	if r := d.status(clientID(), shipmentID, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}
	pin1 := func() (lat float64, at time.Time, n int) {
		t.Helper()
		var m struct {
			Drivers []struct {
				ID  string    `json:"id"`
				Lat float64   `json:"lat"`
				At  time.Time `json:"at"`
			} `json:"drivers"`
		}
		p := office.get("/app/api/map")
		if err := json.Unmarshal([]byte(p.Body), &m); err != nil {
			t.Fatalf("map data: %v\n%s", err, p.Body)
		}
		for _, dr := range m.Drivers {
			if dr.ID == driverID {
				return dr.Lat, dr.At, len(m.Drivers)
			}
		}
		return 0, time.Time{}, len(m.Drivers)
	}
	if _, _, n := pin1(); n != 0 {
		t.Fatalf("%d drivers on the map before any position", n)
	}

	// A phone back from a day without signal: 2,500 fixes a minute apart,
	// heading south-east.
	start := time.Now().Add(-2500 * time.Minute)
	fixes := make([]service.SyncLocation, 2500)
	battery := 61
	for i := range fixes {
		fixes[i] = service.SyncLocation{
			ClientID: fmt.Sprintf("fix-%d", i), ShipmentID: shipmentID,
			Lat: 9.0 - float64(i)*0.0001, Lng: 38.74 + float64(i)*0.0001, RecordedAt: start.Add(time.Duration(i) * time.Minute),
		}
	}
	fixes[2499].Battery = &battery
	resp, code := d.sync(service.SyncRequest{Locations: fixes})
	if code != http.StatusOK || resp.LocationsStored != 2500 {
		t.Fatalf("sync: status %d, %d positions stored, want 2500", code, resp.LocationsStored)
	}
	if n := scalar[int64](t, `SELECT count(*) FROM tracking_events WHERE shipment_id = $1`, shipmentID); n != 2500 {
		t.Fatalf("%d positions kept, want 2500", n)
	}
	lat, at, _ := pin1()
	if math.Abs(lat-(9.0-2499*0.0001)) > 1e-6 || at.Sub(fixes[2499].RecordedAt).Abs() > time.Second {
		t.Errorf("the map shows %.4f at %s, want the newest fix", lat, at)
	}
	if b := scalar[int32](t, `SELECT battery_level FROM driver_positions WHERE driver_id = $1`, driverID); b != 61 {
		t.Errorf("battery %d, want 61", b)
	}

	// The same batch again, as after a lost response, adds nothing; nor do
	// older fixes that arrive late move the pin back.
	d.sync(service.SyncRequest{Locations: fixes[:1200]})
	d.sync(service.SyncRequest{Locations: []service.SyncLocation{{
		ClientID: clientID(), ShipmentID: shipmentID, Lat: 9.5, Lng: 38.74, RecordedAt: start.Add(-time.Hour),
	}}})
	if n := scalar[int64](t, `SELECT count(*) FROM tracking_events WHERE shipment_id = $1`, shipmentID); n != 2501 {
		t.Errorf("%d positions kept, want 2501", n)
	}
	if lat, _, _ := pin1(); math.Abs(lat-(9.0-2499*0.0001)) > 1e-6 {
		t.Errorf("an older fix moved the pin to %.4f", lat)
	}
	// A newer one does.
	d.sync(service.SyncRequest{Locations: []service.SyncLocation{{
		ClientID: clientID(), ShipmentID: shipmentID, Lat: 8.6, Lng: 39.2, RecordedAt: time.Now(),
	}}})
	if lat, _, _ := pin1(); math.Abs(lat-8.6) > 1e-6 {
		t.Errorf("the pin is at %.4f, want 8.6", lat)
	}

	// The map still shows only the last week, and only active drivers.
	exec(t, `UPDATE driver_positions SET recorded_at = NOW() - INTERVAL '8 days' WHERE driver_id = $1`, driverID)
	if _, _, n := pin1(); n != 0 {
		t.Error("a position more than a week old should be off the map")
	}
}

// TestSyncRefusals (FR-039, FR-040): each item the server refuses carries
// a stable code the app chooses its words by, and the whole request is
// answered 413 when too large and 403 tenant_suspended when the company is
// paused, so the app knows to halve its batches, or to keep everything and
// wait.
func TestSyncRefusals(t *testing.T) {
	e := newEnv(t)
	office := e.company("Refusing Freight")
	driverID, phone, pin := office.addDriver("Mulu Getachew")
	otherID, _, _ := office.addDriver("Yonas Alemu")
	d := e.signIn(phone, pin)

	cancelled, _ := office.book("Addis Ababa", "Adama", driverID)
	office.mustPost("/app/shipments/"+cancelled+"/cancel", url.Values{"reason": {"duplicate"}})
	given, _ := office.book("Addis Ababa", "Hawassa", driverID)
	office.mustPost("/app/shipments/"+given+"/assign", url.Values{"driver_id": {otherID}})
	nobodys, _ := office.book("Addis Ababa", "Dire Dawa", "")
	mine, _ := office.book("Addis Ababa", "Bahir Dar", driverID)

	for _, c := range []struct {
		why, shipment, status, code string
	}{
		{"a cancelled load", cancelled, "in_transit", "cancelled"},
		{"a load given to another driver", given, "in_transit", "reassigned"},
		{"a load no one has", nobodys, "in_transit", "not_found"},
		{"no such load", "00000000-0000-0000-0000-000000000000", "in_transit", "not_found"},
		{"a status that doesn't exist", mine, "teleported", "invalid"},
	} {
		if r := d.status(clientID(), c.shipment, c.status); r.OK || r.Retry || r.Code != c.code || r.Message == "" {
			t.Errorf("%s: %+v, want %s", c.why, r, c.code)
		}
	}

	// Too large, even once it is unzipped.
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	_, _ = w.Write([]byte(`{"statuses": [], "pad": "`))
	_, _ = w.Write(bytes.Repeat([]byte("x"), 33<<20))
	_, _ = w.Write([]byte(`"}`))
	_ = w.Close()
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/v1/driver/sync", &gz)
	req.Header.Set("Authorization", "Bearer "+d.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var fail apiFailure
	_ = json.NewDecoder(res.Body).Decode(&fail)
	res.Body.Close()
	if res.StatusCode != http.StatusRequestEntityTooLarge || fail.Error.Code != "too_large" {
		t.Errorf("a sync of 33 MB unzipped: status %d %q", res.StatusCode, fail.Error.Code)
	}

	// A paused company.
	exec(t, `UPDATE tenants SET is_active = false WHERE id = (SELECT tenant_id FROM users WHERE id = $1)`, driverID)
	fail = apiFailure{}
	if st := e.api(http.MethodPost, "/api/v1/driver/sync", d.token, service.SyncRequest{DeviceID: "d"}, &fail); st != http.StatusForbidden || fail.Error.Code != "tenant_suspended" {
		t.Errorf("a suspended company's driver: status %d %q", st, fail.Error.Code)
	}
}
