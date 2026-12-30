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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/alerts/app"
	"github.com/kiflet/backend/internal/modules/alerts/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/versions"
)

var (
	now     = time.Date(2026, 12, 30, 12, 0, 0, 0, time.FixedZone("EAT", 3*60*60))
	almaz   = identity.Actor{TenantID: uuid.New(), UserID: uuid.New(), Name: "Almaz", Role: "admin"}
	errDown = errors.New("the connection was lost")
)

// played plays the use cases: it answers with what it is given, and keeps what it is told.
type played struct {
	page    app.Page
	rules   domain.Rules
	version int32
	people  []domain.Recipient
	emailed []string
	fails   map[string]error

	asked    app.Asked
	seen     bool
	resolved map[uuid.UUID]string
	changes  []domain.RecipientChange
}

// of is the error that a use case ends in, when it is for this company.
func (p *played) of(tenantID uuid.UUID, what string) error {
	if tenantID != almaz.TenantID {
		return errors.New("another company's")
	}
	return p.fails[what]
}

func (p *played) Page(_ context.Context, tenantID uuid.UUID, asked app.Asked) (app.Page, error) {
	p.asked = asked
	return p.page, p.of(tenantID, "Page")
}

func (p *played) Open(_ context.Context, tenantID uuid.UUID, most int) ([]domain.Listed, int, error) {
	return []domain.Listed{{ID: almaz.UserID, Type: domain.DriverLimitNear, Message: "Of the newest " + strconv.Itoa(most)}}, 9, p.of(tenantID, "Open")
}

func (p *played) MarkSeen(_ context.Context, by identity.Actor) error {
	p.seen = by == almaz
	return p.of(by.TenantID, "MarkSeen")
}

func (p *played) Resolve(_ context.Context, by identity.Actor, id uuid.UUID, note string) error {
	p.resolved = map[uuid.UUID]string{id: note}
	return p.of(by.TenantID, "Resolve")
}

func (p *played) Rules(_ context.Context, tenantID uuid.UUID) (domain.Rules, int32, error) {
	return p.rules, p.version, p.of(tenantID, "Rules")
}

func (p *played) SetRules(_ context.Context, by identity.Actor, expected versions.Expected, to domain.Rules) error {
	if err := expected.Check(p.version); err != nil {
		return err
	}
	if err := p.of(by.TenantID, "SetRules"); err != nil {
		return err
	}
	p.rules, p.version = to, p.version+1
	return nil
}

func (p *played) Recipients(_ context.Context, tenantID uuid.UUID) ([]domain.Recipient, error) {
	return p.people, p.of(tenantID, "Recipients")
}

func (p *played) SetRecipients(_ context.Context, by identity.Actor, changes []domain.RecipientChange) error {
	p.changes = changes
	return p.of(by.TenantID, "SetRecipients")
}

func (p *played) Emailed(_ context.Context, by identity.Actor) ([]string, error) {
	return p.emailed, p.of(by.TenantID, "Emailed")
}

func (p *played) SetEmailed(_ context.Context, by identity.Actor, types []string) ([]string, error) {
	p.emailed = types
	return types, p.of(by.TenantID, "SetEmailed")
}

