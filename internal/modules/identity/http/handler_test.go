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

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/app"
	"github.com/kiflet/backend/internal/platform/api"
)

var (
	started = time.Date(2026, 12, 29, 9, 30, 0, 0, time.FixedZone("EAT", 3*60*60))
	almaz   = &identity.Principal{
		SessionID: uuid.New(), UserID: uuid.New(), TenantID: uuid.New(), Role: "dispatcher", Name: "Almaz",
		Phone: "0911234567", TenantName: "Abay Freight", MustChangeCredential: true,
	}
	elsewhere = uuid.New()
	errLost   = errors.New("the connection was lost")
)

// played plays the use cases. asked is what they were asked, in words.
type played struct {
	fails error
	asked string
	// who is who the team's operations find, and stale has a change of them
	// refused as one of an old copy.
	who   identity.Account
	stale bool
	// lost has reading fail once something has been changed.
	lost bool
	// invoice is a new company's first.
	invoice *uuid.UUID
	// cookie is what the browser sends.
	cookie string
}

func (p *played) ask(words ...string) error {
	p.asked = strings.Join(words, " ")
	return p.fails
}

// readBack is how reading goes once something has been changed.
func (p *played) readBack() error {
	if p.lost && p.asked != "" {
		return errLost
	}
	return nil
}

func (p *played) in(words ...string) (*identity.SignedIn, error) {
	if err := p.ask(words...); err != nil {
		return nil, err
	}
	return &identity.SignedIn{Token: "the-token", ExpiresAt: started.Add(time.Hour), Principal: almaz}, nil
}

func (p *played) SignInStaff(_ context.Context, d app.StaffDetails, from identity.ClientInfo) (*identity.SignedIn, error) {
	return p.in("office", d.Identifier, d.Password, from.IP, from.UserAgent)
}

func (p *played) SignInDriver(_ context.Context, phone, pin string, from identity.ClientInfo) (*identity.SignedIn, error) {
	return p.in("driver", phone, pin, from.IP, from.DeviceID)
}

func (p *played) SignOut(_ context.Context, by identity.Actor, session uuid.UUID) error {
	return p.ask("sign out", by.Name, session.String())
}

func (p *played) ChangePassword(_ context.Context, by identity.Actor, session uuid.UUID, current, chosen string) error {
	return p.ask("password", by.Name, session.String(), current, chosen)
}

func (p *played) ChangePIN(_ context.Context, by identity.Actor, current, chosen string) error {
	return p.ask("PIN", by.Name, current, chosen)
}

func (p *played) ForgotPassword(_ context.Context, identifier string, from identity.ClientInfo) (identity.ResetSent, error) {
	return identity.ResetSent{By: identity.ResetBySMS, To: "0911234567"}, p.ask("forgot", identifier, from.IP)
}

func (p *played) ResetFor(_ context.Context, token string) (identity.ResetFor, error) {
	return identity.ResetFor{Name: "Almaz", Email: "almaz@example.com"}, p.ask("whose", token)
}

func (p *played) ResetByLink(_ context.Context, token, chosen string, from identity.ClientInfo) (*identity.SignedIn, error) {
	return p.in("by link", token, chosen, from.IP)
}

func (p *played) ResetByCode(_ context.Context, phone, code, chosen string, from identity.ClientInfo) (*identity.SignedIn, error) {
	return p.in("by code", phone, code, chosen, from.IP)
}

func (p *played) ForgotPIN(_ context.Context, phone string) error { return p.ask("forgot PIN", phone) }

func (p *played) ResetPIN(_ context.Context, phone, code, chosen string, from identity.ClientInfo) (*identity.SignedIn, error) {
	return p.in("new PIN", phone, code, chosen, from.DeviceID)
}

func (p *played) ConfirmEmail(_ context.Context, token string, from identity.ClientInfo) (string, error) {
	return "almaz@example.com", p.ask("confirm", token, from.IP)
}

func (p *played) ResendConfirmation(_ context.Context, by identity.Actor) error {
	return p.ask("another link", by.Name)
}

func (p *played) List(_ context.Context, userID uuid.UUID) ([]identity.Session, error) {
	return []identity.Session{
		{ID: almaz.SessionID, UserAgent: "Firefox/121.0 (Android 13)", IP: "10.1.1.1", CreatedAt: started, LastSeen: &started},
		{ID: elsewhere, CreatedAt: started},
	}, p.ask("list", userID.String())
}

func (p *played) End(_ context.Context, userID, id uuid.UUID) error {
	return p.ask("end", userID.String(), id.String())
}

func (p *played) EndOthers(_ context.Context, userID, keep uuid.UUID) error {
	return p.ask("end others", userID.String(), keep.String())
}

