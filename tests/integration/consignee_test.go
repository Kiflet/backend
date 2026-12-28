//go:build integration

package integration

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/service"
)

// TestConsignee (FR-006, FR-037): a shipment can name who takes delivery
// apart from the customer who booked it. Both are kept informed, and what
// belongs to the handover goes to the receiver: the arrival, the driver's
// call, and the link to confirm receipt (audit W4).
func TestConsignee(t *testing.T) {
	e := newEnv(t)
	office := e.company("Two Party Freight")
	driverID, driverPhone, pin := office.addDriver("Hana Girma")
	customer, receiver := phoneNumber(), phoneNumber()
	load := func(name, number string) fields {
		out := booking()
		out["destination"] = fields{"city": "Hawassa", "address": "Lakeside store"}
		out["customer"] = fields{"name": "Abyssinia Traders", "phone": customer}
		out["receiver"], out["driver_id"] = fields{"name": name, "phone": number}, driverID
		return out
	}
	for why, c := range map[string]struct {
		load  fields
		field string
	}{
		"a receiver with no phone":        {load("Lakeside Hardware", ""), "consignee_phone"},
		"a phone with no name":            {load("", receiver), "consignee_name"},
		"a bad phone":                     {load("Lakeside Hardware", "12"), "consignee_phone"},
		"the customer's own number again": {load("Lakeside Hardware", customer), "consignee_phone"},
	} {
		office.invalid(why, c.field, "POST", shipmentsPath, c.load)
	}
	id, tracking := office.bookLoad(load("Lakeside Hardware", receiver))

	// Both are told it is booked, and the driver is told who to deliver to.
	e.received("sms", customer, "is booked")
	e.received("sms", receiver, "is booked")
	if got := e.received("sms", driverPhone, "new shipment").Body; !strings.Contains(got, "Deliver to Lakeside Hardware "+receiver) || strings.Contains(got, customer) {
		t.Errorf("the driver's text should name the receiver: %q", got)
	}

	// The office sees both, finds the shipment by either, and prints both.
	lakeside := api.Party{Name: "Lakeside Hardware", Phone: receiver}
	if sh := office.overview(id).Shipment; sh.Receiver == nil || *sh.Receiver != lakeside {
		t.Errorf("the shipment's receiver: %+v", sh.Receiver)
	}
	for _, q := range []string{"Lakeside", receiver, "Abyssinia"} {
		if !office.lists("q="+url.QueryEscape(q), id) {
			t.Errorf("searching for %q should find the shipment", q)
		}
	}
	paper := read[api.Waybill](office, shipmentsPath+"/"+id+"/waybill").Shipment
	if paper.Customer.Name != "Abyssinia Traders" || paper.Receiver == nil || *paper.Receiver != lakeside {
		t.Errorf("the waybill names the shipper %+v and the consignee %+v", paper.Customer, paper.Receiver)
	}
	if _, list := office.fetch(shipmentsPath + ".csv"); !strings.Contains(string(list), "Receiver,Receiver phone") || !strings.Contains(string(list), "Lakeside Hardware,"+receiver) {
		t.Errorf("the export should carry the receiver:\n%s", list)
	}

	// The driver app is given both.
	d := e.signIn(driverPhone, pin)
	resp, _ := d.sync(service.SyncRequest{})
	if len(resp.Shipments) != 1 || resp.Shipments[0].ConsigneeName != "Lakeside Hardware" || resp.Shipments[0].ConsigneePhone != receiver || resp.Shipments[0].CustomerPhone != customer {
		t.Fatalf("the driver app's shipment: %+v", resp.Shipments)
	}

	// On the way: both. Arrived: only the one being handed to.
	if r := d.status(clientID(), id, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}
	e.received("sms", customer, "on its way")
	e.received("sms", receiver, "on its way")
	if r := d.status(clientID(), id, "arrived"); !r.OK {
		t.Fatalf("arrive: %+v", r)
	}
	e.received("sms", receiver, "has arrived in Hawassa")
	if n := scalar[int64](t, `SELECT count(*) FROM sms_messages WHERE shipment_id = $1 AND phone = $2 AND body LIKE '%has arrived%'`, id, customer); n != 0 {
		t.Error("the customer who booked isn't the one the driver hands over to, and should get no arrival text")
	}

	// Delivered: the receiver confirms, the customer is told.
	if r := d.pod(service.SyncPOD{ShipmentID: id, RecipientName: "Meron at Lakeside"}); !r.OK {
		t.Fatalf("proof: %+v", r)
	}
	told := e.received("sms", customer, "was delivered to Meron at Lakeside").Body
	if strings.Contains(told, "/c/") || !strings.Contains(told, "/track/"+tracking) {
		t.Errorf("the customer's text should carry the tracking link, not the confirmation link: %q", told)
	}
	asked := e.received("sms", receiver, "Confirm receipt").Body
	e.browser().call(http.StatusOK, "POST", confirmPath(t, asked), fields{"answer": "problem", "note": "Two bags torn"}, nil)
	if got := scalar[string](t, `SELECT message FROM alerts WHERE shipment_id = $1 AND alert_type = 'customer_reported_problem'`, id); !strings.HasPrefix(got, "Lakeside Hardware reported a problem") {
		t.Errorf("the alert should name the receiver: %q", got)
	}
	if got := scalar[string](t, `SELECT actor_name FROM shipment_events WHERE shipment_id = $1 AND event_type = 'customer_issue'`, id); got != "Lakeside Hardware" {
		t.Errorf("the report should be recorded under the receiver's name, not %q", got)
	}

	// Each finds the shipment with their own phone.
	for _, number := range []string{customer, receiver} {
		b := e.browser()
		b.call(http.StatusOK, "POST", "/api/v1/track/phone", fields{"phone": number}, nil)
		b.call(http.StatusOK, "POST", "/api/v1/track/phone/verify", fields{"phone": number, "code": e.code(number)}, nil)
		var mine struct{ Shipments []api.TrackedShipmentSummary }
		b.callFrom("/track", http.StatusOK, "GET", "/api/v1/track/mine", nil, &mine)
		if len(mine.Shipments) != 1 || mine.Shipments[0].TrackingNumber != tracking {
			t.Errorf("%s should find the shipment by phone: %+v", number, mine)
		}
	}

	// The next delivery to the same receiver suggests who signed last time.
	nextID, _ := office.bookLoad(load("Lakeside Hardware", receiver))
	resp, _ = d.sync(service.SyncRequest{})
	var suggested []string
	for _, sh := range resp.Shipments {
		if sh.ID == nextID {
			suggested = sh.RecentRecipients
		}
	}
	if len(suggested) != 1 || suggested[0] != "Meron at Lakeside" {
		t.Errorf("recent recipients for the receiver: %v", suggested)
	}

	// Clearing the receiver on edit gives the shipment back to the customer.
	office.edit(nextID, fields{"receiver": nil})
	if n := scalar[int64](t, `SELECT count(*) FROM shipments WHERE id = $1 AND consignee_name IS NULL AND consignee_phone IS NULL`, nextID); n != 1 {
		t.Error("clearing the receiver should clear both columns")
	}
	if got := scalar[string](t, `SELECT details::text FROM shipment_events WHERE shipment_id = $1 AND event_type = 'edited'`, nextID); !strings.Contains(got, "receiver") {
		t.Errorf("the edit should be recorded as a change of receiver: %s", got)
	}
}
