//go:build integration

package integration

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/api"
)

// What the people of a company do, for a test that is about something else.

// ownersPassword is what the administrator of every test company signs in
// with.
const ownersPassword = "correct-horse-1"

// company signs up a new company, confirming the phone with the code texted
// to it, and returns its administrator's session.
func (e *env) company(name string) *browser {
	e.t.Helper()
	b := e.browser()
	b.email = strings.ToLower(strings.ReplaceAll(name, " ", "")) + fmt.Sprintf("%d@example.et", rand.IntN(1e9))
	b.phone = phoneNumber()
	b.call(http.StatusCreated, "POST", "/api/v1/signup", fields{
		"company": name, "city": "Addis Ababa", "full_name": "Owner of " + name,
		"email": b.email, "phone": b.phone, "password": ownersPassword,
	}, nil)
	b.callFrom("/signup", http.StatusCreated, "POST", "/api/v1/signup/verify", fields{"code": e.code(b.phone)}, nil)
	return b
}

// operator signs in someone who runs the service.
func (e *env) operator() *browser {
	e.t.Helper()
	b := e.company("Platform Operations")
	exec(e.t, `UPDATE users SET role = 'platform_admin' WHERE email = $1`, b.email)
	return b
}

// tenant is the id of the company the browser's admin works for.
func (b *browser) tenant() string {
	b.e.t.Helper()
	return scalar[string](b.e.t, `SELECT tenant_id::text FROM users WHERE email = $1`, b.email)
}

// endTrial ends the company's trial, which makes it read-only.
func (b *browser) endTrial() {
	b.e.t.Helper()
	exec(b.e.t, `UPDATE tenants SET trial_ends_at = NOW() - INTERVAL '1 minute' WHERE id = $1`, b.tenant())
}

// signInAs is a new browser, signed in with this email or phone.
func (e *env) signInAs(identifier, password string) *browser {
	e.t.Helper()
	b := e.browser()
	b.call(http.StatusCreated, "POST", "/api/v1/session", fields{"identifier": identifier, "password": password}, nil)
	return b
}

// addStaff adds someone to the team and returns their email address, their
// ID and the password they were given.
func (b *browser) addStaff(name, role string) (email, id, password string) {
	b.e.t.Helper()
	email = role + phoneNumber() + "@example.et"
	var added api.PersonAdded
	b.call(http.StatusCreated, "POST", "/api/v1/team", fields{"full_name": name, "email": email, "phone": phoneNumber(), "role": role}, &added)
	return email, added.Id.String(), orEmpty(added.Credential.Value)
}

// dispatcher adds a dispatcher to the company and signs them in, with a
// password of their own.
func (b *browser) dispatcher() *browser {
	b.e.t.Helper()
	email, _, given := b.addStaff("Dawit Bekele", "dispatcher")
	d := b.e.signInAs(email, given)
	d.email = email
	d.call(http.StatusOK, "POST", "/api/v1/me/password", fields{"current_password": given, "new_password": "dispatch-pass-9"}, nil)
	return d
}

var verifyLinkRe = regexp.MustCompile(`/verify-email/([A-Za-z0-9_-]+)`)

