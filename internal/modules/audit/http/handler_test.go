package http

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/audit/app"
	"github.com/kiflet/backend/internal/modules/audit/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
)

var (
	addis   = time.FixedZone("Addis Ababa", 3*60*60)
	company = uuid.New()
	admin   = uuid.New()
	driver  = uuid.New()
	at      = time.Date(2026, time.December, 29, 9, 0, 0, 123_456_000, time.UTC)
)

// played plays the use cases, and keeps what they were asked.
type played struct {
	own      app.CompanyPage
	everyone app.OperatorPage
	after    audit.Place
	asked    audit.Filter
}

func (p *played) Company(_ context.Context, _ identity.Actor, after audit.Place) (app.CompanyPage, error) {
	p.after = after
	return p.own, nil
}

func (p *played) Search(_ context.Context, _ identity.Actor, f audit.Filter) (app.OperatorPage, error) {
	p.asked = f
	return p.everyone, nil
}

// get asks for the log and reads the answer into out.
func (p *played) get(t *testing.T, path string, query url.Values, out any) int {
	t.Helper()
	ops := apihttp.Operations(struct {
		apihttp.NotMoved
		*Handler
	}{Handler: New(Deps{Log: p, Zone: addis})}, apihttp.NewErrors(slog.New(slog.DiscardHandler)))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /audit", ops.ListAudit)
	mux.HandleFunc("GET /platform/audit", ops.ListPlatformAudit)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path+"?"+query.Encode(), nil))
	if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
		t.Fatalf("GET %s: %d %s", path, w.Code, w.Body)
	}
	return w.Code
}

func TestListAudit(t *testing.T) {
	gone, truck := uuid.New(), uuid.New()
	p := &played{own: app.CompanyPage{
		Records: []audit.Record{
			{ID: uuid.New(), UserID: admin, Action: "driver_updated", EntityType: audit.OnPerson, EntityID: driver, IP: "10.0.0.1",
				OldValue: []byte(`{"name":"Abebe","city":"Adama"}`), NewValue: []byte(`{"name":"Abebe Bikila","city":"Adama"}`), At: at.In(addis)},
			{UserID: admin, Action: "staff_updated", EntityType: audit.OnPerson, EntityID: admin},
			{UserID: gone, Action: "user_deactivated", EntityType: audit.OnPerson, EntityID: gone},
			{UserID: admin, Action: "vehicle_created", EntityType: "vehicle", EntityID: truck, NewValue: []byte(`{"plate":"3-A1 AA"}`)},
			{Action: "login_failed", EntityType: audit.OnPerson},
		},
		People: map[uuid.UUID]identity.Person{
			admin: {Name: "Tirunesh", Role: "admin"}, driver: {Name: "Abebe Bikila", Role: "driver"},
		},
		Next: &audit.Place{At: at, ID: driver},
	}}
	var got api.AuditPage
	if code := p.get(t, "/audit", nil, &got); code != http.StatusOK || len(got.Entries) != 5 {
		t.Fatalf("%d, %+v", code, got)
	}

	first := got.Entries[0]
	if first.Who == nil || *first.Who != "Tirunesh" || first.Ip != "10.0.0.1" || !first.At.Equal(at) ||
		first.Action != (api.CodeLabel{Code: "driver_updated", Label: "Edited a driver"}) {
		t.Errorf("the first: %+v", first)
	}
	if len(first.Changes) != 1 || first.Changes[0].Field != "name" || *first.Changes[0].From != "Abebe" || first.Changes[0].To != "Abebe Bikila" {
		t.Errorf("what changed: %+v", first.Changes)
	}
	for i, want := range []struct{ kind, name string }{
		{"driver", "Abebe Bikila"}, {"staff", "Tirunesh"}, {"staff", ""}, {"vehicle", ""},
	} {
		s := got.Entries[i].Subject
		if s == nil || s.Type != want.kind || (s.Name == nil) != (want.name == "") || s.Name != nil && *s.Name != want.name {
			t.Errorf("%s was done to %+v, want %+v", got.Entries[i].Action.Code, s, want)
		}
	}
	if got.Entries[2].Who != nil {
		t.Errorf("someone deleted since is named %q", *got.Entries[2].Who)
	}
	if c := got.Entries[3].Changes; len(c) != 1 || c[0].From != nil {
		t.Errorf("a vehicle added: %+v, want no value before", c)
	}
	if last := got.Entries[4]; last.Subject != nil || last.Changes == nil {
		t.Errorf("done to nothing: %+v", last)
	}

	// The next page starts where this one said.
	if got.Next == nil {
		t.Fatal("no next page")
	}
	p.own = app.CompanyPage{}
	if p.get(t, "/audit", url.Values{"after": {*got.Next}}, &got); !p.after.At.Equal(at) || p.after.ID != driver {
		t.Errorf("the next page is after %+v, want %v and %v", p.after, at, driver)
	}
}

