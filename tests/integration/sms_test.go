//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/service"
)

// TestSMSTexts (FR-037): what drivers and customers receive says what to do
// next.
func TestSMSTexts(t *testing.T) {
	e := newEnv(t)
	office := e.company("Texting Transport")
	driverID, phone, pin := office.addDriver("Bereket Assefa")
	shipmentID, tracking := office.book("Addis Ababa", "Adama", driverID)
	ref := shipments.ShortRef(tracking)

	e.received("sms", phone, "text ET "+ref+" 1 to 6060")

	d := e.signIn(phone, pin)
	if r := d.status(clientID(), shipmentID, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}
	if r := d.pod(service.SyncPOD{ShipmentID: shipmentID, RecipientName: "Ruth Alemu"}); !r.OK {
		t.Fatalf("proof: %+v", r)
	}
	body := scalar[string](t, `SELECT body FROM sms_messages WHERE shipment_id = $1 AND body LIKE '%was delivered%'`, shipmentID)
	if !strings.Contains(body, "delivered to Ruth Alemu on ") {
		t.Errorf("delivered SMS %q should say when", body)
	}

	// The simulator says what happened instead of always succeeding.
	for _, c := range []struct{ from, body, want string }{
		{"not-a-number", "1", "is not a phone number"},
		{phoneNumber(), "1", "not an active driver"},
		{phone, "HELP", "list of codes"},
	} {
		var said api.SmsSimulated
		office.call(http.StatusOK, "POST", "/api/v1/sms/simulate", fields{"from": c.from, "body": c.body}, &said)
		if !strings.Contains(said.Detail+orEmpty(said.Reply), c.want) {
			t.Errorf("simulating %q from %q: should say %q, says %+v", c.body, c.from, c.want, said)
		}
	}

	// The webhook reports the outcome too.
	_, next := office.book("Addis Ababa", "Bishoftu", driverID)
	nextRef := shipments.ShortRef(next)
	for _, c := range []struct{ body, want string }{
		{"ET " + nextRef + " 3", "refused"}, // arrived before setting off
		{"ET " + nextRef + " 1", "recorded"},
		{"ET " + nextRef + " 1", "unchanged"},
		{"ET " + ref + " 1", "replied"}, // delivered already: not active
	} {
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/callbacks/sms/inbound", strings.NewReader(`{"from":"`+phone+`","body":"`+c.body+`"}`))
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var out api.SmsSimulated
		err = json.NewDecoder(res.Body).Decode(&out)
		res.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if out.Outcome != c.want {
			t.Errorf("%q: outcome %+v, want %s", c.body, out, c.want)
		}
	}
}

// TestOfficeMessageFallsBackToSMS: a driver whose app hasn't synced lately
// gets office messages by SMS as well (AC-035.1).
func TestOfficeMessageFallsBackToSMS(t *testing.T) {
	e := newEnv(t)
	office := e.company("Message Movers")
	driverID, phone, pin := office.addDriver("Tsion Bekele")
	shipmentID, _ := office.book("Addis Ababa", "Adama", driverID)
	d := e.signIn(phone, pin)
	d.sync(service.SyncRequest{})

	office.tell(shipmentID, "Gate 3 please")
	if n := scalar[int64](t, `SELECT count(*) FROM sms_messages WHERE shipment_id = $1 AND body LIKE '%Gate 3 please%'`, shipmentID); n != 0 {
		t.Error("a driver who just synced should get the message in the app only")
	}

	exec(t, `UPDATE sync_metadata SET last_sync_at = NOW() - INTERVAL '20 minutes' WHERE driver_id = $1`, driverID)
	office.tell(shipmentID, "Call the gatekeeper")
	e.received("sms", phone, "Call the gatekeeper")
	if h := office.timeline(shipmentID); !strings.Contains(h[0].Detail, "hadn't synced for 15 minutes") {
		t.Errorf("the timeline should say the message also went by SMS: %+v", h[0])
	}
}

