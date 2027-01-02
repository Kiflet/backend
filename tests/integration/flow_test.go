//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/geo"
)

// TestDeliveryLifecycle (FR-006, FR-007, FR-008, FR-018, FR-020, FR-036,
// FR-038) follows one load from booking to the customer's confirmation,
// through every interface that touches it.
func TestDeliveryLifecycle(t *testing.T) {
	e := newEnv(t)
	office := e.company("Lifecycle Freight")
	driverID, phone, pin := office.addDriver("Abebe Kebede")
	shipmentID, tracking := office.book("Addis Ababa", "Adama", driverID)

	if got := scalar[string](t, `SELECT status FROM shipments WHERE id = $1`, shipmentID); got != "assigned" {
		t.Fatalf("booked with a driver: status %q, want assigned", got)
	}

	d := e.signIn(phone, pin)
	resp, code := d.sync(api.SyncRequest{})
	if code != http.StatusOK || len(resp.Shipments) != 1 || resp.Shipments[0].Id != shipmentID {
		t.Fatalf("first sync: status %d, shipments %+v", code, resp.Shipments)
	}

	for _, st := range []string{"in_transit", "arrived"} {
		if r := d.status(clientID(), shipmentID, st); !r.Ok {
			t.Fatalf("%s rejected: %+v", st, r)
		}
	}

	dest, _ := geo.Lookup("Adama")
	lat, lng := dest.Lat+0.001, dest.Lng
	resp, code = d.sync(api.SyncRequest{Pods: []api.SyncPOD{{
		ClientId: clientID(), ShipmentId: shipmentID, RecipientName: "Meseret Tadesse",
		Signature: signaturePNG, Lat: &lat, Lng: &lng, RecordedAt: time.Now(),
	}}})
	if code != http.StatusOK || len(resp.Results) != 1 || !resp.Results[0].Ok {
		t.Fatalf("proof of delivery: status %d, results %+v", code, resp.Results)
	}
	if got := scalar[string](t, `SELECT status FROM shipments WHERE id = $1`, shipmentID); got != "delivered" {
		t.Fatalf("after proof of delivery: status %q", got)
	}
	if !scalar[bool](t, `SELECT location_verified FROM proof_of_deliveries WHERE shipment_id = $1`, shipmentID) {
		t.Error("a delivery 100 m from the destination should be location-verified")
	}

	// The office sees the proof, including the signature image.
	proof := office.overview(shipmentID).Proof
	if proof == nil || proof.ReceivedBy != "Meseret Tadesse" || len(proof.Media) != 1 {
		t.Fatalf("the proof the office sees: %+v", proof)
	}
	if res, image := office.fetch(proof.Media[0].Url); res.StatusCode != http.StatusOK || !bytes.HasPrefix(image, []byte("\x89PNG")) {
		t.Errorf("signature image: status %d", res.StatusCode)
	}

	// Tracking shows the outcome to anyone with the number.
	visitor := e.browser()
	if got := read[api.TrackedShipment](visitor, "/api/v1/track/"+tracking); got.Status.Code != "delivered" {
		t.Errorf("tracked: %+v", got.Status)
	}

	// The customer's delivery text carries a confirmation link.
	body := scalar[string](t, `SELECT body FROM sms_messages WHERE shipment_id = $1 AND body LIKE '%/c/%' ORDER BY created_at DESC LIMIT 1`, shipmentID)
	visitor.call(http.StatusOK, "GET", confirmPath(t, body), nil, nil)
	visitor.call(http.StatusOK, "POST", confirmPath(t, body), fields{"answer": "received"}, nil)
	if !scalar[bool](t, `SELECT customer_confirmed_at IS NOT NULL FROM shipments WHERE id = $1`, shipmentID) {
		t.Error("customer confirmation was not recorded")
	}
}

