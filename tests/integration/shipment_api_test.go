//go:build integration

package integration

import (
	"bytes"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/service"
)

// A shipment's page through the API (Kiflet/web's wave 5).

func moveCodes(o api.ShipmentOverview) []string {
	out := []string{}
	for _, m := range o.Moves {
		out = append(out, m.Status)
	}
	return out
}

// TestShipmentPageAPI (FR-010, FR-030): a shipment's page as its trip goes
// on: the stages, how far it is, who has it, what may be done, its trail
// and positions, its history in words, and the waybill.
func TestShipmentPageAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Page API")
	id, number := office.book("Addis Ababa", "Hawassa", "")

	o := office.overview(number)
	if o.Shipment.Id.String() != id || o.BookedBy != "Owner of Page API" || o.Driver != nil || o.Vehicle != nil || o.Proof != nil || len(o.ToReview) != 0 || o.Trip.Progress != nil || o.Trip.LastSeen != nil ||
		o.OriginPinned || o.DestinationPinned || o.DueByOffice || o.Late || o.OnTime != nil || o.ChargesSantim != nil {
		t.Errorf("just booked: %+v", o)
	}
	if !slices.Equal(o.Actions, []string{"update", "assign", "cancel", "note", "add_document", "add_charge"}) || len(o.Moves) != 0 || len(o.CancelReasons) == 0 || len(o.QuickMessages) == 0 {
		t.Errorf("what may be done when booked: %v, moves %v", o.Actions, o.Moves)
	}
	if st := o.Trip.Stages; len(st) != 5 || !st[0].Done || !st[0].Current || st[0].At == nil || st[1].Done || st[1].At != nil || st[4].Label != "Delivered" {
		t.Errorf("the stages when booked: %+v", st)
	}

	var truck api.VehicleDetail
	office.call(http.StatusCreated, "POST", "/api/v1/vehicles", map[string]any{"plate": "3-A 44556", "type": "trailer"}, &truck)
	driver, phone, pin := office.addDriver("Hanna Girma")
	office.call(http.StatusOK, "POST", shipmentsPath+"/"+number+"/assign", map[string]any{"driver_id": driver, "vehicle_id": truck.Id}, nil)
	app := e.signIn(phone, pin)
	app.status(clientID(), id, "in_transit")
	// It left an hour ago.
	exec(t, `UPDATE shipments SET created_at = now() - INTERVAL '3 hours', picked_up_at = now() - INTERVAL '1 hour', status_changed_at = now() - INTERVAL '1 hour' WHERE id = $1`, id)
	e.position(id, 8.98, 38.76, 58*time.Minute)
	e.position(id, 8.75, 38.98, 57*time.Minute)
	e.position(id, 7.93, 38.71, time.Minute) // after a hole, near Ziway

	o = office.overview(id)
	if o.Driver == nil || o.Driver.Name != "Hanna Girma" || orEmpty(o.Driver.Phone) == "" || o.Driver.Connection.Code != "live" || o.Vehicle == nil || o.Vehicle.Plate == "" || o.Vehicle.Type.Code != "trailer" {
		t.Errorf("who has it: %+v on %+v", o.Driver, o.Vehicle)
	}
	seen := o.Trip.LastSeen
	if o.Trip.Progress == nil || *o.Trip.Progress < 30 || *o.Trip.Progress > 80 || o.Trip.TotalKm == nil || *o.Trip.LeftKm >= *o.Trip.TotalKm || seen == nil || seen.Lat != 7.93 || seen.Near == "" || !o.Trip.Stages[2].Current {
		t.Errorf("on the way: %+v, seen %+v", o.Trip, seen)
	}
	if !slices.Contains(o.Actions, "message") || slices.Contains(o.Actions, "unassign") || !slices.Equal(moveCodes(o), []string{"delayed", "arrived", "issue", "delivered"}) {
		t.Errorf("what may be done on the road: %v, moves %v", o.Actions, moveCodes(o))
	}
	if m := o.Moves; len(m) == 4 && (m[0].Label != "Mark delayed" || len(m[0].Reasons) == 0 || m[0].WithoutProof || len(m[1].Reasons) != 0 || !m[3].WithoutProof) {
		t.Errorf("the moves: %+v", m)
	}

	var road api.Trail
	office.call(http.StatusOK, "GET", shipmentsPath+"/"+id+"/trail", nil, &road)
	if len(road.Points) != 3 || road.Points[2][0] != 7.93 || len(road.Gaps) != 1 || road.Gaps[0].At != 2 || road.Gaps[0].Minutes != 56 || road.Capped {
		t.Errorf("the trail: %+v", road)
	}
	var positions api.TripPositions
	office.call(http.StatusOK, "GET", shipmentsPath+"/"+id+"/positions", nil, &positions)
	if positions.Total != 3 || len(positions.Positions) != 3 || positions.Positions[0].Lat != 7.93 {
		t.Errorf("the positions, newest first: %+v", positions)
	}
	if res, list := office.fetch(shipmentsPath + "/" + number + "/positions.csv"); res.StatusCode != http.StatusOK || bytes.Count(list, []byte("\n")) != 4 {
		t.Errorf("the positions as a spreadsheet: status %d %s", res.StatusCode, list)
	}
	var paper api.Waybill
	office.call(http.StatusOK, "GET", shipmentsPath+"/"+number+"/waybill", nil, &paper)
	if paper.Company.Name != "Page API" || paper.Shipment.TrackingNumber != number || paper.Driver == nil || paper.Driver.Name != "Hanna Girma" || orEmpty(paper.Plate) != truck.Plate {
		t.Errorf("the waybill: %+v", paper)
	}

	// Delivered with proof, late, and the receiver reports a problem.
	exec(t, `UPDATE shipments SET estimated_delivery = now() - INTERVAL '2 hours' WHERE id = $1`, id)
	if !office.overview(id).Late {
		t.Error("two hours past its due time and not late")
	}
	lat, lng := 7.0504, 38.4955
	if r := app.pod(service.SyncPOD{ShipmentID: id, RecipientName: "Almaz Desta", RecipientPhone: "0911223344", Photos: []string{signaturePNG}, Notes: "Gate 4", Lat: &lat, Lng: &lng}); !r.OK {
		t.Fatalf("the delivery: %+v", r)
	}
	exec(t, `UPDATE shipments SET customer_confirmed_at = now(), customer_feedback = 'Two bags torn' WHERE id = $1`, id)
	o = office.overview(id)
	if o.Proof == nil || o.Proof.State != "accepted" || o.Proof.ReceivedBy != "Almaz Desta" || o.Proof.Notes != "Gate 4" || o.Proof.LocationVerified == nil || o.Proof.SyncedAt == nil || len(o.Proof.Media) != 2 || len(o.Proof.Actions) != 0 {
		t.Fatalf("the proof: %+v", o.Proof)
	}
	if o.Late || o.OnTime == nil || *o.OnTime || o.Confirmation == nil || orEmpty(o.Confirmation.Problem) != "Two bags torn" || o.Trip.LastSeen != nil || !o.Trip.Stages[4].Done || len(o.Moves) != 0 || slices.Contains(o.Actions, "note") {
		t.Errorf("delivered late: %+v", o)
	}
	for _, m := range o.Proof.Media {
		if res, body := office.fetch(m.Url); res.StatusCode != http.StatusOK || len(body) == 0 || !strings.HasPrefix(res.Header.Get("Content-Type"), "image/") || !strings.Contains(res.Header.Get("Content-Security-Policy"), "sandbox") {
			t.Errorf("the %s: status %d", m.Kind, res.StatusCode)
		}
	}

	var history api.ShipmentTimeline
	office.call(http.StatusOK, "GET", shipmentsPath+"/"+id+"/timeline", nil, &history)
	titles := []string{}
	for _, it := range history.Items {
		titles = append(titles, it.Title)
	}
	if n := len(titles); n != o.EventCount || n < 5 || titles[n-1] != "Shipment booked" || titles[n-2] != "Assigned to Hanna Girma" || history.Items[n-2].Source.Label != "Dashboard" || !slices.Contains(titles, "Proof of delivery recorded") {
		t.Errorf("the history: %v, %d events", titles, o.EventCount)
	}

	// Nobody else's.
	other := e.company("Other Page API")
	for _, path := range []string{"/overview", "/timeline", "/trail", "/positions", "/positions.csv", "/waybill", "/documents", "/charges", strings.TrimPrefix(o.Proof.Media[0].Url, shipmentsPath+"/"+id)} {
		other.refused("another company's "+path, http.StatusNotFound, "not_found", "GET", shipmentsPath+"/"+id+path, nil, nil)
	}
	other.refused("another shipment's picture through one's own", http.StatusNotFound, "not_found", "GET",
		strings.Replace(o.Proof.Media[0].Url, id, func() string { mine, _ := other.book("Adama", "Mojo", ""); return mine }(), 1), nil, nil)
	office.refused("a picture it doesn't have", http.StatusNotFound, "not_found", "GET", strings.TrimSuffix(o.Proof.Media[0].Url, "0")+"9", nil, nil)
	office.refused("no such shipment", http.StatusNotFound, "not_found", "GET", shipmentsPath+"/ET-20260101-AAAAAAAAAA/overview", nil, nil)
}