// TestTrialTextsStopAtTheAllowance (FR-045; S1): a trial company's texts
// stop at the trial's allowance and at the hourly ceiling, and the company
// is told; a paying company's texts go on past its monthly allowance.
func TestTrialTextsStopAtTheAllowance(t *testing.T) {
	e := newEnv(t)
	sent := func(tenant string, parts int, at string) {
		exec(t, `INSERT INTO sms_messages (tenant_id, direction, phone, body, purpose, status, segments, created_at, sent_at)
			VALUES ($1, 'outbound', '0911000000', 'earlier texts', 'customer_update', 'sent', $2, `+at+`, `+at+`)`, tenant, parts)
	}
	textTo := func(customer string) (status, why string) {
		err := pool.QueryRow(t.Context(), `SELECT status, COALESCE(last_error, '') FROM sms_messages WHERE phone = $1 AND purpose = 'customer_update'`, customer).Scan(&status, &why)
		if err != nil {
			t.Fatal(err)
		}
		return status, why
	}

	trial := e.company("Spam Free Trial")
	exec(t, `UPDATE tenants SET created_at = NOW() - INTERVAL '3 days' WHERE id = $1`, trial.tenant())
	sent(trial.tenant(), 500, "NOW() - INTERVAL '2 days'")
	customer := phoneNumber()
	trial.bookFor("Addis Ababa", "Adama", "", customer)
	if status, why := textTo(customer); status != "skipped" || !strings.Contains(why, "trial") {
		t.Errorf("a trial past its allowance: text %s (%s)", status, why)
	}
	if n := scalar[int64](t, `SELECT COUNT(*) FROM alerts WHERE tenant_id = $1 AND alert_type = 'sms_paused'`, trial.tenant()); n != 1 {
		t.Errorf("%d alerts about paused texts, want 1", n)
	}

	hourly := e.company("Busy Hour Trial")
	sent(hourly.tenant(), 100, "NOW()")
	customer = phoneNumber()
	hourly.bookFor("Addis Ababa", "Adama", "", customer)
	if status, why := textTo(customer); status != "skipped" || !strings.Contains(why, "an hour") {
		t.Errorf("a trial past its hourly ceiling: text %s (%s)", status, why)
	}

	paying := e.subscribed("Paying Customer", "starter", e.operator())
	sent(paying.tenant(), 600, "NOW() - INTERVAL '2 hours'")
	customer = phoneNumber()
	paying.bookFor("Addis Ababa", "Adama", "", customer)
	if status, why := textTo(customer); status == "skipped" {
		t.Errorf("a paying company past its monthly allowance had a text skipped: %s", why)
	}
}

// TestInboundSMSOnceAndRepliesLimited (FR-024; S2): the provider sending a
// message again doesn't make it count twice, and one number gets only so
// many replies an hour.
func TestInboundSMSOnceAndRepliesLimited(t *testing.T) {
	e := newEnv(t)
	office := e.company("Echo Freight")
	_, phone, _ := office.addDriver("Auto Reply")
	named := func(name, id, body string) api.SmsSimulated {
		t.Helper()
		var out api.SmsSimulated
		if code := e.api("POST", "/api/callbacks/sms/inbound", "", map[string]string{name: id, "from": phone, "message": body}, &out); code != http.StatusOK {
			t.Fatalf("inbound: status %d", code)
		}
		return out
	}
	inbound := func(id, body string) api.SmsSimulated { return named("message_id", id, body) }
	if out := inbound("MSG-1", "HELP"); out.Outcome != "replied" {
		t.Fatalf("first delivery: %+v", out)
	}
	for _, name := range []string{"message_id", "messageId", "MessageSid"} { // as providers call it
		if out := named(name, "MSG-1", "HELP"); out.Outcome != "duplicate" {
			t.Errorf("the same message again, by its %s: %+v", name, out)
		}
	}
	if n := scalar[int64](t, `SELECT COUNT(*) FROM sms_messages WHERE phone = $1 AND direction = 'inbound'`, phone); n != 1 {
		t.Errorf("%d inbound messages recorded, want 1", n)
	}
	for i := 2; i <= 14; i++ {
		inbound(fmt.Sprintf("MSG-%d", i), "what?")
	}
	if n := scalar[int64](t, `SELECT COUNT(*) FROM sms_messages WHERE phone = $1 AND purpose = 'driver_reply'`, phone); n != 10 {
		t.Errorf("%d replies in an hour, want 10", n)
	}
}

// TestCodeBudget (FR-002; S1): once the platform has texted its daily budget
// of codes, more are refused, for every number alike.
func TestCodeBudget(t *testing.T) {
	sent := scalar[int64](t, `SELECT COUNT(*) FROM sms_messages WHERE purpose = 'otp' AND created_at >= NOW() - INTERVAL '1 day'`)
	e := newEnv(t, func(s *setup) { s.cfg.SMS.CodesPerDay = int(sent) + 1 })
	office := e.company("Last Code") // uses the last code of the budget
	customer := phoneNumber()
	office.bookFor("Addis Ababa", "Adama", "", customer)
	for _, number := range []string{customer, phoneNumber()} {
		f := e.browser().refused("a code past the budget", http.StatusPaymentRequired, "codes_paused", "POST", "/api/v1/track/phone", nil, fields{"phone": number})
		if !strings.Contains(f.Error.Message, "send codes right now") {
			t.Errorf("a code for %s past the budget: %q", number, f.Error.Message)
		}
	}
}

