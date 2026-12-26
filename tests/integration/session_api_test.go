//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/kiflet/backend/internal/platform/api"
)

// Signing in, signing up, choosing a new password and the dashboard's
// frame through the API (Kiflet/web's waves W3 and 2). Every answer is
// checked against the specification by newEnv.

// api calls the API as the browser: with its cookies, keeping those it is
// given.
func (b *browser) api(method, path string, headers map[string]string, body, out any) (int, http.Header) {
	b.e.t.Helper()
	var r io.Reader
	kind := "application/json"
	switch f := body.(type) {
	case nil:
	case csvFile:
		kind, r = "text/csv", strings.NewReader(string(f))
	case []byte:
		kind, r = http.DetectContentType(f), bytes.NewReader(f)
	default:
		buf, _ := json.Marshal(body)
		r = bytes.NewReader(buf)
	}
	req, _ := http.NewRequest(method, b.e.srv.URL+path, r)
	req.Header.Set("Content-Type", kind)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := b.c.Do(req)
	if err != nil {
		b.e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			b.e.t.Fatalf("%s %s: decode %q: %v", method, path, raw, err)
		}
	}
	return res.StatusCode, res.Header
}

// me is GET /me, which must answer.
func (b *browser) me() api.Me {
	b.e.t.Helper()
	var me api.Me
	if status, _ := b.api("GET", "/api/v1/me", nil, nil, &me); status != http.StatusOK {
		b.e.t.Fatalf("GET /me: status %d", status)
	}
	return me
}

// refused checks that a call is refused with this status and code.
func (b *browser) refused(what string, status int, code, method, path string, headers map[string]string, body any) apiFault {
	b.e.t.Helper()
	var fault apiFault
	if got, _ := b.api(method, path, headers, body, &fault); got != status || fault.Error.Code != code {
		b.e.t.Errorf("%s: status %d %+v, want %d %s", what, got, fault.Error, status, code)
	}
	return fault
}

// setCookie is the named cookie an answer sets.
func setCookie(t *testing.T, h http.Header, name string) *http.Cookie {
	t.Helper()
	for _, line := range h.Values("Set-Cookie") {
		if c, err := http.ParseSetCookie(line); err == nil && c.Name == name {
			return c
		}
	}
	t.Fatalf("no %s cookie in %v", name, h.Values("Set-Cookie"))
	return nil
}

func pagesOf(me api.Me) string {
	var out []string
	for _, n := range me.Navigation {
		out = append(out, n.Section+": "+strings.Join(n.Pages, " "))
	}
	return strings.Join(out, "; ")
}