// TestCompaniesAreIsolated (FR-005): nothing of one company is reachable
// from another.
func TestCompaniesAreIsolated(t *testing.T) {
	e := newEnv(t)
	a := e.company("Alpha Transport")
	driverA, _, _ := a.addDriver("Hana Girma")
	shipmentA, _ := a.book("Addis Ababa", "Mekelle", driverA)

	b := e.company("Beta Transport")
	_, phoneB, pinB := b.addDriver("Yonas Tadesse")

	load := shipmentsPath + "/" + shipmentA
	for _, path := range []string{load, load + "/overview", "/api/v1/drivers/" + driverA} {
		b.refused("another company reading "+path, http.StatusNotFound, "not_found", "GET", path, nil, nil)
	}
	b.refused("another company cancelling", http.StatusNotFound, "not_found", "POST", load+"/cancel", nil, fields{"reason": "other"})
	b.refused("another company editing", http.StatusNotFound, "not_found", "PATCH", load, nil, fields{"instructions": "Ours now"})

	dB := e.signIn(phoneB, pinB)
	if r := dB.status(clientID(), shipmentA, "in_transit"); r.Ok {
		t.Errorf("another company's driver moved the shipment: %+v", r)
	}
	resp, _ := dB.sync(api.SyncRequest{})
	if len(resp.Shipments) != 0 {
		t.Errorf("driver of another company sees %d shipments", len(resp.Shipments))
	}
	if got := scalar[string](t, `SELECT status FROM shipments WHERE id = $1`, shipmentA); got != "assigned" {
		t.Errorf("shipment changed to %q by another company", got)
	}
}

// TestDeactivatedDriverIsSignedOut (FR-003, FR-031): switching a driver off
// ends their sessions at once, not when the token expires.
func TestDeactivatedDriverIsSignedOut(t *testing.T) {
	e := newEnv(t)
	office := e.company("Offboarding Cargo")
	driverID, phone, pin := office.addDriver("Samuel Getachew")
	d := e.signIn(phone, pin)
	if _, code := d.sync(api.SyncRequest{}); code != http.StatusOK {
		t.Fatalf("sync before: %d", code)
	}
	office.call(http.StatusOK, "POST", "/api/v1/drivers/"+driverID+"/active", fields{"active": false}, nil)
	if _, code := d.sync(api.SyncRequest{}); code != http.StatusUnauthorized {
		t.Errorf("sync after deactivation: status %d, want 401", code)
	}
	if code := e.api("POST", "/api/v1/driver/login", "", map[string]string{"phone": phone, "pin": "4826", "device_id": "x"}, nil); code == http.StatusOK {
		t.Error("a deactivated driver could sign in")
	}
}

