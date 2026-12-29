package http

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/notify/domain"
	"github.com/kiflet/backend/internal/platform/api"
)

var (
	now     = time.Date(2026, time.November, 19, 15, 0, 0, 0, time.FixedZone("EAT", 3*60*60))
	company = uuid.New()
	load    = uuid.New()
	person  = uuid.New()
	session = uuid.New()
)

// played is the use cases, played: it answers with what it is given and
// remembers what it was asked.
type played struct {
	texts  []domain.LoggedText
	did    notify.Handled
	change bool
	fails  error

	asked        uuid.UUID // the company
	page, length int
	received     []notify.ReceivedText
	reported     []notify.TextReport
	phones       []notify.Phone
}

func (p *played) Log(_ context.Context, tenantID uuid.UUID, page, length int) ([]domain.LoggedText, int, error) {
	p.asked, p.page, p.length = tenantID, page, length
	return p.texts, 70, p.fails
}

func (p *played) Receive(_ context.Context, in notify.ReceivedText) (notify.Handled, error) {
	p.received = append(p.received, in)
	return p.did, p.fails
}

func (p *played) Report(_ context.Context, r notify.TextReport) (bool, error) {
	p.reported = append(p.reported, r)
	return p.change, p.fails
}

func (p *played) Register(_ context.Context, phone notify.Phone) error {
	p.phones = append(p.phones, phone)
	return p.fails
}

func quiet() *slog.Logger { return slog.New(slog.DiscardHandler) }

