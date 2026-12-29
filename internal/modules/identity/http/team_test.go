package http

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/app"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/platform/versions"
)

// selam manages Almaz's company.
var selam = &identity.Principal{
	SessionID: uuid.New(), UserID: uuid.New(), TenantID: almaz.TenantID, Role: "admin", Name: "Selam",
	Email: "selam@example.com", TenantName: "Abay Freight",
}

func (p *played) GiveTemporary(_ context.Context, by identity.Actor, id uuid.UUID) (identity.Temporary, error) {
	return identity.Temporary{Value: "teff-1234", Texted: true}, p.ask("a password by", by.Name, id.String())
}

func (p *played) AnonymisePerson(_ context.Context, by identity.Actor, id uuid.UUID) error {
	p.who.Active, p.who.DetailsRemovedAt = false, &started
	return p.ask("remove details by", by.Name, id.String())
}

// office plays app.Team.
type office played

func (o *office) List(_ context.Context, company uuid.UUID, search string) (app.TeamList, error) {
	hana := o.who
	hana.ID, hana.Name, hana.Active = elsewhere, "Hana", false
	return app.TeamList{domain.TeamMember: {o.who}, domain.TeamFormer: {hana}},
		(*played)(o).ask("team of", company.String(), search)
}

func (o *office) Member(_ context.Context, company, id uuid.UUID) (identity.Account, error) {
	if company != almaz.TenantID || id != o.who.ID {
		return identity.Account{}, identity.ErrNoUser
	}
	return o.who, (*played)(o).readBack()
}

func (o *office) Invite(_ context.Context, by identity.Actor, d domain.Details) (identity.Added, error) {
	return identity.Added{Account: o.who, Temporary: identity.Temporary{Value: "teff-1234"}},
		(*played)(o).ask("invited by", by.Name, d.Name, d.Email, d.Phone, d.Role)
}

func (o *office) Change(_ context.Context, by identity.Actor, c app.MemberChange) (identity.Account, error) {
	if o.stale {
		return identity.Account{}, versions.ErrMismatch
	}
	d := domain.Details{Name: "name", Phone: "phone", Email: "email", Role: "role"}
	c.Apply(&d)
	err := (*played)(o).ask("changed by", by.Name, c.ID.String(), d.Name, d.Phone, d.Email, d.Role)
	o.who.Name = d.Name
	return o.who, err
}

func (o *office) SetActive(_ context.Context, by identity.Actor, id uuid.UUID, active bool) error {
	o.who.Active = active
	word := "deactivated by"
	if active {
		word = "let back in by"
	}
	return (*played)(o).ask(word, by.Name, id.String())
}

// dawit is on the team.
func dawit() identity.Account {
	return identity.Account{
		Contact: identity.Contact{Name: "Dawit", Email: new("dawit@example.com"), Phone: new("0922334455")},
		ID:      uuid.MustParse("6a1b7c1e-0000-4000-8000-000000000001"), Version: 3, Role: "dispatcher", Active: true,
		AddedAt: started,
	}
}

// person is dawit as the API has them, with a few of their fields.
func person(name, active, removed, actions string) string {
	return `{"actions":[` + actions + `],"active":` + active + `,"details_removed_at":` + removed +
		`,"email":"dawit@example.com","id":"6a1b7c1e-0000-4000-8000-000000000001","invited_at":"2026-12-29T06:30:00Z",` +
		`"last_sign_in_at":null,"name":"` + name + `","phone":"0922334455","role":{"code":"dispatcher","label":"Dispatcher"},"you":false}`
}

func TestTheTeam(t *testing.T) {
	const atWork = `"edit","change_role","reset_password","deactivate"`
	const left = `"edit","change_role","reset_password","reactivate","anonymise"`
	const path = "/team/6a1b7c1e-0000-4000-8000-000000000001"
	id := strings.TrimPrefix(path, "/team/")
	for route, c := range map[string]struct {
		body, asked, answer string
		status              int
	}{
		"GET " + path:   {"", "", person("Dawit", "true", "null", atWork), 200},
		"PATCH " + path: {`{"full_name":"Dawit B","phone":""}`, "changed by Selam " + id + " Dawit B  email role", person("Dawit B", "true", "null", atWork), 200},
		"PATCH " + path + " ": {
			`{"email":"d@example.com","role":"admin"}`, "changed by Selam " + id + " name phone d@example.com admin",
			person("name", "true", "null", atWork), 200,
		},
		"POST " + path + "/active":  {`{"active":false}`, "deactivated by Selam " + id, person("Dawit", "false", "null", left), 200},
		"POST " + path + "/active ": {`{"active":true}`, "let back in by Selam " + id, person("Dawit", "true", "null", atWork), 200},
		"POST " + path + "/reset": {
			"", "a password by Selam " + id, `{"kind":"password","sign_in_as":"dawit@example.com",` +
				`"sign_in_at":"https://kiflet.example/login","texted_to":"0922••••55","value":"teff-1234"}`, 200,
		},
		"POST " + path + "/anonymise": {"", "remove details by Selam " + id, person("Dawit", "false", `"2026-12-29T06:30:00Z"`, ""), 200},
		"POST /team": {
			`{"full_name":"Dawit","email":"d@example.com","role":"dispatcher"}`, "invited by Selam Dawit d@example.com  dispatcher",
			`{"credential":{"kind":"password","sign_in_as":"dawit@example.com","sign_in_at":"https://kiflet.example/login",` +
				`"texted_to":null,"value":"teff-1234"},"id":"` + id + `","name":"Dawit"}`, 201,
		},
	} {
		method, path, _ := strings.Cut(strings.TrimSpace(route), " ")
		p := &played{who: dawit()}
		w := p.call(t, selam, method, path, c.body)
		if got := strings.TrimSpace(w.Body.String()); w.Code != c.status || got != c.answer || p.asked != c.asked {
			t.Errorf("%s: asked %q, %d %s\nwant %s", route, p.asked, w.Code, got, c.answer)
		}
		switch tag := w.Header().Get("ETag"); {
		case strings.HasSuffix(path, "/reset"), path == "/team":
		case tag != versions.Tag(3):
			t.Errorf("%s: version %s", route, tag)
		}
		if c.asked == "" {
			continue
		}
		if w := (&played{who: dawit(), fails: errLost}).call(t, selam, method, path, c.body); w.Code != http.StatusInternalServerError {
			t.Errorf("%s, when it fails: %d", route, w.Code)
		}
	}
}

