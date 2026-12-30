//go:build integration

package integration

import (
	"net/http"
	"testing"

	"github.com/kiflet/backend/internal/platform/api"
)

// TestOldSessionsEndOrNothingChanges (FR-001, FR-002): a new password or PIN
// goes together with the end of the sessions opened with the old one, and so
// does a driver's sign-in on another phone. When those sessions can't be
// ended, nothing has changed and the person is told, rather than whoever
// knew the old one staying signed in unseen.
func TestOldSessionsEndOrNothingChanges(t *testing.T) {
	e := newEnv(t)
	office := e.company("Sessions Freight")
	elsewhere := e.signInAs(office.email, "correct-horse-1")
	id, phone, pin := office.addDriver("Two Phones")
	first := e.signIn(phone, pin) // chooses 4826
	fault := map[string]string{expectFault: "1"}
	status := func(path string, body map[string]string) int {
		code, _ := e.apiSending("POST", "/api/v1/driver/"+path, "", fault, body, nil)
		return code
	}
	works := func(d *driverApp) bool {
		_, code := d.sync(api.SyncRequest{})
		return code == http.StatusOK
	}

	// These two people's sessions can't be ended.
	exec(t, `CREATE FUNCTION test_keep_sessions() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF NEW.revoked_at IS NOT NULL AND NEW.user_id::text = ANY(TG_ARGV) THEN RAISE EXCEPTION 'not today'; END IF;
		RETURN NEW; END $$`)
	dropped := false
	drop := func() {
		if !dropped {
			exec(t, `DROP FUNCTION test_keep_sessions CASCADE`)
			dropped = true
		}
	}
	defer drop()
	admin := scalar[string](t, `SELECT id::text FROM users WHERE email = $1`, office.email)
	exec(t, `CREATE TRIGGER test_keep_sessions BEFORE UPDATE ON sessions FOR EACH ROW EXECUTE FUNCTION test_keep_sessions('`+admin+`', '`+id+`')`)

	const chosen = "new-horse-22"
	change := fields{"current_password": "correct-horse-1", "new_password": chosen}
	office.refused("a new password", http.StatusInternalServerError, "internal", "POST", "/api/v1/me/password", fault, change)
	e.signInAs(office.email, "correct-horse-1") // still the password

	again := map[string]string{"phone": phone, "pin": "4826", "device_id": "another-phone"}
	if code := status("login", again); code != http.StatusInternalServerError {
		t.Errorf("signing in on another phone: status %d", code)
	}
	if n := scalar[int](t, `SELECT count(*)::int FROM sessions WHERE user_id = $1`, id); n != 1 {
		t.Errorf("the driver has %d sessions, want the first phone's only", n)
	}
	if code := status("pin-reset/request", map[string]string{"phone": phone}); code != http.StatusOK {
		t.Fatalf("asking for a code: status %d", code)
	}
	reset := map[string]string{"phone": phone, "code": e.code(phone), "pin": "7391", "device_id": "another-phone"}
	if code := status("pin-reset/confirm", reset); code != http.StatusInternalServerError {
		t.Errorf("a new PIN: status %d", code)
	}
	if !works(first) {
		t.Error("the first phone was signed out, though nothing changed")
	}

	// Now they can.
	drop()
	office.call(http.StatusOK, "POST", "/api/v1/me/password", change, nil)
	office.me()
	elsewhere.refused("the other browser", http.StatusUnauthorized, "unauthorized", "GET", "/api/v1/me", nil, nil)
	if code := status("login", map[string]string{"phone": phone, "pin": "7391", "device_id": "another-phone"}); code == http.StatusOK {
		t.Error("the PIN that was refused works")
	}
	if code := status("login", again); code != http.StatusOK {
		t.Errorf("signing in on another phone: status %d", code)
	}
	if works(first) {
		t.Error("the first phone is still signed in")
	}
}
