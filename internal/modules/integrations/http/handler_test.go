package http

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/integrations/app"
	"github.com/kiflet/backend/internal/modules/integrations/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/idempotency"
	"github.com/kiflet/backend/internal/platform/versions"
)

var (
	addis   = time.FixedZone("EAT", 3*60*60)
	now     = time.Date(2026, 12, 30, 12, 0, 0, 0, addis)
	inUTC   = now.UTC()
	almaz   = identity.Actor{TenantID: uuid.New(), UserID: uuid.New(), Name: "Almaz", Role: "admin"}
	errDown = errors.New("the connection was lost")
)

// played plays the use cases: it answers with what it is given, and keeps what it is told.
type played struct {
	keys     []domain.Key
	webhooks []domain.Listed
	page     app.MessagesPage
	fails    map[string]error
	once     apihttp.Replays

	name    string
	url     string
	events  []string
	change  app.Change
	asked   []int
	did     []string
	about   []uuid.UUID
	created uuid.UUID
}

// of notes what was asked, and is the error that it ends in, when it is for this company.
func (p *played) of(tenantID uuid.UUID, what string, about ...uuid.UUID) error {
	p.did, p.about = append(p.did, what), append(p.about, about...)
	if tenantID != almaz.TenantID {
		return errors.New("another company's")
	}
	return p.fails[what]
}

// playedKeys, playedWebhooks and playedMessages are its three sides.
type (
	playedKeys     struct{ *played }
	playedWebhooks struct{ *played }
	playedMessages struct{ *played }
)

func (p playedKeys) List(_ context.Context, tenantID uuid.UUID) ([]domain.Key, error) {
	return p.keys, p.of(tenantID, "keys")
}

func (p playedKeys) Create(_ context.Context, by identity.Actor, name string) (string, domain.Key, error) {
	p.name = name
	return "kf_secret", p.keys[0], p.of(by.TenantID, "create key")
}

func (p playedKeys) Revoke(_ context.Context, by identity.Actor, id uuid.UUID) error {
	return p.of(by.TenantID, "revoke", id)
}

func (p playedWebhooks) List(_ context.Context, tenantID uuid.UUID) ([]domain.Listed, error) {
	return p.webhooks, p.of(tenantID, "webhooks")
}

func (p playedWebhooks) Get(_ context.Context, tenantID, id uuid.UUID) (domain.Webhook, error) {
	return p.webhooks[0].Webhook, p.of(tenantID, "webhook", id)
}

func (p playedWebhooks) Create(
	_ context.Context, by identity.Actor, url string, events []string,
) (uuid.UUID, error) {
	p.url, p.events = url, events
	return p.created, p.of(by.TenantID, "create webhook")
}

func (p playedWebhooks) Update(
	_ context.Context, by identity.Actor, id uuid.UUID, expected versions.Expected, c app.Change,
) error {
	p.change = c
	if err := p.of(by.TenantID, "update", id); err != nil {
		return err
	}
	return expected.Check(p.webhooks[0].Version)
}

func (p playedWebhooks) Pause(_ context.Context, by identity.Actor, id uuid.UUID) error {
	return p.of(by.TenantID, "pause", id)
}

func (p playedWebhooks) Resume(_ context.Context, by identity.Actor, id uuid.UUID) error {
	return p.of(by.TenantID, "resume", id)
}

func (p playedWebhooks) RollSecret(_ context.Context, by identity.Actor, id uuid.UUID) (string, error) {
	return "whsec_new", p.of(by.TenantID, "roll", id)
}

func (p playedWebhooks) Delete(_ context.Context, by identity.Actor, id uuid.UUID) error {
	return p.of(by.TenantID, "delete", id)
}

func (p playedMessages) Messages(
	_ context.Context, tenantID, id uuid.UUID, page, length int,
) (app.MessagesPage, error) {
	p.asked = []int{page, length}
	return p.page, p.of(tenantID, "messages", id)
}

func (p playedMessages) SendTest(_ context.Context, by identity.Actor, id uuid.UUID) error {
	return p.of(by.TenantID, "test", id)
}

func (p playedMessages) SendAgain(_ context.Context, by identity.Actor, id, message uuid.UUID) error {
	return p.of(by.TenantID, "again", id, message)
}

// newPlayed has a key and a webhook.
func newPlayed() *played {
	id := uuid.New()
	return &played{
		keys: []domain.Key{{ID: uuid.New(), Name: "Warehouse", Prefix: "kf_abcdef", CreatedAt: now, LastUsedAt: &now}},
		webhooks: []domain.Listed{{
			Webhook: domain.Webhook{
				ID: id, URL: "https://erp.example.com/hooks", Events: []string{domain.Delivered}, Secret: "whsec_old",
				Active: true, Version: 3, CreatedAt: now,
			},
			LastDeliveredAt: &now, FailedThisWeek: 2,
		}},
		created: id, fails: map[string]error{},
	}
}