// call sends an operation a request from someone of the company.
func (p *played) call(t *testing.T, standIn bool, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	ops := apihttp.Operations(struct {
		apihttp.NotMoved
		*Handler
	}{Handler: New(Deps{Log: p, Inbox: p, Phones: p, Number: "6060", StandIn: standIn})}, apihttp.NewErrors(quiet()))
	r := chi.NewRouter()
	r.With(apihttp.ReadablePages).Get("/sms", ops.ListSms)
	r.Post("/sms/simulate", ops.SimulateSms)
	r.Post("/driver/push-token", ops.RegisterPushToken)

	ctx := identity.WithPrincipal(t.Context(), &identity.Principal{TenantID: company, UserID: person, SessionID: session, Role: "admin"})
	req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestListSms(t *testing.T) {
	p := &played{texts: []domain.LoggedText{
		{
			ID: uuid.New(), Phone: "0911223344", Body: new("On its way"), State: "delivered", Tries: 1, Parts: 2,
			At: now, DeliveredAt: &now, ShipmentID: &load, TrackingNumber: "ET-20261119-7K3M9QX2PA",
		},
		{ID: uuid.New(), Incoming: true, Phone: "0911223344", State: "received", At: now, Error: new("why")},
	}}
	w := p.call(t, true, "GET", "/sms?page=2&per_page=30", "")
	var got api.SmsLog
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if p.asked != company || p.page != 2 || p.length != 30 {
		t.Errorf("asked for page %d of %d of %s", p.page, p.length, p.asked)
	}
	if got.Total != 70 || got.Page != 2 || got.PerPage != 30 || !got.CanSimulate || got.Number == nil ||
		*got.Number != "6060" || len(got.ReportCodes) != 5 || len(got.Messages) != 2 {
		t.Fatalf("the page: %+v", got)
	}
	sent, received := got.Messages[0], got.Messages[1]
	if strings.Contains(sent.Phone, "223") || sent.Status.Label != "Delivered" || sent.Shipment == nil ||
		sent.Shipment.Id != load || !strings.Contains(w.Body.String(), `"delivered_at":"2026-11-19T12:00:00Z"`) {
		t.Errorf("a text sent: %+v", sent)
	}
	if !received.Incoming || received.Shipment != nil || received.DeliveredAt != nil || received.Body != nil {
		t.Errorf("a text received: %+v", received)
	}

	p.fails = errors.New("the database is down")
	if w := p.call(t, true, "GET", "/sms", ""); w.Code != http.StatusInternalServerError {
		t.Errorf("a fault: %d %s", w.Code, w.Body)
	}
}

func TestSimulateSms(t *testing.T) {
	const body = `{"from":"0911223344","body":"ET 7K3M 1"}`
	p := &played{did: notify.Handled{Outcome: "recorded", Detail: "Done.", Reply: "Thank you."}}
	if w := p.call(t, true, "POST", "/sms/simulate", body); w.Code != http.StatusOK ||
		strings.TrimSpace(w.Body.String()) != `{"detail":"Done.","outcome":"recorded","reply":"Thank you."}` {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if len(p.received) != 1 || p.received[0] != (notify.ReceivedText{From: "0911223344", Body: "ET 7K3M 1"}) {
		t.Errorf("received %+v", p.received)
	}
	if w := p.call(t, false, "POST", "/sms/simulate", body); w.Code != http.StatusNotFound || len(p.received) != 1 {
		t.Errorf("where texts are really sent: %d %s", w.Code, w.Body)
	}
	p.fails = errors.New("the database is down")
	if w := p.call(t, true, "POST", "/sms/simulate", body); w.Code != http.StatusInternalServerError {
		t.Errorf("a fault: %d %s", w.Code, w.Body)
	}
}

// providerCall is a call of the SMS provider.
type providerCall struct {
	secret  string // the deployment's
	really  bool   // texts are really sent
	query   string
	kind    string // JSON unless it says
	headers map[string]string
	body    string
}

func (p *played) called(t *testing.T, c providerCall, by func(*Callbacks) http.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	callbacks := NewCallbacks(CallbacksDeps{Reports: p, Inbox: p, Secret: c.secret, StandIn: !c.really, Log: quiet()})
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/sms"+c.query, strings.NewReader(c.body))
	req.Header.Set("Content-Type", c.kind)
	if c.kind == "" {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	by(callbacks)(w, req)
	return w
}

const form = "application/x-www-form-urlencoded"

func TestReceived(t *testing.T) {
	text := notify.ReceivedText{From: "0911223344", Body: "HELP", MessageID: "M1"}
	const said = `{"Phone":"0911223344","message":"HELP","message_id":"M1"}`
	for name, tt := range map[string]struct {
		call providerCall
		code int
		want []notify.ReceivedText
		says string
	}{
		"JSON":   {providerCall{body: said}, http.StatusOK, []notify.ReceivedText{text}, `"outcome":"replied"`},
		"a form": {providerCall{kind: form, body: "MSISDN=0911223344&text=HELP&id=M1"}, http.StatusOK, []notify.ReceivedText{text}, `"ok":true`},
		"named in camel case": {
			providerCall{body: `{"from":"0911223344","text":"HELP","messageId":"M1"}`}, http.StatusOK, []notify.ReceivedText{text}, `"ok":true`,
		},
		"named MessageSid": {
			providerCall{kind: form, body: "From=0911223344&Body=HELP&MessageSid=M1"}, http.StatusOK, []notify.ReceivedText{text}, `"ok":true`,
		},
		"a number for a name": {
			providerCall{body: `{"from":"0911223344","body":"HELP","id":90071992547409931,"parts":[1]}`}, http.StatusOK,
			[]notify.ReceivedText{{From: "0911223344", Body: "HELP", MessageID: "90071992547409931"}}, `"ok":true`,
		},
		"from who reads XML": {
			providerCall{body: said, headers: map[string]string{"Accept": "text/xml"}}, http.StatusOK,
			[]notify.ReceivedText{text}, "<Response></Response>",
		},
		"with the secret": {
			providerCall{secret: "s", really: true, body: said, headers: map[string]string{"X-Webhook-Secret": "s"}},
			http.StatusOK, []notify.ReceivedText{text}, `"ok":true`,
		},
		"with it in the address": {
			providerCall{secret: "s", query: "?secret=s", body: said}, http.StatusOK, []notify.ReceivedText{text}, `"ok":true`,
		},
		"with another": {providerCall{secret: "s", query: "?secret=x", body: said}, http.StatusUnauthorized, nil, "Bad webhook secret."},
		"with none":    {providerCall{secret: "s", body: said}, http.StatusUnauthorized, nil, "unauthorized"},
		"where none is set and texts are really sent": {providerCall{really: true, body: said}, http.StatusNotFound, nil, "404"},
		"not JSON":       {providerCall{body: "{"}, http.StatusBadRequest, nil, "Bad JSON."},
		"not a form":     {providerCall{kind: form, body: "%zz"}, http.StatusBadRequest, nil, "Bad form body."},
		"from no one":    {providerCall{body: `{"body":"HELP"}`}, http.StatusBadRequest, nil, "from and body are required."},
		"nothing to say": {providerCall{body: `{"from":"0911223344"}`}, http.StatusBadRequest, nil, "validation_error"},
	} {
		t.Run(name, func(t *testing.T) {
			p := &played{did: notify.Handled{Outcome: "replied"}}
			w := p.called(t, tt.call, func(c *Callbacks) http.HandlerFunc { return c.Received })
			if w.Code != tt.code || !strings.Contains(w.Body.String(), tt.says) {
				t.Errorf("%d %s, want %d %s", w.Code, w.Body, tt.code, tt.says)
			}
			if len(p.received) != len(tt.want) || len(tt.want) > 0 && p.received[0] != tt.want[0] {
				t.Errorf("received %+v, want %+v", p.received, tt.want)
			}
		})
	}
	p := &played{fails: errors.New("the database is down")}
	if w := p.called(t, providerCall{body: said}, func(c *Callbacks) http.HandlerFunc { return c.Received }); w.Code != http.StatusInternalServerError {
		t.Errorf("a fault: %d %s", w.Code, w.Body)
	}
}

func TestReported(t *testing.T) {
	for name, tt := range map[string]struct {
		body string
		code int
		want []notify.TextReport
	}{
		"delivered": {
			`{"messageId":"M1","status":"delivered","done_at":"2026-11-19T15:00:00+03:00"}`, http.StatusOK,
			[]notify.TextReport{{MessageID: "M1", Status: "delivered", At: now}},
		},
		"undelivered, with a time that can't be read": {
			`{"MessageSid":"M1","MessageStatus":"failed","reason":"phone off","timestamp":"noon"}`, http.StatusOK,
			[]notify.TextReport{{MessageID: "M1", Status: "failed", Detail: "phone off"}},
		},
		"of no text":   {`{"status":"delivered"}`, http.StatusBadRequest, nil},
		"of no change": {`{"id":"M1"}`, http.StatusBadRequest, nil},
		"unreadable":   {`[]`, http.StatusBadRequest, nil},
	} {
		t.Run(name, func(t *testing.T) {
			p := &played{change: true}
			w := p.called(t, providerCall{body: tt.body}, func(c *Callbacks) http.HandlerFunc { return c.Reported })
			if w.Code != tt.code || (tt.code == http.StatusOK) != strings.Contains(w.Body.String(), `"updated":true`) {
				t.Errorf("%d %s, want %d", w.Code, w.Body, tt.code)
			}
			if len(p.reported) != len(tt.want) {
				t.Fatalf("reported %+v, want %+v", p.reported, tt.want)
			}
			for i, want := range tt.want {
				got := p.reported[i]
				if !got.At.Equal(want.At) {
					t.Errorf("at %v, want %v", got.At, want.At)
				}
				got.At = want.At
				if got != want {
					t.Errorf("reported %+v, want %+v", got, want)
				}
			}
		})
	}
	p := &played{fails: errors.New("the database is down")}
	w := p.called(t, providerCall{body: `{"id":"M1","status":"delivered"}`}, func(c *Callbacks) http.HandlerFunc { return c.Reported })
	if w.Code != http.StatusInternalServerError {
		t.Errorf("a fault: %d %s", w.Code, w.Body)
	}
}

func TestRegisterPushToken(t *testing.T) {
	const body = `{"token":"ExponentPushToken[a]","platform":"android","device_id":"phone"}`
	p := &played{}
	w := p.call(t, false, http.MethodPost, "/driver/push-token", body)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"ok":true}` {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	want := notify.Phone{ //nolint:gosec // not a credential
		TenantID: company, DriverID: person, SessionID: session, DeviceID: "phone", Platform: "android",
		Token: "ExponentPushToken[a]",
	}
	if len(p.phones) != 1 || p.phones[0] != want {
		t.Errorf("registered %+v, want %+v", p.phones, want)
	}
	p.fails = errors.New("the database is down")
	if w := p.call(t, false, http.MethodPost, "/driver/push-token", body); w.Code != http.StatusInternalServerError {
		t.Errorf("when the database is down: %d %s", w.Code, w.Body)
	}
}
