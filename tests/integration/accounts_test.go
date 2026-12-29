//go:build integration

package integration

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	identityapp "github.com/kiflet/backend/internal/modules/identity/app"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/service"
)

// TestDriverPINReset (FR-002): a driver who forgot their PIN gets a code by
// SMS and signs in with a new PIN; the code works once.
func TestDriverPINReset(t *testing.T) {
	e := newEnv(t)
	office := e.company("Reset Haulage")
	_, phone, pin := office.addDriver("Forgetful Driver")
	e.signIn(phone, pin)

	if code := e.api("POST", "/api/v1/driver/pin-reset/request", "", map[string]string{"phone": phone}, nil); code != http.StatusOK {
		t.Fatalf("request: status %d", code)
	}
	code := e.code(phone)

	confirm := map[string]string{"phone": phone, "code": code, "pin": "7391", "device_id": "new-phone"}
	var login struct {
		Token string `json:"token"`
	}
	if status := e.api("POST", "/api/v1/driver/pin-reset/confirm", "", confirm, &login); status != http.StatusOK || login.Token == "" {
		t.Fatalf("confirm: status %d", status)
	}
	if status := e.api("POST", "/api/v1/driver/login", "", map[string]string{"phone": phone, "pin": "7391", "device_id": "new-phone"}, nil); status != http.StatusOK {
		t.Errorf("sign in with the new PIN: status %d", status)
	}
	if status := e.api("POST", "/api/v1/driver/pin-reset/confirm", "", confirm, nil); status == http.StatusOK {
		t.Error("a used code worked a second time")
	}

	// The SMS log keeps the message but not the code.
	if body := scalar[string](t, `SELECT body FROM sms_messages WHERE phone = $1 AND sensitive ORDER BY created_at DESC LIMIT 1`, phone); strings.Contains(body, code) {
		t.Error("the code is still readable in the SMS log after sending")
	}
}

const forgotPath = "/api/v1/password/forgot"

var resetLinkRe = regexp.MustCompile(`/reset/([A-Za-z0-9_-]+)`)

// resetPath is where the link emailed to this address chooses a password.
func (e *env) resetPath(email string) string {
	e.t.Helper()
	return "/api/v1/password/reset/" + resetLinkRe.FindStringSubmatch(e.received("email", email, "/reset/").Body)[1]
}

// TestChangedEmailNeedsConfirming (FR-001): a new address has to be
// confirmed again, and links sent to the old one stop working.
func TestChangedEmailNeedsConfirming(t *testing.T) {
	e := newEnv(t)
	office := e.company("Moving Address")
	office.confirmEmail()
	e.browser().call(http.StatusOK, "POST", forgotPath, fields{"identifier": office.email}, nil)
	oldReset := e.resetPath(office.email)

	next := fmt.Sprintf("new%d@example.et", rand.IntN(1e9))
	var me api.Me
	office.call(http.StatusOK, "PATCH", "/api/v1/me", fields{"email": next}, &me)
	if me.Person.Email != next || me.Person.EmailConfirmed {
		t.Errorf("after changing the address: %+v", me.Person)
	}
	e.browser().refused("a reset link sent to the old address", http.StatusNotFound, "not_found", "GET", oldReset, nil, nil)
	link := e.received("email", next, "/verify-email/").Body

	// Asking again sends another link; both work until the address changes.
	office.call(http.StatusOK, "POST", "/api/v1/me/verify-email", nil, nil)
	e.received("email", next, "/verify-email/")
	office.call(http.StatusOK, "POST", "/api/v1/email/verify/"+verifyLinkRe.FindStringSubmatch(link)[1], nil, nil)
	if !office.me().Person.EmailConfirmed {
		t.Error("the new address isn't confirmed")
	}
}