// ask is the answer to "METHOD /path".
func (p *played) ask(request, body string, headers ...string) *httptest.ResponseRecorder {
	h := New(Deps{
		Keys: playedKeys{p}, Webhooks: playedWebhooks{p}, Messages: playedMessages{p}, Site: "https://kiflet.example",
	})
	ops := apihttp.Operations(struct {
		apihttp.NotMoved
		*Handler
	}{Handler: h}, apihttp.NewErrors(slog.New(slog.DiscardHandler)))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api-keys", ops.ListApiKeys)
	mux.HandleFunc("POST /api-keys", p.once.Once(ops.CreateApiKey))
	mux.HandleFunc("POST /api-keys/{id}/revoke", ops.RevokeApiKey)
	mux.HandleFunc("GET /webhooks", ops.ListWebhooks)
	mux.HandleFunc("POST /webhooks", ops.CreateWebhook)
	mux.HandleFunc("GET /webhooks/{id}", ops.GetWebhook)
	mux.HandleFunc("PATCH /webhooks/{id}", ops.UpdateWebhook)
	mux.HandleFunc("DELETE /webhooks/{id}", ops.DeleteWebhook)
	mux.HandleFunc("GET /webhooks/{id}/secret", ops.GetWebhookSecret)
	mux.HandleFunc("POST /webhooks/{id}/secret", ops.RollWebhookSecret)
	mux.HandleFunc("POST /webhooks/{id}/test", ops.TestWebhook)
	mux.HandleFunc("POST /webhooks/{id}/pause", ops.PauseWebhook)
	mux.HandleFunc("POST /webhooks/{id}/resume", ops.ResumeWebhook)
	mux.HandleFunc("GET /webhooks/{id}/deliveries", ops.ListWebhookDeliveries)
	mux.HandleFunc("POST /webhooks/{id}/deliveries/{delivery}/resend", ops.ResendWebhookDelivery)
	method, path, _ := strings.Cut(request, " ")
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	for h := range slices.Chunk(headers, 2) {
		r.Header.Set(h[0], h[1])
	}
	ctx := identity.WithPrincipal(r.Context(), &identity.Principal{TenantID: almaz.TenantID, Role: almaz.Role})
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r.WithContext(identity.WithActor(ctx, almaz)))
	return w
}

// read is an answer's body, of a status.
func read[T any](t *testing.T, w *httptest.ResponseRecorder, status int) (out T) {
	t.Helper()
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != status {
		t.Fatalf("status %d, want %d, %v: %s", w.Code, status, err, w.Body)
	}
	return out
}

func TestKeys(t *testing.T) {
	p := newPlayed()
	works := api.ApiKey{
		Id: p.keys[0].ID, Name: "Warehouse", Prefix: "kf_abcdef", CreatedAt: inUTC, LastUsedAt: &inUTC,
		Actions: []string{"revoke"},
	}
	revoked := p.keys[0]
	revoked.RevokedAt = &now
	gone := works
	gone.RevokedAt, gone.Actions = &inUTC, []string{}
	p.keys = append(p.keys, revoked)
	if got, want := read[api.ApiKeys](t, p.ask("GET /api-keys", ""), 200), (api.ApiKeys{
		Keys: []api.ApiKey{works, gone}, Most: 10,
		BaseUrl: "https://kiflet.example/api/v1", SpecificationUrl: "https://kiflet.example/api/v1/openapi.json",
	}); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}

	w := p.ask("POST /api-keys", `{"name":"Warehouse"}`)
	if got, want := read[api.ApiKeyMade](t, w, 201), (api.ApiKeyMade{ApiKey: works, Secret: new("kf_secret")}); !reflect.DeepEqual(got, want) ||
		p.name != "Warehouse" {
		t.Errorf("made %+v from %q", got, p.name)
	}

	if ok := read[api.OKJSONResponse](t, p.ask("POST /api-keys/"+works.Id.String()+"/revoke", ""), 200); !ok.Ok ||
		!slices.Equal(p.about, []uuid.UUID{works.Id}) {
		t.Errorf("revoked %v", p.about)
	}
}

// firstAnswers keeps the first answer to a request sent with an Idempotency-Key.
type firstAnswers struct{ kept *idempotency.Response }

func (f *firstAnswers) Begin(context.Context, idempotency.Request) (*idempotency.Response, error) {
	return f.kept, nil
}

func (f *firstAnswers) Finish(_ context.Context, _ idempotency.Request, a idempotency.Response) error {
	f.kept = &a
	return nil
}

