package domain

import (
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/text"
)

var (
	noon    = time.Date(2026, time.November, 19, 9, 0, 0, 0, time.UTC) // in Addis Ababa
	wording = Wording{
		Site: "https://kiflet.example", Location: time.FixedZone("EAT", 3*60*60), Now: func() time.Time { return noon },
	}
	abay = tenancy.Company{Settings: tenancy.Settings{
		Name: "Abay Trucking", CustomerLanguage: text.English, RegionCity: "Adama",
	}}
)

// aLoad is one from Addis Ababa to an address in Hawassa.
func aLoad() shipments.Shipment {
	return shipments.Shipment{
		TrackingNumber: tracking, Priority: shipments.PriorityNormal,
		OriginCity: new("Addis Ababa"), DestinationCity: new("Hawassa"), DestinationAddress: "Lake road",
		CustomerName: "Abyssinia Traders", CustomerPhone: "0911000001",
	}
}

func TestCustomerTextOf(t *testing.T) {
	for name, tt := range map[string]struct {
		c    shipments.Change
		want CustomerText
		ok   bool
	}{
		"booked":            {shipments.Change{Type: "created", To: "pending"}, TextBooked, true},
		"set off":           {shipments.Change{Type: "status_changed", To: "in_transit", FirstDeparture: true}, TextDispatched, true},
		"delayed":           {shipments.Change{Type: "status_changed", To: "delayed"}, TextDelayed, true},
		"arrived":           {shipments.Change{Type: "status_changed", To: "arrived"}, TextArrived, true},
		"delivered":         {shipments.Change{Type: "status_changed", To: "delivered"}, TextDelivered, true},
		"cancelled":         {shipments.Change{Type: "status_changed", To: "cancelled"}, TextCancelled, true},
		"a problem":         {shipments.Change{Type: "status_changed", To: "issue"}, "", false},
		"a driver assigned": {shipments.Change{Type: "assigned", To: "assigned"}, "", false},
	} {
		if got, ok := CustomerTextOf(tt.c); got != tt.want || ok != tt.ok {
			t.Errorf("%s: %q, %v; want %q, %v", name, got, ok, tt.want, tt.ok)
		}
	}
	if _, ok := CustomerTextOf(shipments.Change{Type: "status_changed", To: "in_transit"}); ok {
		t.Error("setting off again is texted")
	}
}

// only is a company with these settings.
func only(s tenancy.Settings) tenancy.Company { return tenancy.Company{Settings: s} }

// TestSentBy: each text has its own setting.
func TestSentBy(t *testing.T) {
	for _, tt := range []struct {
		text CustomerText
		only tenancy.Company
	}{
		{TextBooked, only(tenancy.Settings{SMSOnCreated: true})}, {TextDispatched, only(tenancy.Settings{SMSOnDispatched: true})},
		{TextDelayed, only(tenancy.Settings{SMSOnDelayed: true})}, {TextArrived, only(tenancy.Settings{SMSOnArrived: true})},
		{TextDelivered, only(tenancy.Settings{SMSOnDelivered: true})}, {TextCancelled, only(tenancy.Settings{SMSOnCancelled: true})},
	} {
		for _, text := range CustomerTexts() {
			if got := text.SentBy(tt.only); got != (text == tt.text) {
				t.Errorf("with only %s turned on, %s is sent: %v", tt.text, text, got)
			}
		}
	}
	if CustomerText("painted").SentBy(only(tenancy.Settings{SMSOnCreated: true})) {
		t.Error("a text there is none of is sent")
	}
}

