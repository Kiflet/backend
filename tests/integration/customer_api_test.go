//go:build integration

package integration

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/phone"
	"github.com/kiflet/backend/internal/service"
)

// The operations of the pages customers see (Kiflet/web's wave 1). Every
// answer is checked against the specification by newEnv.

type apiFault struct {
	Error struct {
		Code    string            `json:"code"`
		Message string            `json:"message"`
		Fields  map[string]string `json:"fields"`
	} `json:"error"`
}

// confirmPath is the API's path for the confirmation link in a text.
func confirmPath(t *testing.T, sms string) string {
	t.Helper()
	i := strings.Index(sms, "/c/")
	if i < 0 {
		t.Fatalf("no confirmation link in %q", sms)
	}
	token, _, _ := strings.Cut(sms[i+len("/c/"):], " ")
	return "/api/v1/confirm/" + strings.TrimRight(strings.TrimSpace(token), ".")
}

// TestTrackingAPI (FR-036): anyone with a tracking number follows the load,
// in their language, and sees no one's name or number but the company's.
func TestTrackingAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Abay Freight")
	driverID, driverPhone, pin := office.addDriver("Rahel Mekonnen")
	id, number := office.book("Addis Ababa", "Adama", driverID)
	customerPhone := scalar[string](t, `SELECT customer_phone FROM shipments WHERE id = $1`, id)

	var got api.TrackedShipment
	if code := e.api("GET", "/api/v1/track/"+strings.ToLower(number), "", nil, &got); code != http.StatusOK {
		t.Fatalf("track: status %d", code)
	}
	if got.TrackingNumber != number || got.Carrier.Name != "Abay Freight" || got.Language != "en" ||
		got.Status != (api.CodeLabel{Code: "assigned", Label: "Preparing"}) || got.Origin.Town != "Addis Ababa" || got.Destination.Town != "Adama" {
		t.Errorf("a booked load: %+v", got)
	}
	if got.LastSeen != nil || got.KmLeft != nil || got.DeliveredAt != nil || got.Confirmed || got.ExpectedAt == nil || got.Destination.Lat == nil {
		t.Errorf("a booked load isn't on the road yet: %+v", got)
	}
	if s := got.Steps; len(s) != 5 || s[0].State != api.Done || s[1].State != api.Now || s[1].At == nil || s[2].State != api.Next || s[2].At != nil {
		t.Errorf("the steps: %+v", s)
	}

	// On the road: roughly where it is, and how far it has to go.
	d := e.signIn(driverPhone, pin)
	if r := d.status(clientID(), id, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}
	e.position(id, 8.7512, 38.9831, 0)
	got = api.TrackedShipment{}
	e.api("GET", "/api/v1/track/"+number+"?lang=am", "", nil, &got)
	if got.Language != "am" || got.Status != (api.CodeLabel{Code: "in_transit", Label: "በጉዞ ላይ"}) || got.Steps[2].Label != "በጉዞ ላይ" || got.Steps[2].State != api.Now {
		t.Errorf("on the road, in Amharic: %+v", got)
	}
	if p := got.LastSeen; p == nil || p.Lat != 8.75 || p.Lng != 39 || p.Place == "" {
		t.Errorf("the rough position: %+v", p)
	}
	if got.KmLeft == nil || *got.KmLeft < 20 || *got.KmLeft > 80 {
		t.Errorf("the distance left: %v", got.KmLeft)
	}
	if u := got.Updates; len(u) != 3 || u[0].Event.Code != "booked" || u[1].Event.Code != "assigned" || u[2].Event.Code != "in_transit" {
		t.Errorf("the updates: %+v", u)
	}
	res, err := http.Get(e.srv.URL + "/api/v1/track/" + number)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	for _, secret := range []string{driverPhone, customerPhone, "Rahel", id, "8.7512", "38.9831"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("tracking gives away %q: %s", secret, raw)
		}
	}

	// The company's language is the page's, until its reader chooses.
	exec(t, `UPDATE tenants SET customer_language = 'am' WHERE id = (SELECT tenant_id FROM shipments WHERE id = $1)`, id)
	got = api.TrackedShipment{}
	e.apiSending("GET", "/api/v1/track/"+number, "", map[string]string{"Accept-Language": "en-US"}, nil, &got)
	if got.Language != "am" {
		t.Errorf("with nothing chosen the words are in %q, want the company's Amharic", got.Language)
	}

	// A number that isn't one, in the reader's language.
	var fault apiFault
	if code, _ := e.apiSending("GET", "/api/v1/track/ET-20260101-ZZZZZZZZZZ", "", map[string]string{"Accept-Language": "am-ET,am;q=0.9"}, nil, &fault); code != http.StatusNotFound ||
		fault.Error.Code != "not_found" || !strings.Contains(fault.Error.Message, "ማግኘት አልቻልንም") {
		t.Errorf("an unknown number: status %d, %+v", code, fault)
	}
	// Not for integrations, which have the public operations.
	fault = apiFault{}
	if code := e.api("GET", "/api/v1/track/"+number, "kf_something", nil, &fault); code != http.StatusForbidden || fault.Error.Code != "forbidden" {
		t.Errorf("with an API key: status %d, %+v", code, fault)
	}
}