// call sends a request, of who if they are signed in.
func (p *played) call(t *testing.T, who *identity.Principal, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	h := New(Deps{
		Access: p, Sessions: p, Team: (*office)(p), Details: p, SignUp: (*newcomers)(p), Frame: p.frame(),
		Options: api.GetSignupOptions200JSONResponse{Towns: []string{"Gondar"}, TrialDays: 14, Plans: []api.PlanOption{}},
		Cookies: Cookies{Secure: true}, Site: "https://kiflet.example",
	})
	ops := apihttp.Operations(struct {
		apihttp.NotMoved
		*Handler
	}{Handler: h}, apihttp.NewErrors(slog.New(slog.DiscardHandler)))
	mux := http.NewServeMux()
	for route, op := range map[string]http.HandlerFunc{
		"POST /session": ops.SignIn, "DELETE /session": ops.SignOut,
		"POST /password/forgot": ops.ForgotPassword, "POST /password/reset-phone": ops.ResetPasswordByCode,
		"POST /me/password": ops.ChangePassword, "POST /me/verify-email": ops.ResendEmailVerification,
		"GET /me/sessions": ops.ListSessions, "POST /me/sessions/revoke-others": ops.RevokeOtherSessions,
		"POST /driver/login": ops.DriverSignIn, "POST /driver/logout": ops.DriverSignOut, "POST /driver/pin": ops.ChangeDriverPIN,
		"POST /driver/pin-reset/request": ops.RequestDriverPINReset, "POST /driver/pin-reset/confirm": ops.ConfirmDriverPINReset,
		"GET /password/reset/{token}": ops.GetPasswordReset, "POST /password/reset/{token}": ops.ResetPassword,
		"POST /email/verify/{token}": ops.VerifyEmail, "POST /me/sessions/{id}/revoke": ops.RevokeSession,
		"GET /me": ops.GetMe, "PATCH /me": ops.UpdateMe,
		"GET /team": ops.ListTeam, "POST /team": ops.InviteStaff, "GET /team/{id}": ops.GetStaff, "PATCH /team/{id}": ops.UpdateStaff,
		"POST /team/{id}/active": ops.SetStaffActive, "POST /team/{id}/reset": ops.ResetStaffPassword,
		"POST /team/{id}/anonymise": ops.AnonymiseStaff,
		"GET /signup/options":       ops.GetSignupOptions, "POST /signup": ops.StartSignup, "GET /signup": ops.GetSignup,
		"POST /signup/resend": ops.ResendSignupCode, "POST /signup/verify": ops.VerifySignup,
	} {
		mux.HandleFunc(route, op)
	}

	ctx := identity.WithClient(t.Context(), identity.ClientInfo{IP: "10.1.1.1", UserAgent: "Firefox"})
	if who != nil {
		ctx = identity.WithActor(identity.WithPrincipal(ctx, who), who.Actor(identity.SourceApp, "10.1.1.1", "Firefox"))
	}
	r := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	if p.cookie != "" {
		r.Header.Set("Cookie", p.cookie)
	}
	ReadSignUp(mux).ServeHTTP(w, r)
	return w
}