func TestCustomerWords(t *testing.T) {
	const start, track = "Abay Trucking: shipment " + tracking, "https://kiflet.example/track/" + tracking
	due, done := noon.Add(26*time.Hour), noon.Add(25*time.Hour)
	expected, delivered, linked := aLoad(), aLoad(), aLoad()
	expected.EstimatedDelivery, delivered.ActualDelivery = &due, &done
	linked.ConfirmToken = new("abc")
	reachable := abay
	reachable.ContactPhone = "0116000000"
	same := func(s string) Told { return Told{Receiver: s, Booker: s} }
	for name, tt := range map[string]struct {
		text    CustomerText
		company tenancy.Company
		load    shipments.Shipment
		change  shipments.Change
		want    Told
	}{
		"booked": {TextBooked, abay, aLoad(), shipments.Change{},
			same(start + " from Addis Ababa to Hawassa is booked. Track it: " + track)},
		"on its way": {TextDispatched, abay, aLoad(), shipments.Change{},
			same(start + " is on its way to Hawassa. Track: " + track)},
		"with a time": {TextDispatched, abay, expected, shipments.Change{},
			same(start + " is on its way to Hawassa. Expected Fri 20 Nov 14:00. Track: " + track)},
		"delayed": {TextDelayed, abay, aLoad(), shipments.Change{Reason: "traffic"},
			same(start + " is delayed (traffic). We'll update you. Track: " + track)},
		"arrived, which only the receiver is told": {TextArrived, abay, aLoad(), shipments.Change{},
			Told{Receiver: start + " has arrived in Hawassa. The driver will contact you for handover."}},
		"delivered just now": {TextDelivered, abay, aLoad(), shipments.Change{}, Told{
			Receiver: start + " was delivered on Thu 19 Nov 12:00. Confirm receipt or report a problem: " + track,
			Booker:   start + " was delivered on Thu 19 Nov 12:00. Details: " + track,
		}},
		"delivered to someone": {TextDelivered, abay, delivered, shipments.Change{Recipient: "Abebe"}, Told{
			Receiver: start + " was delivered to Abebe on Fri 20 Nov 13:00. Confirm receipt or report a problem: " + track,
			Booker:   start + " was delivered to Abebe on Fri 20 Nov 13:00. Details: " + track,
		}},
		"only the receiver may confirm": {TextDelivered, abay, linked, shipments.Change{}, Told{
			Receiver: start + " was delivered on Thu 19 Nov 12:00. Confirm receipt or report a problem: https://kiflet.example/c/abc",
			Booker:   start + " was delivered on Thu 19 Nov 12:00. Details: " + track,
		}},
		"cancelled":       {TextCancelled, abay, aLoad(), shipments.Change{}, same(start + " has been cancelled.")},
		"whom to ask":     {TextCancelled, reachable, aLoad(), shipments.Change{}, same(start + " has been cancelled. Questions: 0116000000")},
		"nothing we know": {"painted", abay, aLoad(), shipments.Change{}, Told{}},
	} {
		if got := wording.Customer(tt.text, tt.company, tt.load, tt.change); got != tt.want {
			t.Errorf("%s:\n%+v, want\n%+v", name, got, tt.want)
		}
	}
}

// TestPreviews: the settings page has every text in every language, as one is
// sent.
func TestPreviews(t *testing.T) {
	previews := wording.Previews(abay)
	if len(previews) != len(CustomerTexts())*len(text.Languages) {
		t.Fatalf("%d previews", len(previews))
	}
	for _, p := range previews {
		if p.Body == "" || strings.Contains(p.Body, "%!") || p.Characters != len([]rune(p.Body)) || p.Parts != int(Parts(p.Body)) {
			t.Errorf("%s in %s: %+v", p.Text, p.Language, p)
		}
	}
	if got := previews[0].Body; !strings.Contains(got, "ET-20261119-7KQ2MZ4RXA from Adama to Dire Dawa") {
		t.Errorf("the sample load: %q", got)
	}
}

func TestDriverWords(t *testing.T) {
	full := aLoad()
	full.Priority, full.PlannedPickupAt = "urgent", new(noon.Add(time.Hour))
	full.CargoDescription = new("Cement, " + strings.Repeat("ሀ", 60))
	full.ConsigneeName, full.ConsigneePhone = new("Lakeside Hardware"), new("0911000002")
	texted := wording
	texted.Number = "6060"
	for name, tt := range map[string]struct{ got, want string }{
		"assigned": {wording.Assigned(abay, aLoad()), "Abay Trucking: new shipment X2PA, Addis Ababa to Hawassa. " +
			"Customer Abyssinia Traders 0911000001. Open the driver app when you leave."},
		"with everything": {texted.Assigned(abay, full), "Abay Trucking: URGENT new shipment X2PA, Addis Ababa to Hawassa. " +
			"Pickup Thu 19 Nov 13:00. Deliver to Lakeside Hardware 0911000002. Cement, " + strings.Repeat("ሀ", 32) +
			". When you leave, open the driver app or text ET X2PA 1 to 6060."},
		"handed over": {HandedOver(abay, aLoad(), "Sara"), "Abay Trucking: shipment X2PA has been handed to Sara."},
		"redirected": {Redirected(abay, aLoad()),
			"Abay Trucking: shipment X2PA now goes to Hawassa. Customer Abyssinia Traders 0911000001."},
		"called off": {CalledOff(abay, aLoad(), "Lost the key"), "Abay Trucking: shipment X2PA (Hawassa) is CANCELLED: " +
			"Lost the key. Do not deliver it; call the office."},
		"called off, to no town": {CalledOff(abay, shipments.Shipment{TrackingNumber: tracking}, "Lost the key"),
			"Abay Trucking: shipment X2PA () is CANCELLED: Lost the key. Do not deliver it; call the office."},
	} {
		if tt.got != tt.want {
			t.Errorf("%s:\n%q, want\n%q", name, tt.got, tt.want)
		}
	}
}

func TestDestinationMoved(t *testing.T) {
	for name, tt := range map[string]struct {
		c    shipments.Change
		want bool
	}{
		"a new drop-off":  {shipments.Change{Type: "edited", Details: map[string]any{"fields": []string{"cargo", "destination"}}}, true},
		"another change":  {shipments.Change{Type: "edited", Details: map[string]any{"fields": []string{"cargo"}}}, false},
		"no list of them": {shipments.Change{Type: "edited"}, false},
		"not an edit":     {shipments.Change{Type: "note", Details: map[string]any{"fields": []string{"destination"}}}, false},
	} {
		if got := DestinationMoved(tt.c); got != tt.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
