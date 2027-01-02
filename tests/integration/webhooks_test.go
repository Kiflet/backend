//go:build integration

package integration

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	integrationsdomain "github.com/kiflet/backend/internal/modules/integrations/domain"
	"github.com/kiflet/backend/internal/platform/api"
)

// hook is one message a receiver was sent.
type hook struct {
	ID, Timestamp, Signature string
	Body                     []byte
	Type                     string
	payload                  struct {
		Type string `json:"type"`
		Data struct {
			Shipment struct {
				ID             string  `json:"id"`
				Status         apiCode `json:"status"`
				TrackingNumber string  `json:"tracking_number"`
			} `json:"shipment"`
			Event struct {
				Type   string   `json:"type"`
				From   *apiCode `json:"from_status"`
				To     *apiCode `json:"to_status"`
				Source string   `json:"source"`
				Actor  string   `json:"actor"`
				Note   string   `json:"note"`
			} `json:"event"`
			Message string `json:"message"`
		} `json:"data"`
	}
}

// receiver is a company's system: it records what it is sent and answers
// with the status set in answer.
type receiver struct {
	t      *testing.T
	srv    *httptest.Server
	got    chan hook
	answer atomic.Int32
	// says is the body of its answer, {"seen":true} unless set.
	says atomic.Value
}

func newReceiver(t *testing.T) *receiver {
	rc := &receiver{t: t, got: make(chan hook, 50)}
	rc.answer.Store(http.StatusOK)
	rc.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		h := hook{ID: r.Header.Get("webhook-id"), Timestamp: r.Header.Get("webhook-timestamp"), Signature: r.Header.Get("webhook-signature"), Body: body}
		if err := json.Unmarshal(body, &h.payload); err != nil {
			t.Errorf("a webhook that isn't JSON: %q", body)
		}
		h.Type = h.payload.Type
		rc.got <- h
		w.WriteHeader(int(rc.answer.Load()))
		says, ok := rc.says.Load().(string)
		if !ok {
			says = `{"seen":true}`
		}
		_, _ = w.Write([]byte(says))
	}))
	t.Cleanup(rc.srv.Close)
	return rc
}

// next waits for the next message.
func (rc *receiver) next(want string) hook {
	rc.t.Helper()
	select {
	case h := <-rc.got:
		if h.Type != want {
			rc.t.Fatalf("got a %s webhook, want %s: %s", h.Type, want, h.Body)
		}
		return h
	case <-time.After(15 * time.Second):
		rc.t.Fatalf("no %s webhook", want)
	}
	return hook{}
}

// quiet checks that nothing more arrives for a moment.
func (rc *receiver) quiet() {
	rc.t.Helper()
	select {
	case h := <-rc.got:
		rc.t.Errorf("an unexpected %s webhook: %s", h.Type, h.Body)
	case <-time.After(700 * time.Millisecond):
	}
}

// verify checks a message's signature as a receiver would.
func (h hook) verify(t *testing.T, secret string) {
	t.Helper()
	sec, err := strconv.ParseInt(h.Timestamp, 10, 64)
	if err != nil || time.Since(time.Unix(sec, 0)) > time.Minute {
		t.Errorf("webhook-timestamp %q", h.Timestamp)
	}
	if want := integrationsdomain.Sign(secret, h.ID, time.Unix(sec, 0), h.Body); h.Signature != want {
		t.Errorf("webhook-signature %q, want %q", h.Signature, want)
	}
}

func privateWebhooks(s *setup) { s.cfg.PrivateWebhooks = true }

const webhooksPath = "/api/v1/webhooks"

// addWebhook asks for these events to be sent to url, and returns the
// webhook's path.
func (b *browser) addWebhook(url string, events ...string) string {
	b.e.t.Helper()
	var added api.Webhook
	b.call(http.StatusCreated, "POST", webhooksPath, fields{"url": url, "events": events}, &added)
	return webhooksPath + "/" + added.Id.String()
}

