package http

import (
	"cmp"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
)

// frame is what the other modules say: a company whose trial ends soon, with
// two alerts, and three questions for the operator.
func (p *played) frame() Frame {
	return Frame{
		Standing: func(who *identity.Principal) *api.Standing {
			return &api.Standing{State: "trialing", ReadOnly: who.TenantName == "Unpaid Freight", DaysLeft: 5}
		},
		Alerts:    func(context.Context, *identity.Principal) (int, error) { return 2, cmp.Or(p.fails, p.readBack()) },
		Questions: func(context.Context) (int, error) { return 3, p.fails },
		Simulated: []string{"sms", "payments"},
		Zone:      time.FixedZone("Africa/Addis_Ababa", 3*60*60),
	}
}

func TestMe(t *testing.T) {
	const pages = `{"pages":["overview","shipments","drivers","vehicles","alerts","reports"],"section":"dispatch"}`
	const help = `{"pages":["help"],"section":"help"}`
	const trial = `"standing":{"action":null,"days_left":5,"ends_at":null,"invoice":null,"read_only":false,"read_only_at":null,` +
		`"state":"trialing","trial_ends_at":null}`
	as := func(change func(*identity.Principal)) *identity.Principal {
		p := *selam
		change(&p)
		return &p
	}
	for name, c := range map[string]struct {
		who  *identity.Principal
		want []string
	}{
		"an admin": {selam, []string{
			`"actions":["book_shipment"]`, `"name":"Abay Freight"`, `"counts":{"alerts":2,"support":0}`, trial,
			`"navigation":[` + pages + `,{"pages":["team","billing","settings"],"section":"company"},` + help + `]`,
			`"simulated":["sms","payments"]`, `"time_zone":"Africa/Addis_Ababa"`, `"role":{"code":"admin","label":"Admin"}`,
			`"email":"selam@example.com"`, `"must_change_password":false`,
		}},
		"a dispatcher": {as(func(p *identity.Principal) { p.Role = "dispatcher" }), []string{
			`"actions":["book_shipment"]`, `"navigation":[` + pages + `,` + help + `]`, `"simulated":[]`,
		}},
		"someone who must choose a password": {almaz, []string{
			`"actions":[]`, `"navigation":[]`, `"must_change_password":true`, `"phone":"0911234567"`,
		}},
		"of a company that is read-only": {as(func(p *identity.Principal) { p.TenantName = "Unpaid Freight" }), []string{
			`"actions":[]`, `"read_only":true`,
		}},
		"the operator": {as(func(p *identity.Principal) { p.Role = "platform_admin" }), []string{
			`"company":null`, `"standing":null`, `"counts":{"alerts":0,"support":3}`, `"simulated":[]`, `"actions":[]`,
			`"navigation":[{"pages":["companies","billing","support","audit","health"],"section":"operator"}]`,
		}},
	} {
		w := (&played{}).call(t, c.who, "GET", "/me", "")
		for _, want := range c.want {
			if !strings.Contains(w.Body.String(), want) {
				t.Errorf("%s: %d without %s\n%s", name, w.Code, want, w.Body)
			}
		}
		if w := (&played{fails: errLost}).call(t, c.who, "GET", "/me", ""); w.Code != http.StatusInternalServerError {
			t.Errorf("%s, when it fails: %d", name, w.Code)
		}
	}
}

// TestChangingOnesOwnDetails answers with them as they are then.
func TestChangingOnesOwnDetails(t *testing.T) {
	p := &played{who: identity.Account{ID: uuid.New(), Contact: identity.Contact{Email: new("new@example.com")}}}
	w := p.call(t, selam, "PATCH", "/me", `{"full_name":"Selam T","email":"new@example.com"}`)
	if want := "changed by Selam " + selam.UserID.String() + " Selam T phone new@example.com role"; p.asked != want {
		t.Errorf("asked %q, want %q", p.asked, want)
	}
	for _, want := range []string{`"name":"Selam T"`, `"phone":""`, `"email":"new@example.com"`, `"email_confirmed":false`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("%d without %s\n%s", w.Code, want, w.Body)
		}
	}
	if selam.Name != "Selam" {
		t.Error("the caller's session was changed")
	}
	if w := (&played{fails: errLost}).call(t, selam, "PATCH", "/me", `{}`); w.Code != http.StatusInternalServerError {
		t.Errorf("when it fails: %d", w.Code)
	}
}