// confirmEmail opens the link emailed to the admin at sign-up, whichever
// emails the test has read since.
func (b *browser) confirmEmail() {
	b.e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		for _, it := range b.e.inbox.Items() {
			if m := verifyLinkRe.FindStringSubmatch(it.Body); it.Kind == "email" && it.To == b.email && m != nil {
				b.call(http.StatusOK, "POST", "/api/v1/email/verify/"+m[1], nil, nil)
				return
			}
		}
		if time.Now().After(deadline) {
			b.e.t.Fatalf("no confirmation link emailed to %s", b.email)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// audited checks that the company's audit log says each of these.
func (b *browser) audited(said ...string) {
	b.e.t.Helper()
	var actions []string
	for _, entry := range read[api.AuditPage](b, "/api/v1/audit").Entries {
		actions = append(actions, entry.Action.Label)
	}
	for _, want := range said {
		if !slices.Contains(actions, want) {
			b.e.t.Errorf("the audit log doesn't say %q: %q", want, actions)
		}
	}
}

// makeAPIKey makes a key for a company's own system and returns it.
func (b *browser) makeAPIKey(name string) string {
	b.e.t.Helper()
	var made api.ApiKeyMade
	b.call(http.StatusCreated, "POST", "/api/v1/api-keys", fields{"name": name}, &made)
	return orEmpty(made.Secret)
}

// addDriver creates a driver and returns their id, phone and first PIN.
func (b *browser) addDriver(name string) (id, phone, pin string) {
	b.e.t.Helper()
	phone = phoneNumber()
	var added api.PersonAdded
	b.call(http.StatusCreated, "POST", "/api/v1/drivers", fields{"full_name": name, "phone": phone}, &added)
	return added.Id.String(), phone, orEmpty(added.Credential.Value)
}

// ---------------------------------------------------------------------------
// Shipments
// ---------------------------------------------------------------------------

const shipmentsPath = "/api/v1/shipments"

// booking is a load of cement to Adama, for a new customer.
func booking() fields {
	return fields{
		"origin":      fields{"city": "Addis Ababa", "address": "Kality, gate 3"},
		"destination": fields{"city": "Adama", "address": "Industrial zone"},
		"customer":    fields{"name": "Abyssinia Traders", "phone": phoneNumber()},
		"cargo":       fields{"description": "Cement, 200 bags", "weight_kg": 10000},
	}
}

// book books a load and returns its id and tracking number.
func (b *browser) book(from, to, driverID string) (id, tracking string) {
	b.e.t.Helper()
	return b.bookFor(from, to, driverID, phoneNumber())
}

// bookFor books a load for the customer with this phone number.
func (b *browser) bookFor(from, to, driverID, customerPhone string) (id, tracking string) {
	b.e.t.Helper()
	load := booking()
	load["origin"], load["destination"] = fields{"city": from, "address": "Main depot"}, fields{"city": to, "address": "Customer warehouse"}
	load["customer"] = fields{"name": "Abyssinia Traders", "phone": customerPhone}
	if driverID != "" {
		load["driver_id"] = driverID
	}
	return b.bookLoad(load)
}

// bookLoad books what load says.
func (b *browser) bookLoad(load fields) (id, tracking string) {
	b.e.t.Helper()
	var sh shipments.JSON
	b.call(http.StatusCreated, "POST", shipmentsPath, load, &sh)
	return sh.ID.String(), sh.TrackingNumber
}

// edit changes a load as the booking form does.
func (b *browser) edit(ref string, change fields) {
	b.e.t.Helper()
	b.call(http.StatusOK, "PATCH", shipmentsPath+"/"+ref, change, nil)
}

// assign gives a load to a driver.
func (b *browser) assign(ref, driverID string) {
	b.e.t.Helper()
	b.call(http.StatusOK, "POST", shipmentsPath+"/"+ref+"/assign", fields{"driver_id": driverID}, nil)
}

// unassign takes a load that hasn't left back from its driver.
func (b *browser) unassign(ref string) {
	b.e.t.Helper()
	b.call(http.StatusOK, "POST", shipmentsPath+"/"+ref+"/assign", fields{"driver_id": nil}, nil)
}

// move records a status change for the driver.
func (b *browser) move(ref, status string) {
	b.e.t.Helper()
	b.call(http.StatusOK, "POST", shipmentsPath+"/"+ref+"/status", fields{"status": status}, nil)
}

// tell writes to the driver who has the load.
func (b *browser) tell(ref, text string) {
	b.e.t.Helper()
	b.call(http.StatusCreated, "POST", shipmentsPath+"/"+ref+"/notes", fields{"text": text, "to": "driver"}, nil)
}

// tellEveryone writes to every driver on the road.
func (b *browser) tellEveryone(text string) {
	b.e.t.Helper()
	b.call(http.StatusCreated, "POST", "/api/v1/broadcasts", fields{"body": text}, nil)
}

// cancel calls a load off.
func (b *browser) cancel(ref, reason string) {
	b.e.t.Helper()
	b.call(http.StatusOK, "POST", shipmentsPath+"/"+ref+"/cancel", fields{"reason": reason}, nil)
}

// overview is what a load's page shows.
func (b *browser) overview(ref string) (out api.ShipmentOverview) {
	b.e.t.Helper()
	b.call(http.StatusOK, "GET", shipmentsPath+"/"+ref+"/overview", nil, &out)
	return out
}

// timeline is what happened to a load, newest first.
func (b *browser) timeline(ref string) []api.TimelineItem {
	b.e.t.Helper()
	return read[api.ShipmentTimeline](b, shipmentsPath+"/"+ref+"/timeline").Items
}

// proofPicture is what the office is shown for a picture of the load's proof.
func (b *browser) proofPicture(ref string, n int) []byte {
	b.e.t.Helper()
	proof := b.overview(ref).Proof
	if proof == nil || len(proof.Media) <= n {
		b.e.t.Fatalf("%s has no proof with %d pictures: %+v", ref, n+1, proof)
	}
	res, picture := b.fetch(proof.Media[n].Url)
	if res.StatusCode != http.StatusOK {
		b.e.t.Fatalf("picture %d of %s: status %d", n, ref, res.StatusCode)
	}
	return picture
}

// board is the shipments page, filtered by query.
func (b *browser) board(query string) api.ShipmentBoard {
	b.e.t.Helper()
	return read[api.ShipmentBoard](b, shipmentsPath+"/board?"+query)
}

// lists says whether the shipments page, filtered by query, has the load.
func (b *browser) lists(query, id string) bool {
	b.e.t.Helper()
	for _, sh := range b.board(query).Shipments {
		if sh.Id.String() == id {
			return true
		}
	}
	return false
}
