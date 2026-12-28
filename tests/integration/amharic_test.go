//go:build integration

package integration

import (
	"net/http"
	"strings"
	"testing"

	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/service"
)

// TestCustomersInAmharic (FR-036, FR-037): a company that writes to its
// customers in Amharic sends them Amharic texts, and the pages behind their
// links open in Amharic until they switch (audit W1).
func TestCustomersInAmharic(t *testing.T) {
	e := newEnv(t)
	office := e.company("Amharic Freight")
	office.call(http.StatusOK, "PATCH", "/api/v1/settings", fields{"customer_language": "am"}, nil)
	driverID, driverPhone, pin := office.addDriver("Selam Tadesse")
	customer := phoneNumber()
	shipmentID, tracking := office.bookFor("Addis Ababa", "Adama", driverID, customer)

	booked := e.received("sms", customer, tracking).Body
	if !strings.Contains(booked, "ተመዝግቧል") || !strings.Contains(booked, "/track/"+tracking) || strings.Contains(booked, "booked") {
		t.Errorf("the booking text should be in Amharic with the link: %q", booked)
	}
	if n := scalar[int32](t, `SELECT segments FROM sms_messages WHERE shipment_id = $1 AND phone = $2`, shipmentID, customer); n < 2 {
		t.Errorf("an Amharic text of %d characters was counted as %d part", len([]rune(booked)), n)
	}
	// The driver's text stays as it was: only customers are written to in
	// the company's language.
	if got := e.received("sms", driverPhone, "new shipment").Body; !strings.Contains(got, "Customer Abyssinia Traders") {
		t.Errorf("the driver's text: %q", got)
	}

	// Finding loads by phone: no company is known yet, so the code comes in
	// the reader's language.
	visitor := e.browser()
	visitor.call(http.StatusOK, "POST", "/api/v1/track/phone?lang=am", fields{"phone": customer}, nil)
	e.received("sms", customer, "ኮድዎ")
	var fault apiFault
	visitor.call(http.StatusBadRequest, "POST", "/api/v1/track/phone/verify?lang=am", fields{"phone": customer, "code": "000000"}, &fault)
	if !strings.Contains(fault.Error.Message, "ኮዱ ተሳስቷል") {
		t.Errorf("a wrong code should be refused in Amharic: %+v", fault.Error)
	}

	// On the road and delivered.
	d := e.signIn(driverPhone, pin)
	if r := d.status(clientID(), shipmentID, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}
	if got := e.received("sms", customer, "በጉዞ ላይ ነው").Body; !strings.Contains(got, "Adama") {
		t.Errorf("the departure text: %q", got)
	}
	if r := d.pod(service.SyncPOD{ShipmentID: shipmentID, RecipientName: "ሩት ዓለሙ"}); !r.OK {
		t.Fatalf("proof: %+v", r)
	}
	delivered := e.received("sms", customer, "ርክክቡ ተፈጽሟል").Body
	if !strings.Contains(delivered, "ተረካቢ፦ ሩት ዓለሙ") || !strings.Contains(delivered, "/c/") {
		t.Errorf("the delivery text should name who received it and carry the link: %q", delivered)
	}

	// The link opens in the company's Amharic for someone who has chosen
	// nothing, and in English once they choose it.
	link := confirmPath(t, delivered)
	if got := read[api.DeliveryConfirmation](visitor, link); got.Language != "am" || got.ReceivedBy != "ሩት ዓለሙ" {
		t.Errorf("the delivery, with nothing chosen: %+v", got)
	}
	if got := read[api.DeliveryConfirmation](visitor, link+"?lang=en"); got.Language != "en" || got.Status.Label != "Delivered" {
		t.Errorf("the delivery, with English chosen: %+v", got)
	}
}

// TestCustomersInEnglishByDefault (FR-037): nothing changes for a company
// that has not chosen Amharic.
func TestCustomersInEnglishByDefault(t *testing.T) {
	e := newEnv(t)
	customer := phoneNumber()
	_, tracking := e.company("English Freight").bookFor("Addis Ababa", "Adama", "", customer)
	if got := e.received("sms", customer, tracking).Body; !strings.Contains(got, "from Addis Ababa to Adama is booked. Track it: ") {
		t.Errorf("the booking text: %q", got)
	}
	if got := read[api.TrackedShipment](e.browser(), "/api/v1/track/"+tracking); got.Language != "en" {
		t.Errorf("tracking opens in %q", got.Language)
	}
}