func TestLastPage(t *testing.T) {
	var got map[string]any
	(&played{}).get(t, "/audit", url.Values{"after": {""}}, &got)
	if next, there := got["next"]; next != nil {
		t.Errorf("after the last page: %v (%v)", next, there)
	}
	if entries, ok := got["entries"].([]any); !ok || len(entries) != 0 {
		t.Errorf("an empty log is %v, want an empty list", got["entries"])
	}
}

func TestListPlatformAudit(t *testing.T) {
	deleted := uuid.New()
	p := &played{everyone: app.OperatorPage{
		Records: []audit.Record{
			{TenantID: company, UserID: admin, Action: "pin_reset", EntityType: audit.OnPerson, EntityID: driver},
			{UserID: admin, Action: "tenant_suspended", EntityType: audit.OnCompany, EntityID: company},
			{UserID: admin, Action: "tenant_deleted", EntityType: audit.OnCompany, EntityID: deleted, NewValue: []byte(`{"name":"Tana Freight"}`)},
			{TenantID: company, Action: "invoice_paid", EntityType: "invoice", EntityID: uuid.New()},
			{Action: "login_failed", EntityType: audit.OnPerson},
		},
		People:    map[uuid.UUID]string{admin: "Tirunesh", driver: "Abebe"},
		Companies: map[uuid.UUID]string{company: "Abay Freight"},
	}}
	var got api.PlatformAuditPage
	if code := p.get(t, "/platform/audit", nil, &got); code != http.StatusOK || len(got.Entries) != 5 {
		t.Fatalf("%d, %+v", code, got)
	}
	for i, want := range []struct{ company, kind, name string }{
		{"Abay Freight", "person", "Abebe"}, {"", "company", "Abay Freight"}, {"", "company", "Tana Freight"},
		{"Abay Freight", "invoice", ""}, {"", "", ""},
	} {
		e := got.Entries[i]
		if (e.Company == nil) != (want.company == "") || e.Company != nil && e.Company.Name != want.company {
			t.Errorf("%s is in the log of %+v, want %q", e.Entry.Action.Code, e.Company, want.company)
		}
		s := e.Entry.Subject
		if s == nil {
			if want.kind != "" {
				t.Errorf("%s was done to nothing, want %+v", e.Entry.Action.Code, want)
			}
			continue
		}
		if s.Type != want.kind || (s.Name == nil) != (want.name == "") || s.Name != nil && *s.Name != want.name {
			t.Errorf("%s was done to %+v, want %+v", e.Entry.Action.Code, s, want)
		}
	}
	if len(got.Actions) != len(domain.Actions()) {
		t.Errorf("%d actions to choose from, want %d", len(got.Actions), len(domain.Actions()))
	}
}

func TestPlatformAuditFilter(t *testing.T) {
	var got api.PlatformAuditPage
	p := &played{}
	p.get(t, "/platform/audit", url.Values{
		"company": {company.String()}, "action": {"login"}, "ip": {" 10.0.0.1 "}, "from": {"2026-12-01"}, "to": {"2026-12-02"},
	}, &got)
	want := audit.Filter{
		TenantID: company, Action: "login", IP: "10.0.0.1",
		Since: time.Date(2026, time.December, 1, 0, 0, 0, 0, addis),
		// The whole of the last day is in it.
		Until: time.Date(2026, time.December, 3, 0, 0, 0, 0, addis),
	}
	if p.asked != want {
		t.Errorf("asked for %+v, want %+v", p.asked, want)
	}
	p.get(t, "/platform/audit", url.Values{"company": {""}, "action": {""}, "from": {""}, "to": {""}}, &got)
	if p.asked != (audit.Filter{}) {
		t.Errorf("a form left empty asks for %+v, want everything", p.asked)
	}
}

func TestRefused(t *testing.T) {
	for _, tt := range []struct{ path, field, value string }{
		{"/audit", "after", "xxxx"},
		{"/audit", "after", "eHg"},    // "xx"
		{"/audit", "after", "MTIuMw"}, // "12.3"
		{"/audit", "after", "not base64 at all"},
		{"/platform/audit", "after", "xxxx"},
		{"/platform/audit", "company", "Abay"},
		{"/platform/audit", "from", "1 December"},
		{"/platform/audit", "to", "2026-13-01"},
	} {
		var got api.Error
		code := (&played{}).get(t, tt.path, url.Values{tt.field: {tt.value}}, &got)
		if code != http.StatusBadRequest || got.Error.Fields == nil || (*got.Error.Fields)[tt.field] == "" {
			t.Errorf("%s?%s=%s: %d %+v", tt.path, tt.field, tt.value, code, got.Error)
		}
	}
}