// TestSessionAPI (FR-002, FR-003): one session serves the Go pages and
// Kiflet/web, whichever began or ended it, and no other site can use it.
func TestSessionAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("One Session")
	const session = "/api/v1/session"
	details := map[string]any{"identifier": office.phone, "password": "correct-horse-1"}

	// Signed in on the Go page, known to the API.
	if me := office.me(); me.Person.Name != "Owner of One Session" || me.Company == nil || me.Company.Name != "One Session" {
		t.Errorf("signed in on the Go page: %+v", me)
	}

	b := e.browser()
	// A database that doesn't answer signs nobody out.
	for _, path := range []string{"/app", "/ws"} {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r := httptest.NewRequest("GET", path, nil).WithContext(ctx)
		r.Header.Set("Cookie", "session=any")
		w := httptest.NewRecorder()
		e.srv.Config.Handler.ServeHTTP(w, r)
		if w.Code != http.StatusInternalServerError || len(w.Header().Values("Set-Cookie")) != 0 {
			t.Errorf("%s without the database: status %d, cookies %v", path, w.Code, w.Header().Values("Set-Cookie"))
		}
	}

	b.refused("nobody signed in", http.StatusUnauthorized, "unauthorized", "GET", "/api/v1/me", nil, nil)
	b.refused("nothing typed", http.StatusBadRequest, "validation_error", "POST", session, nil, map[string]any{})
	b.refused("a wrong password", http.StatusUnauthorized, "unauthorized", "POST", session, nil,
		map[string]any{"identifier": office.email, "password": "wrong-horse-1"})
	crossSite := map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://elsewhere.example"}
	b.refused("signing in from another site", http.StatusForbidden, "cross_site", "POST", session, crossSite, details)
	b.refused("with an API key", http.StatusForbidden, "forbidden", "POST", session, map[string]string{"Authorization": "Bearer kf_key"}, details)

	// Signed in through the API, known to the Go page.
	var in api.SignedIn
	status, h := b.api("POST", session, nil, details, &in)
	if status != http.StatusCreated || in.Role.Code != "admin" || in.Role.Label == "" || in.MustChangePassword || in.InvoiceId != nil {
		t.Fatalf("sign in: status %d %+v", status, in)
	}
	if c := setCookie(t, h, "session"); !c.HttpOnly || c.Path != "/" || c.SameSite != http.SameSiteLaxMode || !c.Expires.IsZero() {
		t.Errorf("the session's cookie: %+v", c)
	}
	if p := b.get("/app"); p.Status != http.StatusOK {
		t.Errorf("the Go page after signing in through the API: status %d", p.Status)
	}
	details["remember"] = true
	if _, h := e.browser().api("POST", session, nil, details, nil); time.Until(setCookie(t, h, "session").Expires) < 29*24*time.Hour {
		t.Errorf("a remembered session's cookie: %+v", setCookie(t, h, "session"))
	}

	// Signed out through the API, signed out of the Go page; but not by
	// another site.
	b.refused("signing out from another site", http.StatusForbidden, "cross_site", "DELETE", session, crossSite, nil)
	b.me()
	token := ""
	u, _ := url.Parse(e.srv.URL)
	for _, c := range b.c.Jar.Cookies(u) {
		if c.Name == "session" {
			token = c.Value
		}
	}
	if status, h := b.api("DELETE", session, nil, nil, nil); status != http.StatusOK || setCookie(t, h, "session").MaxAge >= 0 {
		t.Errorf("sign out: status %d", status)
	}
	if p := b.get("/app"); !strings.HasPrefix(p.Location, "/login") {
		t.Errorf("the Go page after signing out through the API: status %d", p.Status)
	}
	if status, h := e.apiSending("GET", "/api/v1/me", "", map[string]string{"Cookie": "session=" + token}, nil, nil); status != http.StatusUnauthorized ||
		setCookie(t, h, "session").MaxAge >= 0 {
		t.Errorf("an ended session: status %d", status)
	}
	if status, _ := b.api("DELETE", session, nil, nil, nil); status != http.StatusOK {
		t.Errorf("signing out twice: status %d", status)
	}

	// A driver is told which app is theirs, once their PIN is right.
	_, phone, pin := office.addDriver("Kebede Alemu")
	b.refused("a driver", http.StatusForbidden, "wrong_app", "POST", session, nil, map[string]any{"identifier": phone, "password": pin})

	// Five wrong passwords lock the account, for the right one too.
	for range 5 {
		b.api("POST", session, nil, map[string]any{"identifier": office.phone, "password": "wrong-horse-1"}, nil)
	}
	b.refused("a locked account", http.StatusForbidden, "account_locked", "POST", session, nil, details)
}