func TestTheTeamsList(t *testing.T) {
	p := &played{who: dawit()}
	p.who.ID = selam.UserID
	w := p.call(t, selam, "GET", "/team?q=da", "")
	body := w.Body.String()
	if p.asked != "team of "+selam.TenantID.String()+" da" || w.Code != http.StatusOK {
		t.Errorf("asked %q: %d %s", p.asked, w.Code, body)
	}
	for _, want := range []string{
		`"actions":["edit"]`, `"you":true`, `"waiting":[]`, `"former":[{"actions":["edit","change_role","reset_password","reactivate","anonymise"]`,
		`"roles":[{"can":"`, `"code":"dispatcher"`, `"code":"fleet_manager"`, `"code":"admin"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("without %s: %s", want, body)
		}
	}
	if w := (&played{fails: errLost}).call(t, selam, "GET", "/team", ""); w.Code != http.StatusInternalServerError {
		t.Errorf("when it fails: %d", w.Code)
	}
}

// TestNobodyOnTheTeam is a person who isn't there, whatever is asked of them.
func TestNobodyOnTheTeam(t *testing.T) {
	path := "/team/" + elsewhere.String()
	for route, body := range map[string]string{
		"GET " + path: "", "PATCH " + path: `{"full_name":"X"}`, "POST " + path + "/active": `{}`,
		"POST " + path + "/reset": "", "POST " + path + "/anonymise": "",
	} {
		method, path, _ := strings.Cut(route, " ")
		p := &played{who: dawit()}
		if w := p.call(t, selam, method, path, body); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d %s", route, w.Code, w.Body)
		}
	}
}

// TestActiveNeitherWay is a request that doesn't say which: it must not read as
// no.
func TestActiveNeitherWay(t *testing.T) {
	for _, body := range []string{`{}`, `{"active":null}`} {
		p := &played{who: dawit()}
		w := p.call(t, selam, "POST", "/team/"+p.who.ID.String()+"/active", body)
		if w.Code != http.StatusBadRequest || p.asked != "" || !strings.Contains(w.Body.String(), "Say whether they can sign in: true or false.") {
			t.Errorf("%s: asked %q, %d %s", body, p.asked, w.Code, w.Body)
		}
	}
}

// TestAnOldCopy of someone is refused with how they are now.
func TestAnOldCopy(t *testing.T) {
	p := &played{who: dawit(), stale: true}
	path := "/team/" + p.who.ID.String()
	w := p.call(t, selam, "PATCH", path, `{"full_name":"X"}`)
	if body := w.Body.String(); w.Code != http.StatusPreconditionFailed || w.Header().Get("ETag") != versions.Tag(3) ||
		!strings.Contains(body, `"code":"version_mismatch"`) || !strings.Contains(body, `"current":`+person("Dawit", "true", "null", `"edit","change_role","reset_password","deactivate"`)) {
		t.Errorf("%d %v %s", w.Code, w.Header(), body)
	}
}

// TestChangedButNotRead is a change made whose answer can't be read.
func TestChangedButNotRead(t *testing.T) {
	path := "/team/" + dawit().ID.String()
	for route, body := range map[string]string{
		"PATCH /me": `{}`, "PATCH " + path: `{}`, "POST " + path + "/active": `{"active":false}`,
		"POST " + path + "/anonymise": "",
	} {
		method, path, _ := strings.Cut(route, " ")
		p := &played{who: dawit(), lost: true}
		if w := p.call(t, selam, method, path, body); w.Code != http.StatusInternalServerError || p.asked == "" {
			t.Errorf("%s: asked %q, %d %s", route, p.asked, w.Code, w.Body)
		}
	}
}
