package http

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
)

// newcomers plays app.SignUp.
type newcomers played

var gondar = identity.WaitingSignUp{
	Company: "Gondar Express", City: "Gondar", Admin: "Tigist", Email: "tigist@example.com", Phone: "0911234567",
	Plan: "starter", Cycle: "annual",
}

func (n *newcomers) Start(_ context.Context, f domain.SignUp) (string, identity.WaitingSignUp, error) {
	a := f.Admin
	return "the-sign-up", gondar, (*played)(n).ask("sign up", f.Company, f.City, a.Name, a.Email, a.Phone, f.Password, f.Plan, f.Cycle)
}

func (n *newcomers) Waiting(_ context.Context, token string) (identity.WaitingSignUp, error) {
	return gondar, (*played)(n).ask("waiting", token)
}

func (n *newcomers) Resend(_ context.Context, token string) error {
	return (*played)(n).ask("resend", token)
}

func (n *newcomers) Complete(_ context.Context, token, code string, from identity.ClientInfo) (*identity.SignedUp, error) {
	in, err := (*played)(n).in("complete", token, code, from.IP)
	if err != nil {
		return nil, err
	}
	return &identity.SignedUp{SignedIn: in, Invoice: n.invoice}, nil
}

func TestSigningUp(t *testing.T) {
	const waiting = `{"city":"Gondar","company":"Gondar Express","cycle":"annual","email":"tigist@example.com",` +
		`"full_name":"Tigist","phone":"0911234567","plan":"starter"}`
	const started = "signup=the-sign-up; Path=/signup; Max-Age=3600; HttpOnly; Secure; SameSite=Lax"
	const ended = "signup=; Path=/signup; Max-Age=0; HttpOnly; Secure; SameSite=Lax"
	const signedIn = "session=the-token; Path=/; HttpOnly; Secure; SameSite=Lax"
	invoice := uuid.New()
	for route, c := range map[string]struct {
		body, asked, answer string
		status              int
		cookies             []string
	}{
		"GET /signup/options": {"", "", `{"plans":[],"towns":["Gondar"],"trial_days":14}`, 200, nil},
		"POST /signup": {
			`{"company":"G E","full_name":"Tigist","email":"t@example.com","phone":"0911","password":"secret"}`,
			"sign up G E  Tigist t@example.com 0911 secret  ", waiting, 201, []string{started},
		},
		"POST /signup ": {
			`{"company":"G E","city":"Gondar","full_name":"Tigist","email":"t@example.com","phone":"0911","password":"secret",` +
				`"plan":"starter","cycle":"annual"}`,
			"sign up G E Gondar Tigist t@example.com 0911 secret starter annual", waiting, 201, []string{started},
		},
		"GET /signup":         {"", "waiting a-token", waiting, 200, nil},
		"POST /signup/resend": {"", "resend a-token", `{"ok":true}`, 200, nil},
		"POST /signup/verify": {
			`{"code":"123456"}`, "complete a-token 123456 10.1.1.1",
			`{"invoice_id":"` + invoice.String() + `","must_change_password":true,"role":{"code":"dispatcher","label":"Dispatcher"}}`,
			201, []string{ended, signedIn},
		},
	} {
		method, path, _ := strings.Cut(strings.TrimSpace(route), " ")
		p := &played{invoice: &invoice, cookie: "signup=a-token"}
		w := p.call(t, nil, method, path, c.body)
		if got := strings.TrimSpace(w.Body.String()); w.Code != c.status || got != c.answer || p.asked != c.asked {
			t.Errorf("%s: asked %q, %d %s\nwant %s", route, p.asked, w.Code, got, c.answer)
		}
		if got := w.Header().Values("Set-Cookie"); !slices.Equal(got, c.cookies) {
			t.Errorf("%s: cookies %q", route, got)
		}
		if c.asked == "" {
			continue
		}
		w = (&played{fails: errLost}).call(t, nil, method, path, c.body)
		if w.Code != http.StatusInternalServerError || w.Header().Get("Set-Cookie") != "" {
			t.Errorf("%s, when it fails: %d %v", route, w.Code, w.Header())
		}
	}

	// A browser without the cookie has no sign-up.
	p := &played{}
	if p.call(t, nil, "GET", "/signup", ""); p.asked != "waiting " {
		t.Errorf("without a cookie, asked %q", p.asked)
	}
}