// TestWhatIsAsked is each operation's use case, given what the request says,
// and that its failure is an error and no answer.
func TestWhatIsAsked(t *testing.T) {
	session, user := almaz.SessionID.String(), almaz.UserID.String()
	for route, c := range map[string]struct{ body, asked, answer string }{
		"POST /session": {
			`{"identifier":"almaz@example.com","password":"secret"}`, "office almaz@example.com secret 10.1.1.1 Firefox",
			`{"invoice_id":null,"must_change_password":true,"role":{"code":"dispatcher","label":"Dispatcher"}}`,
		},
		"DELETE /session":       {"", "sign out Almaz " + session, `{"ok":true}`},
		"POST /password/forgot": {`{"identifier":"0911"}`, "forgot 0911 10.1.1.1", `{"by":"sms","to":"0911234567"}`},
		"GET /password/reset/a-token": {
			"", "whose a-token", `{"email":"almaz@example.com","name":"Almaz"}`,
		},
		"POST /password/reset/a-token": {
			`{"new_password":"another"}`, "by link a-token another 10.1.1.1",
			`{"invoice_id":null,"must_change_password":true,"role":{"code":"dispatcher","label":"Dispatcher"}}`,
		},
		"POST /password/reset-phone": {
			`{"phone":"0911","code":"123456","new_password":"another"}`, "by code 0911 123456 another 10.1.1.1",
			`{"invoice_id":null,"must_change_password":true,"role":{"code":"dispatcher","label":"Dispatcher"}}`,
		},
		"POST /email/verify/a-token": {"", "confirm a-token 10.1.1.1", `{"email":"almaz@example.com"}`},
		"POST /me/password": {
			`{"current_password":"secret","new_password":"another"}`, "password Almaz " + session + " secret another", `{"ok":true}`,
		},
		"POST /me/verify-email":           {"", "another link Almaz", `{"ok":true}`},
		"POST /me/sessions/revoke-others": {"", "end others " + user + " " + session, `{"ok":true}`},
		"POST /me/sessions/" + elsewhere.String() + "/revoke": {
			"", "end " + user + " " + elsewhere.String(), `{"ok":true}`,
		},
		"POST /me/sessions/" + session + "/revoke": {"", "sign out Almaz " + session, `{"ok":true}`},
		"GET /me/sessions": {"", "list " + user, `{"sessions":[` +
			`{"current":true,"device":"Firefox on Android","id":"` + session + `","ip":"10.1.1.1",` +
			`"last_active_at":"2026-12-29T06:30:00Z","started_at":"2026-12-29T06:30:00Z"},` +
			`{"current":false,"device":"","id":"` + elsewhere.String() + `","ip":"",` +
			`"last_active_at":null,"started_at":"2026-12-29T06:30:00Z"}]}`},
		"POST /driver/login": {
			`{"phone":"0911","pin":"2580","device_id":"a-phone"}`, "driver 0911 2580 10.1.1.1 a-phone", driverAnswer(),
		},
		"POST /driver/logout": {"", "sign out Almaz " + session, `{"ok":true}`},
		"POST /driver/pin":    {`{"current_pin":"2580","new_pin":"7391"}`, "PIN Almaz 2580 7391", `{"ok":true}`},
		"POST /driver/pin-reset/request": {
			`{"phone":"0911"}`, "forgot PIN 0911",
			`{"message":"If this number belongs to a driver, a code is on its way by SMS.","ok":true}`,
		},
		"POST /driver/pin-reset/confirm": {
			`{"phone":"0911","code":"123456","pin":"7391","device_id":"a-phone"}`, "new PIN 0911 123456 7391 a-phone", driverAnswer(),
		},
	} {
		t.Run(route, func(t *testing.T) {
			method, path, _ := strings.Cut(route, " ")
			p := &played{}
			w := p.call(t, almaz, method, path, c.body)
			if p.asked != c.asked {
				t.Errorf("asked %q, want %q", p.asked, c.asked)
			}
			if got := strings.TrimSpace(w.Body.String()); w.Code >= 300 || got != c.answer {
				t.Errorf("%d %s\nwant %s", w.Code, got, c.answer)
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Error("the answer may be kept")
			}

			p = &played{fails: errLost}
			if w := p.call(t, almaz, method, path, c.body); w.Code != http.StatusInternalServerError || w.Header().Get("Set-Cookie") != "" {
				t.Errorf("when it fails: %d %v", w.Code, w.Header())
			}
		})
	}
}

func driverAnswer() string {
	return `{"driver":{"company":"Abay Freight","id":"` + almaz.UserID.String() + `","name":"Almaz","phone":"0911234567"},` +
		`"expires_at":"2026-12-29T10:30:00+03:00","must_change_pin":true,"token":"the-token"}`
}

// TestTheSessionsCookie is what keeps a browser signed in, and what signs it
// out.
func TestTheSessionsCookie(t *testing.T) {
	const kept = "session=the-token; Path=/; HttpOnly; Secure; SameSite=Lax"
	const gone = "session=; Path=/; Max-Age=0; HttpOnly; Secure; SameSite=Lax"
	for name, c := range map[string]struct {
		who                *identity.Principal
		method, path, body string
		cookie             string
	}{
		"until the browser closes": {nil, "POST", "/session", `{"identifier":"a","password":"b","remember":false}`, kept},
		"remembered": {
			nil, "POST", "/session", `{"identifier":"a","password":"b","remember":true}`,
			"session=the-token; Path=/; Expires=Tue, 29 Dec 2026 07:30:00 GMT; HttpOnly; Secure; SameSite=Lax",
		},
		"after a reset":              {nil, "POST", "/password/reset/a-token", `{"new_password":"another"}`, kept},
		"signing out":                {almaz, "DELETE", "/session", "", gone},
		"signing out, ended already": {nil, "DELETE", "/session", "", gone},
		"ending the session it is":   {almaz, "POST", "/me/sessions/" + almaz.SessionID.String() + "/revoke", "", gone},
		"ending another":             {almaz, "POST", "/me/sessions/" + elsewhere.String() + "/revoke", "", ""},
		"a driver, who has a token":  {nil, "POST", "/driver/login", `{"phone":"0911","pin":"2580"}`, ""},
	} {
		w := (&played{}).call(t, c.who, c.method, c.path, c.body)
		if got := w.Header().Get("Set-Cookie"); got != c.cookie || w.Code >= 300 {
			t.Errorf("%s: %d %q, want %q", name, w.Code, got, c.cookie)
		}
	}
	var out api.SignedIn
	w := (&played{}).call(t, nil, "POST", "/session", `{"identifier":"a","password":"b"}`)
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusCreated || strings.Contains(w.Body.String(), "the-token") {
		t.Errorf("%d %s: %v", w.Code, w.Body, err)
	}
}