// TestDriverSMSCommands (FR-024): a driver without a smartphone reports by
// text.
func TestDriverSMSCommands(t *testing.T) {
	e := newEnv(t)
	office := e.company("Feature Phone Freight")
	driverID, phone, _ := office.addDriver("Kebede Alemu")
	shipmentID, tracking := office.book("Addis Ababa", "Jimma", driverID)
	ref := tracking[len(tracking)-4:]

	webhook := func(from, body string) {
		t.Helper()
		form := url.Values{"from": {from}, "body": {body}}
		res, err := http.PostForm(e.srv.URL+"/api/callbacks/sms/inbound", form)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("webhook %q: status %d", body, res.StatusCode)
		}
	}
	webhook(phone, "ET "+ref+" 1")
	if got := scalar[string](t, `SELECT status FROM shipments WHERE id = $1`, shipmentID); got != "in_transit" {
		t.Fatalf("after 'ET %s 1': status %q", ref, got)
	}
	webhook(phone, "et "+strings.ToLower(ref)+" 2 bridge closed at Gibe")
	if got := scalar[string](t, `SELECT status FROM shipments WHERE id = $1`, shipmentID); got != "delayed" {
		t.Errorf("after lower-case delay command: status %q", got)
	}
	if o := office.overview(tracking); orEmpty(o.StatusNote) != "bridge closed at Gibe" || o.StatusSince == nil {
		t.Errorf("the load's page says %q, since %v", orEmpty(o.StatusNote), o.StatusSince)
	}
	if n := scalar[int64](t, `SELECT count(*) FROM sms_messages WHERE phone = $1 AND direction = 'outbound' AND body LIKE '%recorded%'`, phone); n != 2 {
		t.Errorf("%d confirmations texted back, want 2", n)
	}

	// A stranger's text changes nothing.
	webhook(phoneNumber(), "ET "+ref+" 3")
	if got := scalar[string](t, `SELECT status FROM shipments WHERE id = $1`, shipmentID); got != "delayed" {
		t.Errorf("unknown sender changed the status to %q", got)
	}

	// The provider's delivery report marks a reply delivered.
	var sent string
	for deadline := time.Now().Add(5 * time.Second); sent == "" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		sent = scalar[string](t, `SELECT COALESCE(MIN(provider_message_id), '') FROM sms_messages WHERE phone = $1 AND direction = 'outbound' AND status = 'sent'`, phone)
	}
	if sent == "" {
		t.Fatal("no reply was sent with the provider's message id")
	}
	report := func(id, status string) bool {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"message_id": id, "status": status, "done_at": time.Now().Format(time.RFC3339)})
		res, err := http.Post(e.srv.URL+"/api/callbacks/sms/status", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out struct{ Updated bool }
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil || res.StatusCode != http.StatusOK {
			t.Fatalf("delivery report %s %s: status %d, %v", id, status, res.StatusCode, err)
		}
		return out.Updated
	}
	if !report(sent, "DELIVRD") {
		t.Error("the delivery report changed nothing")
	}
	if got := scalar[string](t, `SELECT COALESCE(delivery, '') FROM sms_messages WHERE provider_message_id = $1`, sent); got != "delivered" {
		t.Errorf("after the delivery report the text is %q", got)
	}
	// Delivered is final, and a report on a text the platform didn't send
	// is answered all the same.
	if report(sent, "failed") || report("NO-SUCH-TEXT", "delivered") {
		t.Error("a late failure, or a report on an unknown text, changed a text")
	}
	log := read[api.SmsLog](office, "/api/v1/sms")
	if !slices.ContainsFunc(log.Messages, func(m api.SmsMessage) bool { return m.DeliveredAt != nil && m.Status.Label == "Delivered" }) {
		t.Errorf("the SMS log doesn't show the text delivered: %+v", log.Messages)
	}
}

// TestStaffRoles (FR-004): a dispatcher runs shipments but not the company.
func TestStaffRoles(t *testing.T) {
	e := newEnv(t)
	admin := e.company("Role Check Logistics")
	email, _, given := admin.addStaff("Dawit Bekele", "dispatcher")
	// The new member is told how to sign in, and asked to confirm the address.
	if body := e.received("email", email, "/verify-email/").Body; !strings.Contains(body, "Owner of Role Check Logistics added you") {
		t.Errorf("the invitation email doesn't say who added them:\n%s", body)
	}

	disp := e.signInAs(email, given)
	disp.refused("before choosing a password", http.StatusForbidden, "password_change_required", "GET", shipmentsPath+"/board", nil, nil)
	disp.call(http.StatusOK, "POST", "/api/v1/me/password", fields{"current_password": given, "new_password": "dispatch-pass-9"}, nil)
	for path, want := range map[string]int{
		shipmentsPath + "/board": http.StatusOK, shipmentsPath + "/options": http.StatusOK,
		"/api/v1/team": http.StatusForbidden, "/api/v1/settings": http.StatusForbidden, "/api/v1/audit": http.StatusForbidden,
		"/api/v1/platform/companies": http.StatusForbidden,
	} {
		disp.call(want, "GET", path, nil, nil)
	}
}