// TestSignupAPI (FR-001, FR-048): a company signs up through the API with
// the code texted to its admin, straight onto a plan, and the admin
// confirms their email address.
func TestSignupAPI(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	var options struct {
		Towns     []string         `json:"towns"`
		TrialDays int              `json:"trial_days"`
		Plans     []api.PlanOption `json:"plans"`
	}
	if status, _ := b.api("GET", "/api/v1/signup/options", nil, nil, &options); status != http.StatusOK || !slices.Contains(options.Towns, "Gondar") || options.TrialDays == 0 {
		t.Fatalf("options: status %d %+v", status, options)
	}
	var plans []string
	for _, p := range options.Plans {
		plans = append(plans, fmt.Sprintf("%s %d %d", p.Code, p.MonthlySantim, p.AnnualSantim))
	}
	if got := strings.Join(plans, ", "); got != "trial 0 0, starter 250000 2500000, business 900000 9000000" {
		t.Errorf("the plans: %s", got)
	}

	// Every field at fault is named at once.
	fault := b.refused("an empty form", http.StatusBadRequest, "validation_error", "POST", "/api/v1/signup", nil, map[string]any{"city": "Atlantis", "plan": "enterprise"})
	for _, f := range []string{"company", "city", "full_name", "email", "phone", "password", "plan"} {
		if fault.Error.Fields[f] == "" {
			t.Errorf("an empty form doesn't mention %s: %v", f, fault.Error.Fields)
		}
	}

	phone, email := phoneNumber(), fmt.Sprintf("owner%d@example.et", rand.IntN(1e9))
	var pending api.PendingSignup
	status, h := b.api("POST", "/api/v1/signup", nil, map[string]any{
		"company": " Gondar  Express ", "city": "gondar", "full_name": "Tigist Alemu", "email": strings.ToUpper(email),
		"phone": phone, "password": "correct-horse-1", "plan": "business",
	}, &pending)
	want := api.PendingSignup{Company: "Gondar Express", City: "Gondar", FullName: "Tigist Alemu", Email: email, Phone: phone, Plan: "business", Cycle: "monthly"}
	if status != http.StatusCreated || pending != want {
		t.Fatalf("sign up: status %d %+v, want %+v", status, pending, want)
	}
	cookie := setCookie(t, h, "signup")
	if !cookie.HttpOnly || cookie.Path != "/signup" || cookie.MaxAge != 3600 {
		t.Errorf("the sign-up's cookie: %+v", cookie)
	}
	// The web's server reads the cookie on its own pages and sends it on.
	mine := map[string]string{"Cookie": "signup=" + cookie.Value}
	if status, _ := b.api("GET", "/api/v1/signup", mine, nil, &pending); status != http.StatusOK || pending != want {
		t.Errorf("the waiting sign-up: status %d %+v", status, pending)
	}
	b.refused("no sign-up", http.StatusNotFound, "not_found", "GET", "/api/v1/signup", nil, nil)

	first := e.code(phone)
	if status, _ := b.api("POST", "/api/v1/signup/resend", mine, nil, nil); status != http.StatusOK {
		t.Fatalf("send the code again: status %d", status)
	}
	var code string
	eventually(t, "a second code", func() bool { code = e.code(phone); return code != first })
	b.refused("a code without its sign-up", http.StatusNotFound, "not_found", "POST", "/api/v1/signup/verify", nil, map[string]any{"code": code})
	if f := b.refused("the first code", http.StatusBadRequest, "validation_error", "POST", "/api/v1/signup/verify", mine, map[string]any{"code": first}); f.Error.Fields["code"] == "" {
		t.Errorf("a wrong code doesn't name its field: %+v", f)
	}
	var in api.SignedIn
	status, h = b.api("POST", "/api/v1/signup/verify", mine, map[string]any{"code": code}, &in)
	if status != http.StatusCreated || in.Role.Code != "admin" || in.InvoiceId == nil {
		t.Fatalf("verify: status %d %+v", status, in)
	}
	if setCookie(t, h, "signup").MaxAge >= 0 {
		t.Error("the finished sign-up's cookie isn't cleared")
	}
	if p := b.get("/app/billing/invoices/" + in.InvoiceId.String()); p.Status != http.StatusOK {
		t.Errorf("the first invoice's page: status %d", p.Status)
	}

	me := b.me()
	if me.Person.Email != email || me.Person.EmailConfirmed || me.Standing == nil || me.Standing.State != "trialing" ||
		me.Standing.DaysLeft != options.TrialDays || me.Standing.Action == nil || *me.Standing.Action != "choose_plan" || me.Standing.ReadOnly {
		t.Errorf("the new company's admin: %+v standing %+v", me, me.Standing)
	}
	link := verifyLinkRe.FindString(e.received("email", email, "/verify-email/").Body)
	path := "/api/v1/email/verify/" + strings.TrimPrefix(link, "/verify-email/")
	for range 2 { // opened again, it says the same
		var out struct{ Email string }
		if status, _ := e.apiSending("POST", path, "", nil, nil, &out); status != http.StatusOK || out.Email != email {
			t.Errorf("confirm the email address: status %d %+v", status, out)
		}
	}
	if !b.me().Person.EmailConfirmed {
		t.Error("the address isn't confirmed after opening its link")
	}
	b.refused("a link that was never sent", http.StatusNotFound, "not_found", "POST", "/api/v1/email/verify/nothing", nil, nil)
}