// TestRetentionClearsAccountLinks (FR-041): expired sign-ups and old email
// links are deleted by the nightly retention job.
func TestRetentionClearsAccountLinks(t *testing.T) {
	e := newEnv(t)
	office := e.company("Tidy Transport")
	exec(t, `UPDATE email_tokens SET created_at = NOW() - INTERVAL '31 days' WHERE email = $1`, office.email)
	ph := phoneNumber()
	exec(t, `INSERT INTO pending_signups (token_hash, company, city, full_name, email, phone, password_hash, expires_at)
		VALUES ($1, 'Stale Co', 'Adama', 'Someone', $2, $3, 'x', NOW() - INTERVAL '1 minute')`, "stale-"+ph, ph+"@example.et", ph)

	if err := e.svc.Jobs.Retention(everyone); err != nil {
		t.Fatal(err)
	}
	if n := scalar[int64](t, `SELECT COUNT(*) FROM email_tokens WHERE email = $1`, office.email); n != 0 {
		t.Errorf("%d old email links kept", n)
	}
	if n := scalar[int64](t, `SELECT COUNT(*) FROM pending_signups WHERE phone = $1`, ph); n != 0 {
		t.Error("an expired sign-up was kept")
	}
}

// TestRateLimits (FR-002): one address may try 30 sign-ins a minute, more
// than the five wrong passwords that lock an account, and signing in doesn't
// use up its allowance for what texts a code, which is 10.
func TestRateLimits(t *testing.T) {
	withinOneMinute(t, func(e *env) string {
		b := e.browser()
		signIn := func(who string) int {
			status, _ := b.api("POST", "/api/v1/session", nil, fields{"identifier": who, "password": "wrong-password"}, nil)
			return status
		}
		for i := range 30 {
			if status := signIn(fmt.Sprintf("nobody%d@example.et", i)); status != http.StatusUnauthorized {
				return fmt.Sprintf("sign-in %d: status %d, want it refused for the password", i+1, status)
			}
		}
		if status := signIn("nobody@example.et"); status != http.StatusTooManyRequests {
			return fmt.Sprintf("the 31st sign-in in a minute: status %d, want 429", status)
		}
		var api apiFault
		code, h := e.apiWithHeaders("POST", "/api/v1/driver/login", "", map[string]string{"phone": phoneNumber(), "pin": "1234", "device_id": "d"}, &api)
		if code != http.StatusTooManyRequests || api.Error.Code != "rate_limited" {
			return fmt.Sprintf("a driver signing in from the same address: status %d %q, want 429", code, api.Error.Code)
		}
		if h.Get("Retry-After") != "60" || api.Error.RequestID == "" || api.Error.RequestID != h.Get("X-Request-Id") {
			return fmt.Sprintf("the API's 429: Retry-After %q, request_id %q, X-Request-Id %q", h.Get("Retry-After"), api.Error.RequestID, h.Get("X-Request-Id"))
		}

		for i := range 11 {
			want := http.StatusOK
			if i == 10 {
				want = http.StatusTooManyRequests
			}
			if status, _ := b.api("POST", forgotPath, nil, fields{"identifier": fmt.Sprintf("nobody%d@example.et", i)}, nil); status != want {
				return fmt.Sprintf("reset request %d in a minute: status %d, want %d", i+1, status, want)
			}
		}
		return ""
	})
}

// withinOneMinute runs a check of the rate limits, which returns what was
// wrong or nothing. The limiter counts by the minute of the wall clock, and
// its estimate drops when a new minute starts, so the check's requests have
// to land inside one. On a busy machine they may not: a check that failed
// after crossing into a new minute has shown nothing, and is run again from
// the start of a minute, on a fresh copy of the app whose counts are empty.
func withinOneMinute(t *testing.T, check func(e *env) string) {
	t.Helper()
	minute := func() time.Time { return time.Now().Truncate(time.Minute) }
	// The refused passwords take seconds: start early in a minute.
	if left := time.Until(minute().Add(time.Minute)); left < 20*time.Second {
		time.Sleep(left)
	}
	for attempt := 1; ; attempt++ {
		started := minute()
		problem := check(newEnv(t))
		if problem == "" {
			return
		}
		if minute().Equal(started) || attempt == 3 {
			t.Fatal(problem)
		}
		t.Logf("attempt %d ran into a new minute (%s): trying again", attempt, problem)
		time.Sleep(time.Until(minute().Add(time.Minute)))
	}
}

