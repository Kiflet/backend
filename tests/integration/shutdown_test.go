//go:build integration

package integration

import (
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/work"
	"github.com/kiflet/backend/internal/sandbox"
)

// TestStoppingWhileSending (operations): a stopping app, as on a deploy,
// sees the texts it is sending through and hands back the others it had
// taken, which the next start sends at once rather than after their
// five-minute lease.
func TestStoppingWhileSending(t *testing.T) {
	e, p := sandboxed(t, func(c *sandbox.Config) { c.Timing.Slow = 2 * time.Second })
	office := e.company("Deploy Day Freight")
	tenant := scalar[string](t, `SELECT tenant_id::text FROM users WHERE email = $1`, office.email)
	// A text that an earlier test left would take one of the places, being older.
	exec(t, `DELETE FROM sms_messages WHERE status IN ('queued', 'sending')`)
	phones := make([]string, 6) // two more than are sent at a time
	for i := range phones {
		phones[i] = phoneNumber()
	}
	state := func() string {
		return scalar[string](t, `SELECT string_agg(n || ' ' || status || ' ' || attempts, ', ' ORDER BY status)
			FROM (SELECT status, attempts, count(*) AS n FROM sms_messages WHERE phone = ANY($1) GROUP BY 1, 2) s`, phones)
	}

	// One insert, so the outbox takes them all in one batch, and a gateway
	// slow to answer, so the first four are still being sent when the app
	// stops.
	p.faults(map[string]any{"sms_slow": true})
	exec(t, `INSERT INTO sms_messages (tenant_id, direction, phone, body, purpose)
		SELECT $1, 'outbound', phone, 'Your load is on its way', 'driver_assigned' FROM unnest($2::text[]) phone`, tenant, phones)
	within(t, 10*time.Second, "the outbox taking the texts", func() bool { return state() == "6 sending 1" })
	within(t, 10*time.Second, "the first four being with the gateway", func() bool { return p.inHand.Load() == 4 })
	stopped := time.Now()
	e.stop()
	if took := time.Since(stopped); took < time.Second {
		t.Errorf("stopped after %v, without waiting for the texts being sent", took)
	}
	if got := state(); got != "2 queued 0, 4 sent 1" {
		t.Fatalf("after stopping: %s, want the four in hand sent and the others handed back untried", got)
	}
	if !scalar[bool](t, `SELECT bool_and(next_attempt_at <= NOW()) FROM sms_messages WHERE phone = ANY($1) AND status = 'queued'`, phones) {
		t.Error("the texts handed back wait out the lease")
	}

	p.faults(map[string]any{"sms_slow": false})
	e.work()
	within(t, 5*time.Second, "the next start sending them", func() bool { return state() == "6 sent 1" })
	for _, phone := range phones {
		if n := len(p.phone(phone).from(senderID)); n != 1 {
			t.Errorf("%s received %d texts, want 1", phone, n)
		}
	}
}

// TestCodesDontWait (FR-001, FR-024): a code someone is waiting for goes
// ahead of a queue of texts to customers, however slow the gateway.
func TestCodesDontWait(t *testing.T) {
	e, p := sandboxed(t, func(c *sandbox.Config) { c.Timing.Slow = time.Second })
	office := e.company("Busy Season Freight")
	tenant := scalar[string](t, `SELECT tenant_id::text FROM users WHERE email = $1`, office.email)
	customers := make([]string, 40) // ten seconds' worth
	for i := range customers {
		customers[i] = phoneNumber()
	}
	sent := func(phones ...string) int64 {
		return scalar[int64](t, `SELECT count(*) FROM sms_messages WHERE phone = ANY($1) AND status = 'sent'`, phones)
	}
	p.faults(map[string]any{"sms_slow": true})
	exec(t, `INSERT INTO sms_messages (tenant_id, direction, phone, body, purpose)
		SELECT $1, 'outbound', phone, 'Your load is on its way', 'driver_assigned' FROM unnest($2::text[]) phone`, tenant, customers)
	e.app.Work.WakeHere(work.Texts)
	within(t, 5*time.Second, "the first texts sent", func() bool { return sent(customers...) > 0 })

	waiting := phoneNumber()
	exec(t, `INSERT INTO sms_messages (direction, phone, body, purpose, sensitive) VALUES ('outbound', $1, '123456 is your Kiflet code', 'otp', true)`, waiting)
	e.app.Work.WakeHere(work.Codes)
	within(t, 4*time.Second, "the code sent", func() bool { return sent(waiting) == 1 })
	if n := sent(customers...); n == int64(len(customers)) {
		t.Error("the code waited for every other text")
	}
	p.faults(map[string]any{"sms_slow": false})
	within(t, 10*time.Second, "the others sent", func() bool { return sent(customers...) == int64(len(customers)) })
}