// TestPasswordResetAPI (FR-002, FR-003): someone who forgot their password
// chooses another with an emailed link or a texted code, which signs them
// in and everyone else out; nobody learns who has an account.
func TestPasswordResetAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Forgetful API")
	office.confirmEmail()
	const forgot = "/api/v1/password/forgot"
	b := e.browser()

	if f := b.refused("nothing typed", http.StatusBadRequest, "validation_error", "POST", forgot, nil, map[string]any{"identifier": "  "}); f.Error.Fields["identifier"] == "" {
		t.Errorf("nothing typed: %+v", f)
	}
	stranger := fmt.Sprintf("nobody%d@example.et", rand.IntN(1e9))
	for _, email := range []string{stranger, strings.ToUpper(office.email)} {
		var sent struct{ By, To string }
		if status, _ := b.api("POST", forgot, nil, map[string]any{"identifier": email}, &sent); status != http.StatusOK || sent.By != "email" || sent.To != strings.ToLower(email) {
			t.Fatalf("forgot %s: status %d %+v", email, status, sent)
		}
	}
	link := resetLinkRe.FindString(e.received("email", office.email, "/reset/").Body)
	path := "/api/v1/password/reset/" + strings.TrimPrefix(link, "/reset/")
	var who struct{ Name, Email string }
	if status, _ := b.api("GET", path, nil, nil, &who); status != http.StatusOK || who.Name != "Owner of Forgetful API" || who.Email != office.email {
		t.Errorf("whose link it is: status %d %+v", status, who)
	}
	if f := b.refused("a short password", http.StatusBadRequest, "validation_error", "POST", path, nil, map[string]any{"new_password": "short"}); f.Error.Fields["new_password"] == "" {
		t.Errorf("a short password doesn't name its field: %+v", f)
	}
	const chosen = "new-horse-22"
	var in api.SignedIn
	if status, _ := b.api("POST", path, nil, map[string]any{"new_password": chosen}, &in); status != http.StatusCreated || in.Role.Code != "admin" {
		t.Fatalf("reset by link: status %d %+v", status, in)
	}
	b.me()
	office.refused("the session before the reset", http.StatusUnauthorized, "unauthorized", "GET", "/api/v1/me", nil, nil)
	b.refused("the link again", http.StatusNotFound, "not_found", "GET", path, nil, nil)

	// By SMS, for someone without a confirmed address.
	var sent struct{ By, To string }
	if status, _ := b.api("POST", forgot, nil, map[string]any{"identifier": "+251" + office.phone[1:]}, &sent); status != http.StatusOK || sent.By != "sms" || sent.To != office.phone {
		t.Fatalf("forgot by phone: status %d %+v", status, sent)
	}
	phone := e.browser()
	if status, _ := phone.api("POST", "/api/v1/password/reset-phone", nil,
		map[string]any{"phone": sent.To, "code": e.code(office.phone), "new_password": "phone-horse-9"}, &in); status != http.StatusCreated {
		t.Fatalf("reset by code: status %d", status)
	}
	phone.me()
	b.refused("the session before the second reset", http.StatusUnauthorized, "unauthorized", "GET", "/api/v1/me", nil, nil)
}