// TestShipmentMovesAPI (FR-008, FR-030, FR-035): the office moves a load on
// for its driver, cancels and reopens it, and writes to the driver or for
// itself.
func TestShipmentMovesAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Moves API")
	dispatcher := office.dispatcher()
	driver, phone, pin := office.addDriver("Moved Driver")
	id, _ := office.book("Adama", "Mojo", driver)
	path := shipmentsPath + "/" + id
	move := func(body map[string]any) (sh shipments.JSON) {
		t.Helper()
		dispatcher.call(http.StatusOK, "POST", path+"/status", body, &sh)
		return sh
	}

	_, first := dispatcher.api("GET", path+"/overview", nil, nil, nil)
	dispatcher.refused("arrived before it left", http.StatusConflict, "conflict", "POST", path+"/status", nil, map[string]any{"status": "arrived"})
	dispatcher.refused("an unknown status", http.StatusBadRequest, "validation_error", "POST", path+"/status", nil, map[string]any{"status": "lost"})
	if sh := move(map[string]any{"status": "in_transit"}); sh.Status.Code != "in_transit" || sh.PickedUpAt == nil {
		t.Errorf("departed: %+v", sh)
	}
	dispatcher.refused("from the page as it was", http.StatusPreconditionFailed, "version_mismatch", "POST", path+"/status", map[string]string{"If-Match": first.Get("ETag")}, map[string]any{"status": "arrived"})
	if f := dispatcher.refused("delayed without a reason", http.StatusBadRequest, "validation_error", "POST", path+"/status", nil, map[string]any{"status": "delayed"}); f.Error.Fields["reason"] == "" {
		t.Errorf("the reason isn't named: %v", f.Error.Fields)
	}
	if sh := move(map[string]any{"status": "delayed", "reason": "weather", "note": "Rain at Mojo"}); sh.StatusReason == nil || sh.StatusReason.Code != "weather" {
		t.Errorf("delayed: %+v", sh)
	}
	if sh := move(map[string]any{"status": "delayed", "reason": "traffic"}); sh.Status.Code != "delayed" || sh.StatusReason.Code != "traffic" {
		t.Errorf("another reason for the delay: %+v", sh)
	}
	if o := office.overview(id); len(o.Moves) == 0 || o.Moves[0].Label != "Back on the road" {
		t.Errorf("the moves from a delay: %+v", o.Moves)
	}

	// Cancelled on the road, then brought back to its driver.
	dispatcher.call(http.StatusOK, "POST", path+"/cancel", map[string]any{"reason": "returned_to_origin"}, nil)
	if o := office.overview(id); !slices.Contains(o.Actions, "reopen") || slices.Contains(o.Actions, "update") || len(o.CancelReasons) != 0 {
		t.Errorf("what may be done when cancelled: %v", o.Actions)
	}
	var sh shipments.JSON
	dispatcher.call(http.StatusOK, "POST", path+"/reopen", nil, &sh)
	if sh.Status.Code != "assigned" || sh.DriverID == nil || sh.DriverID.String() != driver {
		t.Errorf("reopened: %+v", sh)
	}
	dispatcher.refused("reopened twice", http.StatusConflict, "conflict", "POST", path+"/reopen", nil, nil)

	// The driver never used the app, so a message goes by SMS too.
	note := func(headers map[string]string, body map[string]any) (out api.NoteSent) {
		t.Helper()
		if status, _ := dispatcher.api("POST", path+"/notes", headers, body, &out); status != http.StatusCreated {
			t.Fatalf("a note: status %d", status)
		}
		return out
	}
	key := newKey()
	for range 2 {
		if !note(key, map[string]any{"text": "Call the office first", "to": "driver"}).Texted {
			t.Error("the message didn't go by SMS")
		}
	}
	e.received("sms", phone, "Call the office first")
	e.signIn(phone, pin).sync(service.SyncRequest{})
	if note(nil, map[string]any{"text": "Gate 2, not 1", "to": "driver"}).Texted {
		t.Error("texted a driver whose app has just synced")
	}
	note(nil, map[string]any{"text": "The customer paid", "to": "office"})
	if got := scalar[string](t, `SELECT string_agg(event_type || ':' || note, ', ' ORDER BY created_at) FROM shipment_events WHERE shipment_id = $1 AND event_type IN ('note', 'message')`, id); got != "message:Call the office first, message:Gate 2, not 1, note:The customer paid" {
		t.Errorf("written: %s", got)
	}
	waiting, _ := office.book("Adama", "Mojo", "")
	for field, body := range map[string]map[string]any{"text": {"text": " ", "to": "office"}, "to": {"text": "Hello", "to": "everyone"}} {
		if f := dispatcher.refused("a note without "+field, http.StatusBadRequest, "validation_error", "POST", path+"/notes", nil, body); f.Error.Fields[field] == "" {
			t.Errorf("%s isn't named: %v", field, f.Error.Fields)
		}
	}
	dispatcher.refused("a message to nobody", http.StatusBadRequest, "validation_error", "POST", shipmentsPath+"/"+waiting+"/notes", nil, map[string]any{"text": "Hello", "to": "driver"})

	// Its own driver may keep a load, however many they have.
	exec(t, `UPDATE tenants SET max_active_per_driver = 1 WHERE id = $1`, office.tenant())
	for query, blocked := range map[string]bool{"": true, "?shipment=" + waiting: true, "?shipment=" + id: false} {
		var options api.ShipmentOptions
		dispatcher.call(http.StatusOK, "GET", shipmentsPath+"/options"+query, nil, &options)
		if got := options.Drivers[0].DisabledReason != nil; got != blocked {
			t.Errorf("options%s: blocked %v, want %v", query, got, blocked)
		}
	}
	other := e.company("Other Moves API")
	other.refused("another company's choices", http.StatusNotFound, "not_found", "GET", shipmentsPath+"/options?shipment="+id, nil, nil)
	for _, act := range []string{"/status", "/reopen", "/notes"} {
		other.refused("another company's "+act, http.StatusNotFound, "not_found", "POST", path+act, nil, map[string]any{"status": "in_transit", "text": "Hello", "to": "office"})
	}

	// Read-only, work under way goes on and new work doesn't start.
	exec(t, `UPDATE tenants SET trial_ends_at = now() - INTERVAL '1 day' WHERE id = $1`, office.tenant())
	if o := office.overview(waiting); slices.Contains(o.Actions, "assign") || slices.Contains(o.Actions, "add_charge") || !slices.Contains(o.Actions, "cancel") {
		t.Errorf("a waiting load, read-only: %v", o.Actions)
	}
	if o := office.overview(id); !slices.Contains(o.Actions, "assign") || len(o.Moves) == 0 {
		t.Errorf("a load under way, read-only: %v", o.Actions)
	}
}