// TestWebhooks (FR-047): a company's system is told as its shipments
// change, signed, and told again until it answers.
func TestWebhooks(t *testing.T) {
	e := newEnv(t, privateWebhooks)
	rc := newReceiver(t)
	office := e.company("Hooked Freight")
	driverID, driverPhone, pin := office.addDriver("Hana Girma")

	office.invalid("a webhook without events", "events", "POST", webhooksPath, fields{"url": rc.srv.URL, "events": []string{}})
	webhook := office.addWebhook(rc.srv.URL+"/hooks", integrationsdomain.ShipmentCreated, integrationsdomain.StatusChanged, integrationsdomain.Delivered, integrationsdomain.IssueReported)
	do := func(b *browser, action string) {
		t.Helper()
		b.call(http.StatusOK, "POST", webhook+action, nil, nil)
	}
	secret := read[api.WebhookSecret](office, webhook+"/secret").Secret

	// A test, on request.
	do(office, "/test")
	rc.next(integrationsdomain.Test).verify(t, secret)

	// Booked: created, with the shipment as the API sends it.
	id, tracking := office.book("Addis Ababa", "Hawassa", driverID)
	h := rc.next(integrationsdomain.ShipmentCreated)
	h.verify(t, secret)
	if s := h.payload.Data.Shipment; s.ID != id || s.TrackingNumber != tracking || s.Status.Code != "assigned" {
		t.Errorf("created: %s", h.Body)
	}
	if ev := h.payload.Data.Event; ev.Source != "dashboard" || ev.Actor != "Owner of Hooked Freight" {
		t.Errorf("created by %+v", ev)
	}

	// On the road: a status change. The driver's app is the source.
	d := e.signIn(driverPhone, pin)
	if r := d.status(clientID(), id, "in_transit"); !r.Ok {
		t.Fatalf("depart: %+v", r)
	}
	h = rc.next(integrationsdomain.StatusChanged)
	if ev := h.payload.Data.Event; code(ev.From) != "assigned" || code(ev.To) != "in_transit" || ev.Source != "app" || ev.Actor != "Hana Girma" {
		t.Errorf("departed: %s", h.Body)
	}

	// The receiver is down: the message waits to be tried again, and what
	// happened shows on the page.
	rc.answer.Store(http.StatusServiceUnavailable)
	if r := d.status(clientID(), id, "arrived"); !r.Ok {
		t.Fatalf("arrive: %+v", r)
	}
	first := rc.next(integrationsdomain.StatusChanged)
	waitFor(t, "the failed attempt recorded", func() bool {
		return scalar[int64](t, `SELECT count(*) FROM webhook_deliveries WHERE event_id = $1 AND status = 'queued' AND attempts = 1 AND response_status = 503`, first.ID) == 1
	})
	if sent := read[api.WebhookDeliveries](office, webhook+"/deliveries").Deliveries; sent[0].MessageId.String() != first.ID || sent[0].Status.Label != "Trying again" ||
		sent[0].ResponseStatus == nil || *sent[0].ResponseStatus != http.StatusServiceUnavailable || sent[0].NextAttemptAt == nil {
		t.Errorf("the failed attempt and its retry: %+v", sent[0])
	}
	rc.answer.Store(http.StatusOK)
	exec(t, `UPDATE webhook_deliveries SET next_attempt_at = now() WHERE event_id = $1`, first.ID)

	// Delivered: a status change and a delivery. The retry goes out with
	// them, under the same webhook-id and a fresh signature.
	if r := d.pod(api.SyncPOD{ShipmentId: id, RecipientName: "Meron"}); !r.Ok {
		t.Fatalf("proof: %+v", r)
	}
	seen := map[string]hook{}
	for range 3 {
		select {
		case h := <-rc.got:
			seen[h.Type+" "+code(h.payload.Data.Event.To)] = h
			h.verify(t, secret)
		case <-time.After(15 * time.Second):
			t.Fatalf("only %d of 3 webhooks: %v", len(seen), seen)
		}
	}
	if seen["shipment.status_changed arrived"].ID != first.ID {
		t.Errorf("the retry should keep its webhook-id %s: %v", first.ID, seen)
	}
	if _, ok := seen["shipment.status_changed delivered"]; !ok {
		t.Errorf("no status change to delivered: %v", seen)
	}
	if h, ok := seen["shipment.delivered delivered"]; !ok || h.payload.Data.Shipment.Status.Code != "delivered" {
		t.Errorf("no delivery: %v", seen)
	}

	// The receiver reports a problem on the confirmation page.
	customer := scalar[string](t, `SELECT customer_phone FROM shipments WHERE id = $1`, id)
	if rest, ok := strings.CutPrefix(customer, "+251"); ok {
		customer = "0" + rest // as the inbox shows it
	}
	asked := e.received("sms", customer, "Confirm receipt").Body
	e.browser().call(http.StatusOK, "POST", confirmPath(t, asked), fields{"answer": "problem", "note": "Two bags torn"}, nil)
	h = rc.next(integrationsdomain.IssueReported)
	if ev := h.payload.Data.Event; ev.Type != "customer_issue" || ev.Note != "Two bags torn" || ev.Source != "customer" {
		t.Errorf("issue: %s", h.Body)
	}

	// Paused, messages wait; resumed, they go.
	do(office, "/pause")
	_, other := office.book("Addis Ababa", "Adama", "")
	rc.quiet()
	do(office, "/resume")
	if h := rc.next(integrationsdomain.ShipmentCreated); h.payload.Data.Shipment.TrackingNumber != other {
		t.Errorf("after resuming: %s", h.Body)
	}

	// Sent again on request, under the same webhook-id.
	delivered := scalar[string](t, `SELECT id::text FROM webhook_deliveries WHERE event_id = $1`, first.ID)
	do(office, "/deliveries/"+delivered+"/resend")
	if h := rc.next(integrationsdomain.StatusChanged); h.ID != first.ID {
		t.Errorf("resent with webhook-id %s, want %s", h.ID, first.ID)
	}

	// A new secret signs what follows.
	do(office, "/secret")
	newSecret := read[api.WebhookSecret](office, webhook+"/secret").Secret
	if newSecret == secret {
		t.Fatal("the secret should change")
	}
	do(office, "/test")
	rc.next(integrationsdomain.Test).verify(t, newSecret)

	// Only the events asked for.
	office.call(http.StatusOK, "PATCH", webhook, fields{"events": []string{integrationsdomain.Delivered}}, nil)
	office.book("Addis Ababa", "Adama", "")
	rc.quiet()

	// Another company can neither see it nor use it.
	rival := e.company("Rival Freight")
	rival.refused("another company's webhook", http.StatusNotFound, "not_found", "GET", webhook, nil, nil)
	rival.refused("testing another company's webhook", http.StatusNotFound, "not_found", "POST", webhook+"/test", nil, nil)
	rival.refused("removing another company's webhook", http.StatusNotFound, "not_found", "DELETE", webhook, nil, nil)
	rc.quiet()

	// The audit log, and removing it.
	office.audited("Added a webhook", "Gave a webhook a new secret")
	office.call(http.StatusOK, "DELETE", webhook, nil, nil)
	if n := scalar[int64](t, `SELECT count(*) FROM webhook_deliveries d JOIN webhook_endpoints w ON w.id = d.endpoint_id WHERE w.url = $1`, rc.srv.URL+"/hooks"); n != 0 {
		t.Errorf("%d messages left after removing the webhook", n)
	}
	office.book("Addis Ababa", "Adama", "")
	rc.quiet()
}

