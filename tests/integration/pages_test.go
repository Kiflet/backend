//go:build integration

package integration

import (
	"net/http"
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