// TestHeldDeliveryAPI (FR-040): a delivery recorded after the load changed
// hands is shown for review, and accepted or dismissed.
func TestHeldDeliveryAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Held API")
	other := e.company("Other Held API")
	first, phone, pin := office.addDriver("First Driver")
	second, _, _ := office.addDriver("Second Driver")
	app := e.signIn(phone, pin)
	held := func() (id string, o api.ShipmentOverview) {
		t.Helper()
		id, _ = office.book("Addis Ababa", "Adama", first)
		app.status(clientID(), id, "in_transit")
		office.call(http.StatusOK, "POST", shipmentsPath+"/"+id+"/assign", map[string]any{"driver_id": second}, nil)
		if r := app.pod(service.SyncPOD{ShipmentID: id, RecipientName: "Almaz Desta"}); r.Code != "held_for_review" {
			t.Fatalf("the delivery wasn't held: %+v", r)
		}
		o = office.overview(id)
		if o.Proof != nil || len(o.ToReview) != 1 || o.ToReview[0].State != "held" || o.ToReview[0].HeldReason == nil || o.ToReview[0].HeldReason.Code != "reassigned" ||
			orEmpty(o.ToReview[0].Driver) != "First Driver" || !slices.Equal(o.ToReview[0].Actions, []string{"accept", "dismiss"}) || len(o.ToReview[0].Media) != 1 {
			t.Fatalf("for review: %+v", o.ToReview)
		}
		return id, o
	}

	id, o := held()
	pods := shipmentsPath + "/" + id + "/pods/" + o.ToReview[0].Id.String()
	if res, _ := office.fetch(o.ToReview[0].Media[0].Url); res.StatusCode != http.StatusOK {
		t.Errorf("the held signature: status %d", res.StatusCode)
	}
	other.refused("accepting another company's", http.StatusNotFound, "not_found", "POST", pods+"/accept", nil, nil)
	other.refused("another company's held signature", http.StatusNotFound, "not_found", "GET", o.ToReview[0].Media[0].Url, nil, nil)
	var sh shipments.JSON
	office.call(http.StatusOK, "POST", pods+"/accept", nil, &sh)
	if sh.Status.Code != "delivered" || sh.DriverID == nil || sh.DriverID.String() != first {
		t.Errorf("accepted: %+v", sh)
	}
	office.refused("accepting it twice", http.StatusConflict, "conflict", "POST", pods+"/accept", nil, nil)

	id, o = held()
	pods = shipmentsPath + "/" + id + "/pods/" + o.ToReview[0].Id.String()
	office.call(http.StatusOK, "POST", pods+"/dismiss", nil, nil)
	if o = office.overview(id); o.Shipment.Status.Code != "in_transit" || len(o.ToReview) != 1 || o.ToReview[0].State != "dismissed" || orEmpty(o.ToReview[0].ReviewedBy) == "" || len(o.ToReview[0].Actions) != 0 {
		t.Errorf("dismissed: %+v", o.ToReview)
	}
	office.refused("a delivery that isn't one", http.StatusNotFound, "not_found", "POST", shipmentsPath+"/"+id+"/pods/1/dismiss", nil, nil)
}