// TestCodeLimitsLookTheSame (FR-036; S5): asking for track-by-phone codes
// reaches the same limit whether or not the number has shipments.
func TestCodeLimitsLookTheSame(t *testing.T) {
	e := newEnv(t)
	office := e.company("Quiet Numbers")
	customer := phoneNumber()
	office.bookFor("Addis Ababa", "Adama", "", customer)
	for _, number := range []string{customer, phoneNumber()} {
		b := e.browser()
		for range 3 {
			b.call(http.StatusOK, "POST", "/api/v1/track/phone", fields{"phone": number}, nil)
		}
		b.refused("a fourth request", http.StatusPaymentRequired, "too_many_codes", "POST", "/api/v1/track/phone", nil, fields{"phone": number})
	}
	if n := scalar[int64](t, `SELECT COUNT(*) FROM sms_messages WHERE purpose = 'otp' AND phone = $1`, customer); n != 3 {
		t.Errorf("%d codes texted to the customer, want 3", n)
	}
}

// TestCodeTriesCannotRace (FR-036; S5): wrong guesses sent together still
// get only five tries between them.
func TestCodeTriesCannotRace(t *testing.T) {
	e := newEnv(t)
	office := e.company("Racing Guesses")
	_, phone, pin := office.addDriver("Hirut Mekonnen")
	e.signIn(phone, pin)
	if code := e.api("POST", "/api/v1/driver/pin-reset/request", "", map[string]string{"phone": phone}, nil); code != http.StatusOK {
		t.Fatalf("request a code: status %d", code)
	}
	right := e.code(phone)
	wrong := "000000"
	if right == wrong {
		wrong = "111111"
	}
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.api("POST", "/api/v1/driver/pin-reset/confirm", "", map[string]string{"phone": phone, "code": wrong, "pin": "5937"}, nil)
		}()
	}
	wg.Wait()
	if n := scalar[int32](t, `SELECT attempts FROM verification_codes WHERE phone = $1 AND purpose = 'pin_reset'`, phone); n != 5 {
		t.Errorf("%d tries counted, want 5", n)
	}
	if code := e.api("POST", "/api/v1/driver/pin-reset/confirm", "", map[string]string{"phone": phone, "code": right, "pin": "5937"}, nil); code == http.StatusOK {
		t.Error("the right code worked after five wrong tries")
	}
}

// TestExpiredCodesAreNotSent (FR-002; L5): a code still waiting when it
// expires isn't sent late.
func TestExpiredCodesAreNotSent(t *testing.T) {
	newEnv(t) // its SMS worker picks the code up
	phone := phoneNumber()
	exec(t, `INSERT INTO sms_messages (direction, phone, body, purpose, sensitive, status, created_at)
		VALUES ('outbound', $1, 'Kiflet: your code is 123456', 'otp', true, 'queued', NOW() - INTERVAL '11 minutes')`, phone)
	within(t, 10*time.Second, "the expired code to fail", func() bool {
		return scalar[string](t, `SELECT status FROM sms_messages WHERE phone = $1`, phone) == "failed"
	})
	if why := scalar[string](t, `SELECT last_error FROM sms_messages WHERE phone = $1`, phone); !strings.Contains(why, "expired") {
		t.Errorf("failed because %q", why)
	}
}

// TestOptingOutOfTexts (FR-037): a phone that texts STOP (AC-037.4) gets no
// more texts, from any company, until it texts START.
func TestOptingOutOfTexts(t *testing.T) {
	e := newEnv(t)
	office, other := e.company("Quiet Freight"), e.company("Silent Freight")
	customer := phoneNumber()
	say := func(word, outcome string) {
		t.Helper()
		var out api.SmsSimulated
		office.call(http.StatusOK, "POST", "/api/v1/sms/simulate", fields{"from": customer, "body": word}, &out)
		if out.Outcome != outcome {
			t.Errorf("%s: %+v, want %s", word, out, outcome)
		}
	}
	state := func(tracking string) string {
		return scalar[string](t, `SELECT m.status || COALESCE(': ' || m.last_error, '') FROM sms_messages m
			JOIN shipments s ON s.id = m.shipment_id WHERE s.tracking_number = $1 AND m.phone = $2`, tracking, customer)
	}

	say("Stop", "opted_out")
	for _, b := range []*browser{office, other} {
		_, tracking := b.bookFor("Addis Ababa", "Adama", "", customer)
		within(t, 10*time.Second, "the text skipped", func() bool { return state(tracking) == "skipped: recipient opted out" })
	}
	say("start", "opted_in")
	_, tracking := office.bookFor("Addis Ababa", "Adama", "", customer)
	e.received("sms", customer, tracking)
	within(t, 10*time.Second, "the text sent", func() bool { return state(tracking) == "sent" })
}