// TestWebhookAnswersThatArentText (FR-047): what a receiver answers is kept without what
// the database refuses as text, so that how the message went is known, and one that
// arrived isn't sent again.
func TestWebhookAnswersThatArentText(t *testing.T) {
	e := newEnv(t, privateWebhooks)
	rc := newReceiver(t)
	office := e.company("Old System Freight")
	webhook := office.addWebhook(rc.srv.URL, integrationsdomain.ShipmentCreated)
	for status, want := range map[int32]string{http.StatusOK: "delivered", http.StatusBadGateway: "retrying"} {
		rc.answer.Store(status)
		rc.says.Store("o\x00k\x00\xff")
		office.call(http.StatusOK, "POST", webhook+"/test", nil, nil)
		rc.next(integrationsdomain.Test)
		waitFor(t, "the answer recorded", func() bool {
			sent := read[api.WebhookDeliveries](office, webhook+"/deliveries").Deliveries[0]
			return sent.Status.Code == want && orEmpty(sent.ResponseBody) == "ok"
		})
	}
}

// TestWebhooksStayOnTheInternet (FR-047): in production, a webhook can't
// point at the server's own network, by address or by a name that leads
// there.
func TestWebhooksStayOnTheInternet(t *testing.T) {
	e := newEnv(t)
	office := e.company("Curious Freight")
	for _, u := range []string{"http://example.com/hooks", "https://127.0.0.1/hooks", "https://localhost:5434/", "https://169.254.169.254/latest/meta-data"} {
		office.invalid(u, "url", "POST", webhooksPath, fields{"url": u, "events": []string{integrationsdomain.ShipmentCreated}})
	}
}

// waitFor polls until ok, for work the app does in the background.
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
