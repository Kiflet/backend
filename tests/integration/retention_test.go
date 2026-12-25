//go:build integration

package integration

import (
	"context"
	"strings"
	"testing"
)

// TestRetentionGoesOn (operations): a part of retention that fails is
// reported, and the parts after it still do their work.
func TestRetentionGoesOn(t *testing.T) {
	e := newEnv(t)
	office := e.company("Keeping Freight")
	_, phone, pin := office.addDriver("Signed In")
	e.signIn(phone, pin)
	exec(t, `UPDATE sessions SET expires_at = NOW() - INTERVAL '8 days' WHERE user_id = (SELECT id FROM users WHERE phone = $1)`, phone)

	exec(t, `CREATE FUNCTION test_refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'not today'; END $$`)
	defer exec(t, `DROP FUNCTION test_refuse CASCADE`)
	exec(t, `CREATE TRIGGER test_refuse BEFORE DELETE ON alerts FOR EACH STATEMENT EXECUTE FUNCTION test_refuse()`)

	err := e.svc.Jobs.Retention(context.Background())
	if err == nil || !strings.Contains(err.Error(), "alerts: ") || !strings.Contains(err.Error(), "not today") {
		t.Errorf("the part that failed: %v", err)
	}
	if n := scalar[int64](t, `SELECT count(*) FROM sessions WHERE user_id = (SELECT id FROM users WHERE phone = $1)`, phone); n != 0 {
		t.Errorf("%d expired sessions left: what comes after a failure must still run", n)
	}
}