// TestLockoutStartsAgainAfterExpiry (FR-002; R1): once a lockout has
// expired, one mistyped PIN doesn't lock the account again, and the right
// PIN works.
func TestLockoutStartsAgainAfterExpiry(t *testing.T) {
	e := newEnv(t)
	office := e.company("Lockout Logistics")
	_, phone, pin := office.addDriver("Abebe Kebede")
	e.signIn(phone, pin) // the driver's PIN is now 4826
	login := func(pin string) int {
		return e.api("POST", "/api/v1/driver/login", "", map[string]string{"phone": phone, "pin": pin, "device_id": "d1"}, nil)
	}
	for i := 1; i <= 4; i++ {
		if code := login("0000"); code != http.StatusUnauthorized {
			t.Fatalf("wrong PIN %d: status %d", i, code)
		}
	}
	if code := login("0000"); code != http.StatusForbidden {
		t.Fatalf("fifth wrong PIN: status %d, want the lockout", code)
	}
	exec(t, `UPDATE users SET locked_until = NOW() - INTERVAL '1 second' WHERE phone = $1`, phone)
	if code := login("0000"); code != http.StatusUnauthorized {
		t.Errorf("a mistype after the lock expired: status %d, want 401", code)
	}
	if code := login("4826"); code != http.StatusOK {
		t.Errorf("the right PIN after the lock expired: status %d", code)
	}
}

// TestUnconfirmedStaffEmailGetsNoReset (FR-002; R5): an address an admin
// typed in for a colleague, never confirmed, gets no reset link.
func TestUnconfirmedStaffEmailGetsNoReset(t *testing.T) {
	e := newEnv(t)
	email, _, _ := e.company("Typo Transport").addStaff("Dawit Bekele", "admin")
	e.browser().call(http.StatusOK, "POST", forgotPath, fields{"identifier": email}, nil)
	if n := scalar[int64](t, `SELECT COUNT(*) FROM emails WHERE to_address = $1 AND purpose = 'password_reset'`, email); n != 0 {
		t.Errorf("%d reset links queued for an unconfirmed address", n)
	}
}

// TestWrongAppNeedsTheRightCredential (FR-002; S5): being told to use the
// other app takes that app's credential, so a number alone reveals nothing.
func TestWrongAppNeedsTheRightCredential(t *testing.T) {
	e := newEnv(t)
	office := e.company("Two Doors")
	_, driverPhone, pin := office.addDriver("Kebede Alemu")
	e.signIn(driverPhone, pin)

	b := e.browser()
	b.refused("a driver's number with a wrong password", http.StatusUnauthorized, "unauthorized", "POST", "/api/v1/session", nil,
		fields{"identifier": driverPhone, "password": "not-the-pin"})
	b.refused("a driver's number with their PIN", http.StatusForbidden, "wrong_app", "POST", "/api/v1/session", nil,
		fields{"identifier": driverPhone, "password": "4826"})

	var res struct {
		Error struct{ Message string } `json:"error"`
	}
	driverLogin := func(pin string) int {
		res.Error.Message = ""
		return e.api("POST", "/api/v1/driver/login", "", map[string]string{"phone": office.phone, "pin": pin, "device_id": "d"}, &res)
	}
	if code := driverLogin("1357"); code != http.StatusUnauthorized || strings.Contains(res.Error.Message, "office") {
		t.Errorf("an office number with a wrong PIN: status %d, %q", code, res.Error.Message)
	}
	if code := driverLogin("correct-horse-1"); code != http.StatusUnauthorized || !strings.Contains(res.Error.Message, "office account") {
		t.Errorf("an office number with its password: status %d, %q", code, res.Error.Message)
	}
}