// TestTrackByPhoneAPI (FR-036): a phone's loads are listed to whoever
// proves they hold it, and asking tells no one which phones have loads.
func TestTrackByPhoneAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Abay Freight")
	id, number := office.book("Addis Ababa", "Adama", "")
	_, others := office.book("Addis Ababa", "Mekelle", "")
	mine := scalar[string](t, `SELECT customer_phone FROM shipments WHERE id = $1`, id)

	ask := func(phone string) (int, http.Header, map[string]any) {
		t.Helper()
		var out map[string]any
		code, h := e.apiWithHeaders("POST", "/api/v1/track/phone", "", map[string]string{"phone": phone}, &out)
		return code, h, out
	}
	stranger := phoneNumber()
	for _, p := range []string{mine, stranger} {
		if code, _, out := ask(p); code != http.StatusOK || len(out) != 1 || out["phone"] != p {
			t.Errorf("asking for a code for %s: status %d, %v", p, code, out)
		}
	}
	if n := scalar[int64](t, `SELECT count(*) FROM sms_messages WHERE phone = $1`, stranger); n != 0 {
		t.Error("a phone without loads was texted")
	}
	var fault apiFault
	if code := e.api("POST", "/api/v1/track/phone?lang=am", "", map[string]string{"phone": "12"}, &fault); code != http.StatusBadRequest ||
		!strings.Contains(fault.Error.Fields["phone"], "የሞባይል ቁጥር") || fault.Error.Fields["phone"] != fault.Error.Message {
		t.Errorf("a number that isn't one: status %d, %+v", code, fault)
	}

	fault = apiFault{}
	code := e.code(mine)
	if status := e.api("POST", "/api/v1/track/phone/verify", "", map[string]string{"phone": mine, "code": "000000"}, &fault); status != http.StatusBadRequest || fault.Error.Fields["code"] == "" {
		t.Errorf("a wrong code: status %d, %+v", status, fault)
	}
	var ok struct {
		OK        bool      `json:"ok"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	status, h := e.apiWithHeaders("POST", "/api/v1/track/phone/verify", "", map[string]string{"phone": mine, "code": code}, &ok)
	if status != http.StatusOK || !ok.OK || time.Until(ok.ExpiresAt) < 25*time.Minute {
		t.Fatalf("the right code: status %d, %+v", status, ok)
	}
	cookie, err := http.ParseSetCookie(h.Get("Set-Cookie"))
	if err != nil || cookie.Name != "lookup" || cookie.Path != "/track" || !cookie.HttpOnly || cookie.MaxAge != 1800 {
		t.Fatalf("the cookie: %+v, %v", cookie, err)
	}

	// As Kiflet/web's server sends it on.
	list := func(value string, out any) int {
		t.Helper()
		headers := map[string]string{"Accept-Language": "am"}
		if value != "" {
			headers["Cookie"] = "lookup=" + value
		}
		code, _ := e.apiSending("GET", "/api/v1/track/mine", "", headers, nil, out)
		return code
	}
	var loads struct {
		Language  string                       `json:"language"`
		Phone     string                       `json:"phone"`
		Shipments []api.TrackedShipmentSummary `json:"shipments"`
	}
	if code := list(cookie.Value, &loads); code != http.StatusOK || loads.Language != "am" || loads.Phone != phone.Mask(mine) || len(loads.Shipments) != 1 {
		t.Fatalf("the phone's loads: status %d, %+v", code, loads)
	}
	if s := loads.Shipments[0]; s.TrackingNumber != number || s.TrackingNumber == others || s.Carrier != "Abay Freight" || s.Destination != "Adama" || s.Status.Label != "ተመዝግቧል" {
		t.Errorf("the phone's load: %+v", s)
	}
	for _, bad := range []string{"", stranger + cookie.Value[strings.Index(cookie.Value, "."):]} {
		fault = apiFault{}
		if code := list(bad, &fault); code != http.StatusUnauthorized || !strings.Contains(fault.Error.Message, "አዲስ ኮድ") {
			t.Errorf("with the cookie %q: status %d, %+v", bad, code, fault)
		}
	}

	// A phone without loads reaches the hourly limit like any other, or the
	// limit would tell which have some.
	var last int
	for range 5 {
		fault = apiFault{}
		if last = e.api("POST", "/api/v1/track/phone", "", map[string]string{"phone": stranger}, &fault); last != http.StatusOK {
			break
		}
	}
	if last != http.StatusPaymentRequired || fault.Error.Code != "too_many_codes" {
		t.Errorf("asking for code after code: status %d, %+v", last, fault)
	}
}

// TestConfirmDeliveryAPI (FR-038): the link texted with a delivery shows it
// with its proof, and takes the receiver's answer once.
func TestConfirmDeliveryAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Abay Freight")
	driverID, driverPhone, pin := office.addDriver("Rahel Mekonnen")
	d := e.signIn(driverPhone, pin)
	deliver := func() (id, path string) {
		t.Helper()
		id, _ = office.book("Addis Ababa", "Adama", driverID)
		if r := d.status(clientID(), id, "in_transit"); !r.OK {
			t.Fatalf("depart: %+v", r)
		}
		if r := d.pod(service.SyncPOD{ShipmentID: id, RecipientName: "Meseret Tadesse"}); !r.OK {
			t.Fatalf("proof: %+v", r)
		}
		customer := scalar[string](t, `SELECT customer_phone FROM shipments WHERE id = $1`, id)
		return id, confirmPath(t, e.received("sms", customer, "/c/").Body)
	}
	events := func(id, kind string) int64 {
		t.Helper()
		return scalar[int64](t, `SELECT count(*) FROM shipment_events WHERE shipment_id = $1 AND event_type = $2`, id, kind)
	}

	id, path := deliver()
	var got api.DeliveryConfirmation
	if code := e.api("GET", path, "", nil, &got); code != http.StatusOK {
		t.Fatalf("the link: status %d", code)
	}
	if got.Carrier.Name != "Abay Freight" || got.Status.Code != "delivered" || got.DeliveredAt == nil || got.ReceivedBy != "Meseret Tadesse" ||
		got.ConfirmedAt != nil || got.Problem != "" || !slices.Equal(got.Actions, []api.DeliveryConfirmationActions{"confirm", "report_problem"}) {
		t.Errorf("the delivery: %+v", got)
	}
	if len(got.Media) != 1 || got.Media[0] != (api.DeliveryMedia{N: 0, Kind: api.Signature}) {
		t.Fatalf("the proof's pictures: %+v", got.Media)
	}
	res, err := http.Get(e.srv.URL + path + "/media/0")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if b, _ := io.ReadAll(res.Body); res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "image/png" || !strings.HasPrefix(string(b), "\x89PNG") {
		t.Errorf("the signature: status %d, %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	var fault apiFault
	for _, missing := range []string{path + "/media/1", path + "/media/x", "/api/v1/confirm/this-link-was-never-given-to-anyone", "/api/v1/confirm/short"} {
		fault = apiFault{}
		if code := e.api("GET", missing, "", nil, &fault); code != http.StatusNotFound || fault.Error.Code != "not_found" {
			t.Errorf("%s: status %d, %+v", missing, code, fault)
		}
	}

	// A problem needs words, reaches the office once, and leaves the
	// receiver able to confirm when it is put right.
	fault = apiFault{}
	if code := e.api("POST", path+"?lang=am", "", map[string]string{"answer": "problem", "note": "  "}, &fault); code != http.StatusBadRequest || !strings.Contains(fault.Error.Fields["note"], "ይንገሩን") {
		t.Errorf("a problem without words: status %d, %+v", code, fault)
	}
	fault = apiFault{}
	if code := e.api("POST", path, "", map[string]string{"answer": "maybe"}, &fault); code != http.StatusBadRequest || fault.Error.Fields["answer"] == "" {
		t.Errorf("an answer that isn't one: status %d, %+v", code, fault)
	}
	for range 2 {
		got = api.DeliveryConfirmation{}
		if code := e.api("POST", path, "", map[string]string{"answer": "problem", "note": "Two bags torn"}, &got); code != http.StatusOK || got.Problem != "Two bags torn" || got.ConfirmedAt != nil || len(got.Actions) != 2 {
			t.Errorf("a problem: status %d, %+v", code, got)
		}
	}
	if n := events(id, "customer_issue"); n != 1 {
		t.Errorf("the same problem sent twice is in the history %d times, want once", n)
	}
	if got := scalar[string](t, `SELECT message FROM alerts WHERE shipment_id = $1 AND alert_type = 'customer_reported_problem'`, id); !strings.Contains(got, "Two bags torn") {
		t.Errorf("the office's alert: %q", got)
	}

	// Taps on two phones at once are one confirmation.
	id, path = deliver()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			res, err := http.Post(e.srv.URL+path, "application/json", strings.NewReader(`{"answer":"received"}`))
			if err != nil {
				t.Error(err)
				return
			}
			res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Errorf("confirming: status %d", res.StatusCode)
			}
		})
	}
	wg.Wait()
	if n := events(id, "customer_confirmed"); n != 1 {
		t.Errorf("four taps are in the history %d times, want once", n)
	}
	got = api.DeliveryConfirmation{}
	e.api("GET", path, "", nil, &got)
	if got.ConfirmedAt == nil || !slices.Equal(got.Actions, []api.DeliveryConfirmationActions{"report_problem"}) {
		t.Errorf("once confirmed: %+v", got)
	}

	// The link stops working 30 days after the delivery.
	exec(t, `UPDATE shipments SET actual_delivery = NOW() - INTERVAL '31 days' WHERE id = $1`, id)
	fault = apiFault{}
	if code := e.api("GET", path+"?lang=am", "", nil, &fault); code != http.StatusNotFound || !strings.Contains(fault.Error.Message, "ጊዜው አልፎበታል") {
		t.Errorf("an old link: status %d, %+v", code, fault)
	}
	if code := e.api("GET", path+"/media/0", "", nil, nil); code != http.StatusNotFound {
		t.Errorf("the signature behind an old link: status %d", code)
	}
}