func (f *firstAnswers) Release(context.Context, idempotency.Request) error { return nil }

// TestKeyIsShownOnce: when the request is sent again, the answer is without the key.
func TestKeyIsShownOnce(t *testing.T) {
	p := newPlayed()
	p.once = apihttp.NewReplays(&firstAnswers{}, slog.New(slog.DiscardHandler))
	ask := func() api.ApiKeyMade {
		return read[api.ApiKeyMade](t, p.ask("POST /api-keys", `{"name":"Warehouse"}`, "Idempotency-Key", "one"), 201)
	}
	if first := ask(); first.Secret == nil || *first.Secret != "kf_secret" {
		t.Errorf("first %+v", first)
	}
	if again := ask(); again.Secret != nil || again.ApiKey.Id != p.keys[0].ID || len(p.did) != 1 {
		t.Errorf("then %+v; did %v", again, p.did)
	}
}

func (p *played) erp() api.Webhook {
	return api.Webhook{
		Id: p.webhooks[0].ID, Url: "https://erp.example.com/hooks", Active: true, CreatedAt: inUTC, LastDeliveredAt: &inUTC,
		FailedThisWeek: 2, Actions: []string{"edit", "test", "pause", "delete"},
		Events: []api.CodeLabel{{Code: "shipment.delivered", Label: "A shipment is delivered"}},
	}
}

func TestWebhooks(t *testing.T) {
	p := newPlayed()
	paused := p.webhooks[0]
	paused.Active, paused.LastDeliveredAt = false, nil
	p.webhooks = append(p.webhooks, paused)
	off := p.erp()
	off.Active, off.LastDeliveredAt, off.Actions = false, nil, []string{"edit", "test", "resume", "delete"}
	got := read[api.Webhooks](t, p.ask("GET /webhooks", ""), 200)
	if !reflect.DeepEqual(got.Webhooks, []api.Webhook{p.erp(), off}) || got.Most != 5 || len(got.Events) != 4 ||
		got.Events[0].Code != "shipment.created" {
		t.Errorf("%+v", got)
	}

	path := "/webhooks/" + p.created.String()
	for request, status := range map[string]int{"GET " + path: 200, "PATCH " + path: 200, "POST /webhooks": 201} {
		w := p.ask(request, `{"url":"https://erp.example.com/v2","events":["shipment.created"]}`, "If-Match", `"3"`)
		if got := read[api.Webhook](t, w, status); !reflect.DeepEqual(got, p.erp()) || w.Header().Get("ETag") != `"3"` {
			t.Errorf("%s: %+v, ETag %s", request, got, w.Header().Get("ETag"))
		}
	}
	if moved, events := "https://erp.example.com/v2", []string{"shipment.created"}; p.url != moved ||
		!slices.Equal(p.events, events) || !reflect.DeepEqual(p.change, app.Change{URL: &moved, Events: &events}) {
		t.Errorf("created %s %v, changed %+v", p.url, p.events, p.change)
	}
	read[api.Webhook](t, p.ask("PATCH "+path, `{}`), 200)
	if p.change != (app.Change{}) {
		t.Errorf("changed %+v", p.change)
	}

	w := p.ask("PATCH "+path, `{}`, "If-Match", `"2"`)
	refused := read[struct {
		Current api.Webhook
		Error   struct{ Code string }
	}](t, w, 412)
	if !reflect.DeepEqual(refused.Current, p.erp()) || refused.Error.Code != "version_mismatch" ||
		w.Header().Get("ETag") != `"3"` {
		t.Errorf("from an older copy: %s", w.Body)
	}

	if s := read[api.WebhookSecret](t, p.ask("GET "+path+"/secret", ""), 200); s.Secret != "whsec_old" {
		t.Errorf("secret %+v", s)
	}
	if s := read[api.WebhookSecret](t, p.ask("POST "+path+"/secret", ""), 200); s.Secret != "whsec_new" {
		t.Errorf("new secret %+v", s)
	}
}

// TestDone: what has nothing to say but that it is done.
func TestDone(t *testing.T) {
	id, message := uuid.New(), uuid.New()
	path := "/webhooks/" + id.String()
	for request, did := range map[string]string{
		"DELETE " + path: "delete", "POST " + path + "/pause": "pause", "POST " + path + "/resume": "resume",
		"POST " + path + "/test": "test", "POST " + path + "/deliveries/" + message.String() + "/resend": "again",
	} {
		p := newPlayed()
		if ok := read[api.OKJSONResponse](t, p.ask(request, ""), 200); !ok.Ok || !slices.Equal(p.did, []string{did}) || p.about[0] != id {
			t.Errorf("%s did %v to %v", request, p.did, p.about)
		}
		if did == "again" && p.about[1] != message {
			t.Errorf("sent %v again", p.about[1])
		}
	}
}