// ask is the answer to a request of someone with this role, "METHOD /path".
func (p *played) ask(role, request, body string, headers ...string) *httptest.ResponseRecorder {
	ops := apihttp.Operations(struct {
		apihttp.NotMoved
		*Handler
	}{Handler: New(p, p)}, apihttp.NewErrors(slog.New(slog.DiscardHandler)))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /alerts", ops.ListAlerts)
	mux.HandleFunc("POST /alerts/read", ops.MarkAlertsRead)
	mux.HandleFunc("POST /alerts/{id}/resolve", ops.ResolveAlert)
	mux.HandleFunc("GET /alert-rules", ops.GetAlertRules)
	mux.HandleFunc("PUT /alert-rules", ops.SetAlertRules)
	mux.HandleFunc("GET /alert-recipients", ops.GetAlertRecipients)
	mux.HandleFunc("PUT /alert-recipients", ops.SetAlertRecipients)
	mux.HandleFunc("GET /me/alert-emails", ops.GetAlertEmails)
	mux.HandleFunc("PUT /me/alert-emails", ops.SetAlertEmails)
	method, path, _ := strings.Cut(request, " ")
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	for h := range slices.Chunk(headers, 2) {
		r.Header.Set(h[0], h[1])
	}
	ctx := identity.WithPrincipal(r.Context(), &identity.Principal{TenantID: almaz.TenantID, Role: role})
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

func TestListAlerts(t *testing.T) {
	load, driver, truck, id := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	p := &played{page: app.Page{
		Alerts: []domain.Listed{
			{
				ID: id, Type: "issue_reported", Severity: "critical", Message: "An accident", At: now,
				Load: &domain.Load{
					ID: load, TrackingNumber: "KF-1", Destination: new("Adama"),
					Customer: domain.Customer{Name: "Sara", Phone: "0911000001"},
				},
				Driver: &domain.Driver{ID: driver, Name: "Kebede", Phone: new("0911000002")},
			},
			{
				ID: id, Type: "insurance_due", Severity: "warning", At: now, Vehicle: &domain.Vehicle{ID: truck, Plate: "AA 3-12345"},
				Resolved: &domain.Resolution{At: now, By: new("Almaz"), Note: "Renewed"},
			},
		},
		Counts: map[domain.Tab]int{domain.TabOpen: 7, domain.TabResolved: 2, domain.TabAll: 90},
	}}
	got := read[api.AlertList](t, p.ask("dispatcher", "GET /alerts?tab=resolved&type=long_stop&severity=info&page=2&per_page=5", ""), 200)
	if p.asked != (app.Asked{Tab: domain.TabResolved, Type: "long_stop", Severity: "info", Number: 2, Length: 5}) {
		t.Errorf("asked for %+v", p.asked)
	}
	if want := []api.Alert{
		{
			Id: id, Type: api.CodeLabel{Code: "issue_reported", Label: "Issue reported"},
			Severity: api.CodeLabel{Code: "critical", Label: "Critical"}, Message: "An accident", At: now.UTC(),
			Shipment: &api.AlertShipment{Id: load, TrackingNumber: "KF-1", Destination: new("Adama")},
			Driver:   &api.AlertDriver{Id: driver, Name: "Kebede", Phone: new("0911000002")},
			Customer: &api.Party{Name: "Sara", Phone: "0911000001"}, Actions: []string{"resolve"},
		},
		{
			Id: id, Type: api.CodeLabel{Code: "insurance_due", Label: domain.Title("insurance_due")},
			Severity: api.CodeLabel{Code: "warning", Label: "Warning"}, At: now.UTC(),
			Vehicle:  &api.VehicleRef{Id: truck, Plate: "AA 3-12345"},
			Resolved: &api.AlertResolution{At: now.UTC(), By: new("Almaz"), Note: "Renewed"}, Actions: []string{},
		},
	}; !reflect.DeepEqual(got.Alerts, want) {
		t.Errorf("the alerts:\n got %+v\nwant %+v", got.Alerts, want)
	}
	if got.Total != 2 || got.Page != 2 || got.PerPage != 5 || len(got.Tabs) != 3 || got.Tabs[0].Count != 7 || got.Tabs[0].Code != "open" ||
		len(got.Types) != len(domain.Types) || len(got.Severities) != 3 {
		t.Errorf("around them: %+v", got)
	}

	p = &played{}
	if none := p.ask("dispatcher", "GET /alerts", "").Body.String(); !strings.Contains(none, `"alerts":[]`) || p.asked.Tab != domain.TabOpen {
		t.Errorf("with none: %s, of %+v", none, p.asked)
	}
	for request, field := range map[string]string{
		"GET /alerts?tab=late": "tab", "GET /alerts?type=late": "type", "GET /alerts?severity=late": "severity",
	} {
		refused := read[api.Error](t, p.ask("dispatcher", request, ""), 400)
		if refused.Error.Fields == nil || (*refused.Error.Fields)[field] == "" {
			t.Errorf("%s: %+v", request, refused.Error)
		}
	}
}

func TestResolveAlert(t *testing.T) {
	id, p := uuid.New(), &played{}
	if w := p.ask("dispatcher", "POST /alerts/read", ""); w.Code != 200 || !p.seen || strings.TrimSpace(w.Body.String()) != `{"ok":true}` {
		t.Errorf("read: %d %s", w.Code, w.Body)
	}
	w := p.ask("dispatcher", "POST /alerts/"+id.String()+"/resolve", `{"note":"Called them"}`)
	if w.Code != 200 || p.resolved[id] != "Called them" || strings.TrimSpace(w.Body.String()) != `{"ok":true}` {
		t.Errorf("resolved: %d %s, %v", w.Code, w.Body, p.resolved)
	}
	if w := p.ask("dispatcher", "POST /alerts/"+id.String()+"/resolve", `{}`); w.Code != 200 || p.resolved[id] != "" {
		t.Errorf("resolved without a note: %d %s, %v", w.Code, w.Body, p.resolved)
	}
}

func TestAlertRules(t *testing.T) {
	p := &played{rules: domain.DefaultRules, version: 4}
	w := p.ask("dispatcher", "GET /alert-rules", "")
	got := read[api.AlertRules](t, w, 200)
	r := domain.DefaultRules
	if want := (api.AlertRules{
		ProblemsOn: r.ProblemsOn, LateOn: r.LateOn, LateMinutes: r.LateMinutes, OfflineOn: r.OfflineOn, OfflineMinutes: r.OfflineMinutes,
		StopOn: r.StopOn, StopMinutes: r.StopMinutes, RouteOn: r.RouteOn, RouteKm: r.RouteKm, Limits: got.Limits, Actions: []string{},
	}); w.Header().Get("ETag") != `"4"` || !reflect.DeepEqual(got, want) {
		t.Errorf("ETag %s, %+v", w.Header().Get("ETag"), got)
	}
	if l := domain.Limits[0]; len(got.Limits) != len(domain.Limits) ||
		got.Limits[0] != (api.AlertRuleLimit{Field: l.Field, Min: l.Min, Max: l.Max}) {
		t.Errorf("the limits: %+v", got.Limits)
	}
	if got := read[api.AlertRules](t, p.ask("admin", "GET /alert-rules", ""), 200); !slices.Equal(got.Actions, []string{"edit"}) {
		t.Errorf("an owner may %v", got.Actions)
	}

	change := `{"problems_on":true,"late_on":false,"late_minutes":31,"offline_on":true,"offline_minutes":62,` +
		`"stop_on":false,"stop_minutes":93,"route_on":true,"route_km":7}`
	w = p.ask("admin", "PUT /alert-rules", change, "If-Match", `"4"`)
	changed := domain.Rules{
		ProblemsOn: true, LateMinutes: 31, OfflineOn: true, OfflineMinutes: 62, StopMinutes: 93, RouteOn: true, RouteKm: 7,
	}
	if got := read[api.AlertRules](t, w, 200); p.rules != changed || got.RouteKm != 7 || w.Header().Get("ETag") != `"5"` {
		t.Errorf("changed to %+v, ETag %s, answered %+v", p.rules, w.Header().Get("ETag"), got)
	}
	w = p.ask("admin", "PUT /alert-rules", strings.Replace(change, `"route_km":7`, `"route_km":8`, 1), "If-Match", `"4"`)
	stale := read[struct {
		Current api.AlertRules `json:"current"`
		Error   struct{ Message string }
	}](t, w, 412)
	if stale.Current.RouteKm != 7 || stale.Error.Message == "" || w.Header().Get("ETag") != `"5"` || p.rules != changed {
		t.Errorf("from an old copy: ETag %s, %+v", w.Header().Get("ETag"), stale)
	}
}

func TestAlertRecipients(t *testing.T) {
	p := &played{people: []domain.Recipient{
		{ID: almaz.UserID, Name: "Almaz", Role: "admin", Email: "all", Texts: "own", EmailConfirmed: true, HasPhone: true},
	}}
	got := read[api.AlertRecipients](t, p.ask("admin", "GET /alert-recipients", ""), 200)
	if len(got.People) != 1 || got.People[0].Id != almaz.UserID || got.People[0].Name != "Almaz" || got.People[0].Role.Code != "admin" ||
		got.People[0].Emails.Code != "all" || got.People[0].Texts.Code != "own" || !got.People[0].EmailConfirmed || !got.People[0].HasPhone {
		t.Errorf("the people: %+v", got.People)
	}
	if len(got.Choices) != 3 || got.Choices[0].Code != "all" || got.Choices[0].Label == "" {
		t.Errorf("the choices: %+v", got.Choices)
	}
	w := p.ask("admin", "PUT /alert-recipients", `{"people":[{"id":"`+almaz.UserID.String()+`","emails":"none","texts":"all"}]}`)
	if got := read[api.AlertRecipients](t, w, 200); len(got.People) != 1 ||
		!slices.Equal(p.changes, []domain.RecipientChange{{ID: almaz.UserID, Email: "none", Texts: "all"}}) {
		t.Errorf("changed %+v, answered %+v", p.changes, got)
	}
	if none := (&played{}).ask("admin", "GET /alert-recipients", "").Body.String(); !strings.Contains(none, `"people":[]`) {
		t.Errorf("with none: %s", none)
	}
}

func TestAlertEmails(t *testing.T) {
	p := &played{emailed: []string{"long_stop"}}
	on := func(got api.AlertEmails) (codes []string) {
		if len(got.Alerts) != len(domain.Types) {
			t.Errorf("%d alerts to choose from", len(got.Alerts))
		}
		for _, a := range got.Alerts {
			if a.Label != domain.Title(a.Code) {
				t.Errorf("%s is called %q", a.Code, a.Label)
			}
			if a.Emailed {
				codes = append(codes, a.Code)
			}
		}
		return codes
	}
	if got := on(read[api.AlertEmails](t, p.ask("dispatcher", "GET /me/alert-emails", ""), 200)); !slices.Equal(got, []string{"long_stop"}) {
		t.Errorf("emailed %v", got)
	}
	w := p.ask("dispatcher", "PUT /me/alert-emails", `{"codes":["delivered"]}`)
	if got := on(read[api.AlertEmails](t, w, 200)); !slices.Equal(got, []string{"delivered"}) {
		t.Errorf("emailed from now on %v", got)
	}
}

// What a use case refuses is the answer, and what fails is no one's to read.
func TestRefusedAndFailed(t *testing.T) {
	id := uuid.New().String()
	for request, c := range map[string]struct {
		body  string
		steps []string
	}{
		"GET /alerts":                     {"", []string{"Page"}},
		"POST /alerts/read":               {"", []string{"MarkSeen"}},
		"POST /alerts/" + id + "/resolve": {"{}", []string{"Resolve"}},
		"GET /alert-rules":                {"", []string{"Rules"}},
		"PUT /alert-rules":                {"{}", []string{"SetRules", "Rules"}},
		"GET /alert-recipients":           {"", []string{"Recipients"}},
		"PUT /alert-recipients":           {`{"people":[]}`, []string{"SetRecipients", "Recipients"}},
		"GET /me/alert-emails":            {"", []string{"Emailed"}},
		"PUT /me/alert-emails":            {`{"codes":[]}`, []string{"SetEmailed"}},
	} {
		for _, step := range c.steps {
			p := &played{fails: map[string]error{step: errDown}}
			if w := p.ask("admin", request, c.body); w.Code != 500 || strings.Contains(w.Body.String(), errDown.Error()) {
				t.Errorf("%s, when %s fails: %d %s", request, step, w.Code, w.Body)
			}
			p.fails[step] = apperror.Conflict("Not today.")
			if w := p.ask("admin", request, c.body); w.Code != 409 || !strings.Contains(w.Body.String(), "Not today.") {
				t.Errorf("%s, when %s refuses: %d %s", request, step, w.Code, w.Body)
			}
		}
	}
}
