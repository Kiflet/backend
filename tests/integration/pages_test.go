//go:build integration

package integration

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/service"
)

// TestPagesOpen (operations): every Go page opens with real data behind it.
// The flows are tested through the API; this holds the pages together until
// they are deleted, and goes with them (docs/rewrite.md, step 4).
func TestPagesOpen(t *testing.T) {
	e := newEnv(t)
	office, operator := e.company("Old Pages Freight"), e.operator()
	office.confirmEmail()
	driverID, phone, pin := office.addDriver("Hana Girma")
	var truck api.VehicleDetail
	office.call(http.StatusCreated, "POST", "/api/v1/vehicles", fields{"plate": "3-A 12345", "type": "trailer", "inspection_due_on": inDays(5)}, &truck)
	var ticket api.Ticket
	office.call(http.StatusCreated, "POST", "/api/v1/tickets", fields{"subject": "Changing a plate", "body": "How?"}, &ticket)
	_, staffID, _ := office.addStaff("Dawit Bekele", "dispatcher")
	webhook := office.addWebhook("https://example.com/hooks", service.WebhookDelivered)
	var bill api.BillingChange
	office.call(http.StatusOK, "POST", "/api/v1/billing/plan", fields{"plan": "starter", "cycle": "monthly"}, &bill)
	invoice := bill.Invoice.Id.String()

	waiting, _ := office.book("Addis Ababa", "Hawassa", "")
	load, tracking := office.book("Addis Ababa", "Adama", driverID)
	d := e.signIn(phone, pin)
	d.status(clientID(), load, "in_transit")
	if r := d.pod(service.SyncPOD{ShipmentID: load, RecipientName: "Almaz Desta"}); !r.OK {
		t.Fatalf("the delivery: %+v", r)
	}
	document := office.uploadDocument(load, "waybill.pdf", "other", pdf).Id.String()

	for who, pages := range map[*browser][]string{
		e.browser(): {"/", "/login", "/signup", "/forgot", "/reset/phone", "/track", "/track/phone", "/track/" + tracking},
		office: {
			"/app", "/app?board=waiting", "/app/account", "/app/api/map", "/app/api/badge",
			"/app/shipments", "/app/shipments?tab=pending&q=adama", "/app/shipments?format=csv", "/app/shipments/new", "/app/shipments/import",
			"/app/shipments/" + load, "/app/shipments/" + load + "?tab=activity", "/app/shipments/" + load + "?tab=documents", "/app/shipments/" + load + "?tab=charges",
			"/app/shipments/" + load + "/waybill", "/app/shipments/" + load + "/locations.csv", "/app/shipments/" + load + "/trail", "/app/shipments/" + load + "/media/0",
			"/app/shipments/" + load + "/documents/" + document, "/app/shipments/" + waiting + "/edit",
			"/app/drivers", "/app/drivers/new", "/app/drivers/message", "/app/drivers/" + driverID, "/app/drivers/" + driverID + "/edit",
			"/app/vehicles", "/app/vehicles/new", "/app/vehicles/" + truck.Id.String(), "/app/vehicles/" + truck.Id.String() + "/edit",
			"/app/alerts", "/app/alerts?tab=all", "/app/alerts/recipients", "/app/reports", "/app/reports?format=csv&section=routes",
			"/app/help", "/app/help/new", "/app/help/" + ticket.Id.String(), "/app/team", "/app/team/new", "/app/team/" + staffID + "/edit",
			"/app/settings", "/app/settings/api", "/app/settings/sms", "/app/settings/webhooks", "/app/settings/webhooks/" + strings.TrimPrefix(webhook, webhooksPath+"/"),
			"/app/audit", "/app/billing", "/app/billing/invoices/" + invoice,
		},
		operator: {
			"/app/platform", "/app/platform/billing", "/app/platform/invoices/" + invoice, "/app/platform/tenants/" + office.tenant(),
			"/app/platform/support", "/app/platform/support/" + ticket.Id.String(), "/app/platform/audit", "/app/platform/health",
		},
	} {
		for _, path := range pages {
			if res, body := who.fetch(path); res.StatusCode != http.StatusOK || len(body) == 0 {
				t.Errorf("GET %s: status %d, %d bytes", path, res.StatusCode, len(body))
			}
		}
	}
}

// TestPublicPagesWork (operations): someone can still sign up, sign in,
// choose another password, follow a load and confirm a delivery on the Go
// pages. It goes with them, like TestPagesOpen.
func TestPublicPagesWork(t *testing.T) {
	e := newEnv(t)
	send := func(b *browser, path, next string, form url.Values) {
		t.Helper()
		if p := b.submit(path, form); p.Status != http.StatusSeeOther || p.Location != next {
			t.Fatalf("POST %s: status %d to %q, want %q\n%s", path, p.Status, p.Location, next, p.Body)
		}
	}
	open := func(b *browser, path, says string) {
		t.Helper()
		if p := b.visit(path); p.Status != http.StatusOK || !strings.Contains(p.Body, says) {
			t.Errorf("GET %s: status %d, without %q", path, p.Status, says)
		}
	}

	b := e.browser()
	b.phone, b.email = phoneNumber(), fmt.Sprintf("pages%d@example.et", rand.IntN(1e9))
	send(b, "/signup", "/signup/verify", url.Values{
		"company": {"Paper Pages"}, "city": {"Gondar"}, "name": {"Tigist Alemu"}, "email": {b.email}, "phone": {b.phone}, "password": {ownersPassword},
	})
	open(b, "/signup/verify", b.phone)
	send(b, "/signup/verify", "/app", url.Values{"code": {e.code(b.phone)}})
	if p := b.visit(verifyLinkRe.FindString(e.received("email", b.email, "/verify-email/").Body)); p.Location != "/app/account" {
		t.Errorf("the link that confirms an address: status %d to %q", p.Status, p.Location)
	}
	send(b, "/logout", "/login", nil)
	send(b, "/login", "/app", url.Values{"identifier": {b.phone}, "password": {ownersPassword}})
	if p := b.submit("/forgot", url.Values{"identifier": {b.email}}); p.Status != http.StatusOK {
		t.Errorf("asking for another password: status %d", p.Status)
	}
	link := resetLinkRe.FindString(e.received("email", b.email, "/reset/").Body)
	open(b, link, "Tigist Alemu")
	send(b, link, "/app", url.Values{"new_password": {"new-horse-22"}, "confirm_password": {"new-horse-22"}})

	driverID, phone, pin := b.addDriver("Hana Girma")
	customer := phoneNumber()
	load, tracking := b.bookFor("Addis Ababa", "Adama", driverID, customer)
	visitor := e.browser()
	if p := visitor.submit("/track/phone", url.Values{"phone": {customer}}); p.Status != http.StatusOK {
		t.Errorf("asking for a phone's loads: status %d", p.Status)
	}
	send(visitor, "/track/phone/verify", "/track/mine", url.Values{"phone": {customer}, "code": {e.code(customer)}})
	open(visitor, "/track/mine", tracking)
	d := e.signIn(phone, pin)
	d.status(clientID(), load, "in_transit")
	d.pod(service.SyncPOD{ShipmentID: load, RecipientName: "Almaz Desta"})
	received := strings.TrimPrefix(confirmPath(t, e.received("sms", customer, "/c/").Body), "/api/v1/confirm")
	open(visitor, "/c"+received, tracking)
	open(visitor, "/c"+received+"/media/0", "PNG")
	send(visitor, "/c"+received, "/c"+received, url.Values{"answer": {"ok"}})
}