// TestShipmentFilesAPI (FR-010): the documents and charges of a shipment.
func TestShipmentFilesAPI(t *testing.T) {
	e := newEnv(t)
	office, other := e.company("Files API"), e.company("Other Files API")
	id, _ := office.book("Addis Ababa", "Adama", "")
	documents, charges := shipmentsPath+"/"+id+"/documents", shipmentsPath+"/"+id+"/charges"
	before := len(storedFiles(t, e.files))

	key := newKey()
	var doc, again api.ShipmentDocument
	upload := documents + "?kind=customs&name=" + url.QueryEscape("Customs declaration.pdf")
	if status, _ := office.api("POST", upload, key, pdf, &doc); status != http.StatusCreated || doc.Name != "Customs declaration.pdf" || doc.Kind.Label != "Customs papers" || doc.ContentType != "application/pdf" || doc.SizeBytes != len(pdf) || doc.AddedBy != "Owner of Files API" {
		t.Fatalf("a document: status %d %+v", status, doc)
	}
	if office.api("POST", upload, key, pdf, &again); again.Id != doc.Id {
		t.Errorf("sent again: %+v", again)
	}
	var list api.ShipmentDocuments
	office.call(http.StatusOK, "GET", documents, nil, &list)
	if len(list.Documents) != 1 || len(list.Kinds) != 6 || list.MaxBytes != 10<<20 || list.Most != 30 || len(storedFiles(t, e.files)) != before+1 {
		t.Errorf("the documents: %+v", list)
	}
	for query, how := range map[string]string{"": "inline", "?download=true": "attachment"} {
		if res, body := office.fetch(doc.Url + query); res.StatusCode != http.StatusOK || !bytes.Equal(body, pdf) || !strings.HasPrefix(res.Header.Get("Content-Disposition"), how) || res.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("the file%s: status %d %v", query, res.StatusCode, res.Header)
		}
	}
	for field, sent := range map[string]struct {
		query string
		body  []byte
	}{"file": {"?kind=other", []byte("just some words")}, "kind": {"?kind=secret", pdf}} {
		if f := office.refused("a bad "+field, http.StatusBadRequest, "validation_error", "POST", documents+sent.query, nil, sent.body); f.Error.Fields[field] == "" {
			t.Errorf("%s isn't named: %v", field, f.Error.Fields)
		}
	}
	huge := append(slices.Clone(pdf), make([]byte, 10<<20)...)
	office.refused("a huge file", http.StatusRequestEntityTooLarge, "too_large", "POST", documents+"?kind=other", nil, huge)
	office.refused("a huge file with a key", http.StatusRequestEntityTooLarge, "too_large", "POST", documents+"?kind=other", newKey(), huge)
	other.refused("another company's document", http.StatusNotFound, "not_found", "GET", doc.Url, nil, nil)
	other.refused("adding to another company's shipment", http.StatusNotFound, "not_found", "POST", documents+"?kind=other", nil, pdf)
	other.refused("removing another company's document", http.StatusNotFound, "not_found", "DELETE", doc.Url, nil, nil)

	var sum api.ShipmentCharges
	key = newKey()
	for range 2 {
		if status, _ := office.api("POST", charges, key, map[string]any{"description": " Freight ", "amount_santim": 900000}, &sum); status != http.StatusCreated {
			t.Fatalf("a charge: status %d", status)
		}
	}
	office.call(http.StatusCreated, "POST", charges, map[string]any{"description": "Discount", "amount_santim": -50050}, &sum)
	if len(sum.Charges) != 2 || sum.Charges[0].Description != "Freight" || sum.TotalSantim != 849950 {
		t.Errorf("the charges: %+v", sum)
	}
	if f := office.refused("a charge of nothing", http.StatusBadRequest, "validation_error", "POST", charges, nil, map[string]any{"description": "Loading", "amount_santim": 0}); f.Error.Fields["amount_santim"] == "" {
		t.Errorf("the amount isn't named: %v", f.Error.Fields)
	}
	for what, description := range map[string]string{"a charge for nothing": " ", "a charge for too much": strings.Repeat("x", 121)} {
		office.invalid(what, "description", "POST", charges, fields{"description": description, "amount_santim": 100})
	}
	if o := office.overview(id); o.DocumentCount != 1 || o.ChargesSantim == nil || *o.ChargesSantim != 849950 {
		t.Errorf("the tabs: %d documents, %v charged", o.DocumentCount, o.ChargesSantim)
	}
	freight := charges + "/" + sum.Charges[0].Id.String()
	other.refused("removing another company's charge", http.StatusNotFound, "not_found", "DELETE", freight, nil, nil)
	office.call(http.StatusOK, "DELETE", freight, nil, nil)
	office.refused("removed already", http.StatusNotFound, "not_found", "DELETE", freight, nil, nil)
	office.call(http.StatusOK, "DELETE", doc.Url, nil, nil)
	office.refused("a document removed", http.StatusNotFound, "not_found", "GET", doc.Url, nil, nil)
	if n := len(storedFiles(t, e.files)); n != before {
		t.Errorf("%d files stored after removing, want %d", n, before)
	}

	// Read-only, and after the keeping period.
	exec(t, `UPDATE tenants SET trial_ends_at = now() - INTERVAL '1 day' WHERE id = $1`, office.tenant())
	office.refused("a charge, read-only", http.StatusPaymentRequired, "plan_limit", "POST", charges, nil, map[string]any{"description": "Loading", "amount_santim": 100})
	exec(t, `UPDATE tenants SET trial_ends_at = now() + INTERVAL '9 days' WHERE id = $1`, office.tenant())
	exec(t, `UPDATE shipments SET status = 'cancelled', anonymised_at = now() WHERE id = $1`, id)
	if o := office.overview(id); o.DetailsRemovedAt == nil || slices.Contains(o.Actions, "reopen") || slices.Contains(o.Actions, "add_document") || !slices.Contains(o.Actions, "add_charge") {
		t.Errorf("after the keeping period: %v", o.Actions)
	}
	office.refused("a document after the keeping period", http.StatusBadRequest, "validation_error", "POST", documents+"?kind=other", nil, pdf)
}