func TestMessages(t *testing.T) {
	p := newPlayed()
	load := domain.Load{ID: uuid.New(), TrackingNumber: "KF-1"}
	p.page = app.MessagesPage{More: true, Messages: []domain.Message{
		{
			ID: uuid.New(), EventID: uuid.New(), Event: domain.Delivered, State: domain.Retrying, At: now, Load: &load,
			Payload: []byte(`{"type":"shipment.delivered"}`), Attempts: 2, NextAttemptAt: &now, Status: new(int32(503)),
			Response: new("busy"), TookMs: new(int32(12)), Error: new("The receiver answered 503 Service Unavailable."),
		},
		{Event: domain.Test, State: domain.Sent, At: now, Attempts: 1, Payload: []byte(`{}`)},
	}}
	path := "/webhooks/" + p.created.String() + "/deliveries"
	got := read[api.WebhookDeliveries](t, p.ask("GET "+path+"?page=2&per_page=10", ""), 200)
	if !slices.Equal(p.asked, []int{2, 10}) || got.Page != 2 || got.PerPage != 10 || !got.More {
		t.Errorf("asked for %v: page %d of %d, more: %v", p.asked, got.Page, got.PerPage, got.More)
	}
	m := p.page.Messages[0]
	want := []api.WebhookDelivery{
		{
			Id: m.ID, MessageId: m.EventID, Event: api.CodeLabel{Code: "shipment.delivered", Label: "A shipment is delivered"}, At: inUTC,
			Status:   api.CodeLabel{Code: "retrying", Label: "Trying again"},
			Shipment: &api.ShipmentRef{Id: load.ID, TrackingNumber: "KF-1"}, Attempts: 2, NextAttemptAt: &inUTC,
			ResponseStatus: new(503), ResponseBody: new("busy"), TookMs: new(12), Error: m.Error,
			Payload: map[string]any{"type": "shipment.delivered"}, Actions: []string{},
		},
		{
			Event: api.CodeLabel{Code: "test", Label: "A test"}, At: inUTC, Attempts: 1, Payload: map[string]any{},
			Status: api.CodeLabel{Code: "delivered", Label: "Delivered"}, Actions: []string{"resend"},
		},
	}
	if !reflect.DeepEqual(got.Deliveries, want) {
		t.Errorf("got  %+v\nwant %+v", got.Deliveries, want)
	}

	read[api.WebhookDeliveries](t, p.ask("GET "+path, ""), 200)
	if !slices.Equal(p.asked, []int{1, 50}) {
		t.Errorf("asked for nothing in particular: %v", p.asked)
	}
	p.page.Messages[0].Payload = []byte(`half`)
	if w := p.ask("GET "+path, ""); w.Code != http.StatusInternalServerError {
		t.Errorf("what isn't JSON is answered %d", w.Code)
	}
}

func TestFailures(t *testing.T) {
	path := "/webhooks/" + uuid.NewString()
	for request, what := range map[string]string{
		"GET /api-keys": "keys", "POST /api-keys": "create key", "POST /api-keys/" + uuid.NewString() + "/revoke": "revoke",
		"GET /webhooks": "webhooks", "POST /webhooks": "create webhook", "GET " + path: "webhooks",
		"PATCH " + path: "update", "DELETE " + path: "delete", "GET " + path + "/secret": "webhook",
		"POST " + path + "/secret": "roll", "POST " + path + "/test": "test", "POST " + path + "/pause": "pause",
		"POST " + path + "/resume": "resume", "GET " + path + "/deliveries": "messages",
		"POST " + path + "/deliveries/" + uuid.NewString() + "/resend": "again",
	} {
		for fails, status := range map[error]int{errDown: 500, domain.ErrNoWebhook: 404} {
			p := newPlayed()
			p.fails[what] = fails
			if w := p.ask(request, `{"name":"","url":"","events":[]}`); w.Code != status {
				t.Errorf("%s is answered %d when %v: %s", request, w.Code, fails, w.Body)
			}
		}
	}
	// The change is made, or refused, and then the webhook can't be read.
	for request, tag := range map[string]string{"POST /webhooks": "", "PATCH " + path: `"3"`, "PATCH  " + path: `"2"`} {
		p := newPlayed()
		p.created = uuid.New()
		if w := p.ask(strings.Replace(request, "  ", " ", 1), `{"url":"","events":[]}`, "If-Match", tag); w.Code != 404 {
			t.Errorf("%s is answered %d: %s", request, w.Code, w.Body)
		}
	}
}