// TestFailedSignupKeepsItsCode (FR-001; S5, L10): a sign-up whose email has
// an account is refused only after the code, which isn't used up: whoever
// asks learns it only with the phone in their hand.
func TestFailedSignupKeepsItsCode(t *testing.T) {
	e := newEnv(t)
	taken := e.company("Early Bird").email
	phone, b := phoneNumber(), e.browser()
	b.call(http.StatusCreated, "POST", "/api/v1/signup", fields{
		"company": "Late Bird", "city": "Addis Ababa", "full_name": "Late Owner",
		"email": taken, "phone": phone, "password": ownersPassword,
	}, nil)
	var fault apiFault
	b.callFrom("/signup", http.StatusBadRequest, "POST", "/api/v1/signup/verify", fields{"code": e.code(phone)}, &fault)
	if !strings.Contains(fault.Error.Message, "already registered") {
		t.Errorf("the refusal: %+v", fault.Error)
	}
	if !scalar[bool](t, `SELECT consumed_at IS NULL FROM verification_codes WHERE phone = $1 AND purpose = 'signup'`, phone) {
		t.Error("the code was used up by a sign-up that failed")
	}
}

// TestPhoneTakenElsewhereIsExplained (FR-031; W7): a number used at another
// company gets a message that says so, without naming it.
func TestPhoneTakenElsewhereIsExplained(t *testing.T) {
	e := newEnv(t)
	_, phone, _ := e.company("First Haulage").addDriver("Shared Driver")
	why := e.company("Second Haulage").invalid("a number taken at another company", "phone", "POST", "/api/v1/drivers",
		fields{"full_name": "Shared Driver", "phone": phone})
	if !strings.Contains(why, "another company") || strings.Contains(why, "First Haulage") {
		t.Errorf("the refusal: %q", why)
	}
}

// TestLiveFeedSessionCheck (FR-003; S3): what the live feed asks every half
// minute. A session stops letting its holder in on sign-out, deactivation
// or the company's suspension, and the feed is then closed.
func TestLiveFeedSessionCheck(t *testing.T) {
	e := newEnv(t)
	ctx := everyone
	office := e.company("Live Feed Logistics")
	sessions := identityapp.NewSessions(identityapp.SessionsDeps{DB: pool})
	session := scalar[uuid.UUID](t, `SELECT s.id FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE u.email = $1 AND s.revoked_at IS NULL ORDER BY s.created_at DESC LIMIT 1`, office.email)
	active := func(want bool, when string) {
		t.Helper()
		ok, err := sessions.Active(ctx, session)
		if err != nil {
			t.Fatal(err)
		}
		if ok != want {
			t.Errorf("%s: session active %v, want %v", when, ok, want)
		}
	}
	active(true, "signed in")
	exec(t, `UPDATE tenants SET is_active = false WHERE id = $1`, office.tenant())
	active(false, "company suspended")
	exec(t, `UPDATE tenants SET is_active = true WHERE id = $1`, office.tenant())
	active(true, "company reinstated")
	exec(t, `UPDATE users SET is_active = false WHERE email = $1`, office.email)
	active(false, "deactivated")
	exec(t, `UPDATE users SET is_active = true WHERE email = $1`, office.email)
	active(true, "reactivated")
	office.call(http.StatusOK, "DELETE", "/api/v1/session", nil, nil)
	active(false, "signed out")
}

// TestDriversBehindOneAddress (FR-002): the driver app's API counts each
// driver's requests, not the address's, since a depot's phones may all reach
// the internet through one carrier address.
func TestDriversBehindOneAddress(t *testing.T) {
	withinOneMinute(t, func(e *env) string {
		office := e.company("Shared Address Freight")
		var phones []*driverApp
		for _, name := range []string{"Hana Girma", "Abebe Kebede", "Tigist Haile"} {
			_, phone, pin := office.addDriver(name)
			phones = append(phones, e.signIn(phone, pin))
		}
		// 870 syncs in a minute from one address, more than the address's
		// general allowance of 600, and close to each phone's own of 300
		// (signing in made a request or two).
		for i := range 290 {
			for n, d := range phones {
				if _, code := d.sync(service.SyncRequest{}); code != http.StatusOK {
					return fmt.Sprintf("sync %d from phone %d: status %d", i+1, n+1, code)
				}
			}
		}
		// One phone going on runs into its own allowance.
		for i := range 11 {
			if _, code := phones[0].sync(service.SyncRequest{}); code == http.StatusTooManyRequests {
				return ""
			} else if code != http.StatusOK {
				return fmt.Sprintf("sync %d more: status %d", i+1, code)
			}
		}
		return "a phone's 301st request in a minute was taken, want 429"
	})
}