// TestMe (FR-003, FR-044): each role sees its own pages, nobody sees any
// until they have replaced the password they were given, and the
// company's standing says what to do to whoever can do it.
func TestMe(t *testing.T) {
	e := newEnv(t)
	office := e.company("Frame Freight")
	const (
		dispatch = "dispatch: overview shipments drivers vehicles alerts reports"
		company  = "company: team billing settings"
		help     = "help: help"
	)
	me := office.me()
	if got := pagesOf(me); got != dispatch+"; "+company+"; "+help {
		t.Errorf("an admin's pages: %s", got)
	}
	if !slices.Equal(me.Actions, []string{"book_shipment"}) || me.TimeZone != "Africa/Addis_Ababa" || !slices.Contains(me.Simulated, "sms") {
		t.Errorf("an admin: %+v", me)
	}

	// A colleague with a password they were given.
	email := "dispatch" + phoneNumber() + "@example.et"
	p := office.post("/app/team", url.Values{"full_name": {"Dawit Bekele"}, "email": {email}, "phone": {phoneNumber()}, "role": {"dispatcher"}})
	m := secretRe.FindStringSubmatch(p.Body)
	if m == nil {
		t.Fatalf("add a dispatcher: status %d %s", p.Status, errorText(p.Body))
	}
	colleague := e.browser()
	var in api.SignedIn
	if status, _ := colleague.api("POST", "/api/v1/session", nil, map[string]any{"identifier": email, "password": strings.TrimSpace(m[1])}, &in); status != http.StatusCreated || !in.MustChangePassword {
		t.Fatalf("sign in with the password given: status %d %+v", status, in)
	}
	if me := colleague.me(); !me.MustChangePassword || len(me.Navigation) != 0 || len(me.Actions) != 0 {
		t.Errorf("before choosing a password: %+v", me)
	}
	colleague.refused("live updates before choosing a password", http.StatusForbidden, "password_change_required", "GET", "/ws", nil, nil)
	colleague.mustPost("/app/account/password", url.Values{
		"current_password": {strings.TrimSpace(m[1])}, "new_password": {"dispatch-pass-9"}, "confirm_password": {"dispatch-pass-9"},
	})
	me = colleague.me()
	if got := pagesOf(me); got != dispatch+"; "+help || me.Role.Code != "dispatcher" || len(me.Simulated) != 0 {
		t.Errorf("a dispatcher: %s %+v", got, me)
	}

	// The trial ends: nothing can be booked, and only the admin is offered
	// the way out.
	exec(t, `UPDATE tenants SET trial_ends_at = NOW() - INTERVAL '1 hour' WHERE id = $1`, office.tenant())
	if me = colleague.me(); me.Standing == nil || me.Standing.State != "trial_ended" || !me.Standing.ReadOnly || me.Standing.Action != nil || len(me.Actions) != 0 {
		t.Errorf("a dispatcher after the trial: %+v standing %+v", me, me.Standing)
	}
	if me = office.me(); me.Standing.Action == nil || *me.Standing.Action != "choose_plan" {
		t.Errorf("an admin after the trial: %+v", me.Standing)
	}

	operator := e.operator()
	me = operator.me()
	if got := pagesOf(me); got != "operator: companies billing support audit health" || me.Company != nil || me.Standing != nil || len(me.Actions) != 0 {
		t.Errorf("the operator: %s %+v", got, me)
	}
	operator.refused("a company's live updates, to the operator", http.StatusForbidden, "forbidden", "GET", "/ws", nil, nil)
}

// TestLiveSocketForTheWeb (FR-005, FR-027): Kiflet/web's address of the live
// socket sends what the Go dashboard's does, to the same people.
func TestLiveSocketForTheWeb(t *testing.T) {
	e := newEnv(t)
	office, other := e.company("Socket Freight"), e.company("Other Socket")
	mine, page, theirs := office.liveAt("/ws"), office.liveAt("/app/live"), other.liveAt("/ws")
	time.Sleep(200 * time.Millisecond) // the hub registers them
	id, _ := office.book("Addis Ababa", "Adama", "")
	for name, feed := range map[string]<-chan []byte{"/ws": mine, "/app/live": page} {
		select {
		case raw := <-feed:
			if !strings.Contains(string(raw), id) {
				t.Errorf("%s: %s", name, raw)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s: no update on the booking", name)
		}
	}
	select {
	case raw := <-theirs:
		t.Errorf("another company heard of the booking: %s", raw)
	case <-time.After(300 * time.Millisecond):
	}

	ws := "ws" + strings.TrimPrefix(e.srv.URL, "http") + "/ws"
	if _, res, err := websocket.DefaultDialer.Dial(ws, nil); err == nil || res == nil || res.StatusCode != http.StatusUnauthorized {
		t.Errorf("nobody signed in: %v", err)
	}
	dialer := websocket.Dialer{Jar: office.c.Jar, HandshakeTimeout: 5 * time.Second}
	if _, res, err := dialer.Dial(ws, http.Header{"Origin": {"https://elsewhere.example"}}); err == nil || res == nil || res.StatusCode != http.StatusForbidden {
		t.Errorf("from another site: %v", err)
	}
}
