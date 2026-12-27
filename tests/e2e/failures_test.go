//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The failure drills (docs/migration.md, phase 5): a part of the system stops
// while people work, and nothing they did is lost. A lost node of Garage or
// RabbitMQ is scripts/machines-check.sh's, which has three of each.

// fleet is a company with drivers on the road, each with a load.
type fleet struct {
	office  *browser
	drivers []*trucker
}

type trucker struct {
	*driverApp
	phone, id, load string
	sent            int // positions
}

func newFleet(t *testing.T, company string, drivers int) *fleet {
	t.Helper()
	f := &fleet{office: signUp(t, company)}
	for i := range drivers {
		d, name := &trucker{phone: phoneNumber()}, fmt.Sprintf("Driver %c", 'A'+i)
		p := f.office.post("/app/drivers", url.Values{"full_name": {name}, "phone": {d.phone}})
		pin := secretRe.FindStringSubmatch(p.Body)
		if p.Status != http.StatusOK || pin == nil {
			t.Fatalf("adding a driver: status %d %s", p.Status, errorText(p.Body))
		}
		d.id = optionFor(t, f.office.get("/app/shipments/new").Body, name)
		d.load = f.book(t, d)
		d.driverApp = driverSignIn(t, d.phone, pin[1])
		d.sync(t, map[string]any{"statuses": []map[string]any{{
			"client_id": clientID(), "shipment_id": d.load, "status": "in_transit", "recorded_at": time.Now(),
		}}})
		f.drivers = append(f.drivers, d)
	}
	return f
}

// book gives a driver a load, of which they are texted.
func (f *fleet) book(t *testing.T, d *trucker) string {
	t.Helper()
	p := f.office.mustPost("/app/shipments", url.Values{
		"priority": {"normal"}, "origin_city": {"Addis Ababa"}, "origin_address": {"Main depot"},
		"destination_city": {"Adama"}, "destination_address": {"Customer warehouse"},
		"customer_name": {"Abyssinia Traders"}, "customer_phone": {phoneNumber()},
		"cargo_description": {"Cement, 200 bags"}, "cargo_weight": {"10000"}, "driver_id": {d.id},
	})
	return strings.TrimPrefix(p.Location, "/app/shipments/")
}

// drive sends n positions, as a phone does: what the app didn't say it has
// is sent again. It returns how long the app took.
func (d *trucker) drive(t *testing.T, n int) time.Duration {
	t.Helper()
	at := time.Now().Add(-time.Duration(n) * time.Second)
	fixes := make([]map[string]any, n)
	for i := range fixes {
		fixes[i] = map[string]any{
			"client_id": fmt.Sprintf("%08x-0000-4000-8000-%012x", rand.Uint32(), rand.Int64N(1<<48)), "shipment_id": d.load,
			"lat": 9.0 - 0.0002*float64(d.sent+i), "lng": 38.7 + 0.0002*float64(d.sent+i), "recorded_at": at.Add(time.Duration(i) * time.Second),
		}
	}
	for try := 0; ; try++ {
		var res struct {
			Stored int `json:"locations_stored"`
		}
		from := time.Now()
		code := postAPI(t, "/api/v1/driver/sync", d.token, map[string]any{"device_id": d.device, "locations": fixes}, &res)
		if code == http.StatusOK && res.Stored == n {
			d.sent += n
			return time.Since(from)
		}
		if try == 5 {
			t.Fatalf("%d positions: status %d, %d stored", n, code, res.Stored)
		}
		time.Sleep(time.Second)
	}
}

// arrived waits until the database has every position sent, and none twice.
func (f *fleet) arrived(t *testing.T, d time.Duration) {
	t.Helper()
	for _, tr := range f.drivers {
		var got string
		within(t, d, fmt.Sprintf("the %d positions of a driver", tr.sent), func() bool {
			got = db(t, `SELECT count(DISTINCT client_id) FROM tracking_events WHERE driver_id = '`+tr.id+`'`)
			return got == strconv.Itoa(tr.sent)
		})
		if all := db(t, `SELECT count(*) FROM tracking_events WHERE driver_id = '`+tr.id+`'`); all != got {
			t.Errorf("%s positions stored for %s sent", all, got)
		}
	}
}

// told waits until a driver has been texted each of their loads, and returns
// how many of the texts came more than once.
func (f *fleet) told(t *testing.T, d *trucker, loads int) (again int) {
	t.Helper()
	texts := map[string]int{}
	within(t, time.Minute, fmt.Sprintf("a text for each of %d loads", loads), func() bool {
		clear(texts)
		for _, tx := range phoneOf(t, d.phone).Texts {
			if !tx.Mine && strings.Contains(tx.Body, "new shipment") {
				texts[tx.Body]++
			}
		}
		return len(texts) >= loads
	})
	for _, n := range texts {
		again += n - 1
	}
	return again
}

// db runs a query on staging's database.
func db(t *testing.T, sql string) string {
	t.Helper()
	return strings.TrimSpace(compose(t, "exec", "-T", "postgres", "psql", "-U", "logistics", "-d", "logistics", "-qtAc", sql))
}

// stop stops a service, and starts it again when the test ends if the test
// hasn't.
func stop(t *testing.T, service string) (start func()) {
	t.Helper()
	compose(t, "stop", service)
	start = sync.OnceFunc(func() { compose(t, "up", "--detach", "--no-deps", "--no-recreate", "--wait", service) })
	t.Cleanup(start)
	return start
}

// TestWithoutRedis (operations): Redis stops, and people sign in, drivers
// sync and dashboards are told as before. Only the request limits are
// counted by each instance alone.
func TestWithoutRedis(t *testing.T) {
	f := newFleet(t, "No Redis Haulage", 1)
	d := f.drivers[0]
	start := stop(t, "redis")

	again := newBrowser(t)
	if p := again.mustPost("/login", url.Values{"identifier": {f.office.email}, "password": {password}}); p.Location != "/app" {
		t.Errorf("signing in went to %q", p.Location)
	}
	live := listen(t, f.office, "/ws")
	from := time.Now()
	d.sync(t, map[string]any{"statuses": []map[string]any{{
		"client_id": clientID(), "shipment_id": d.load, "status": "arrived", "recorded_at": time.Now(),
	}}})
	if took := time.Since(from); took > 2*time.Second {
		t.Errorf("a sync took %s", took)
	}
	live.waitFor(t, "shipment", d.load, "arrived")
	d.drive(t, 20)
	f.arrived(t, 20*time.Second)
	f.book(t, d)
	f.told(t, d, 2)
	start()
}

// TestWithoutRabbitMQ (operations): RabbitMQ stops. Positions are stored
// without it, changes are saved, and what they would have told people waits
// in the database: once RabbitMQ is back each text goes out, once.
func TestWithoutRabbitMQ(t *testing.T) {
	f := newFleet(t, "No Queue Haulage", 2)
	for _, d := range f.drivers {
		f.told(t, d, 1)
	}
	live := listen(t, f.office, "/ws") // open all along
	start := stop(t, "rabbitmq")

	var slowest time.Duration
	for range 10 {
		for _, d := range f.drivers {
			slowest = max(slowest, d.drive(t, 5))
		}
	}
	t.Logf("the slowest sync without RabbitMQ took %s", slowest.Round(time.Millisecond))
	if slowest > 3*time.Second {
		t.Errorf("a sync without RabbitMQ took %s", slowest)
	}
	f.arrived(t, 5*time.Second)
	for _, d := range f.drivers {
		f.book(t, d)
		d.sync(t, map[string]any{"statuses": []map[string]any{{
			"client_id": clientID(), "shipment_id": d.load, "status": "delayed", "reason": "road_conditions", "recorded_at": time.Now(),
		}}})
	}

	start()
	for _, d := range f.drivers {
		if n := f.told(t, d, 2); n > 0 {
			t.Errorf("%d texts came twice", n)
		}
	}
	within(t, time.Minute, "every event to leave the database", func() bool {
		return db(t, `SELECT count(*) FROM event_outbox WHERE sent_at IS NULL`) == "0"
	})
	// The app listens again a moment later, and says nothing of what changed
	// meanwhile, so one change alone may be too early.
	load := f.drivers[0].load
	within(t, time.Minute, "the open dashboard to hear of a change again", func() bool {
		f.office.mustPost("/app/shipments/"+load+"/note", url.Values{"to": {"driver"}, "note": {"Are you on the way?"}})
		return live.heard(load, "message", 2*time.Second)
	})
}

// TestAWorkerKilled (operations): the worker is killed, not stopped, with
// positions and texts in its hands. Every position is stored once and every
// text goes out. A text it was sending at that moment may go out twice: it
// can't be known whether the gateway took it, and a driver told twice of a
// load is better than one not told.
func TestAWorkerKilled(t *testing.T) {
	f := newFleet(t, "Killed Worker Haulage", 3)
	const more = 3 // loads each
	ctx, enough := context.WithCancel(context.Background())
	var phones sync.WaitGroup
	for _, d := range f.drivers {
		phones.Go(func() {
			for ctx.Err() == nil {
				d.drive(t, 5)
			}
		})
	}
	// The gateway takes its time, so that the worker dies waiting for it.
	slow := func(on bool) {
		if code := sandbox(t, http.MethodPatch, "/api/faults", map[string]bool{"sms_slow": on}, nil); code != http.StatusOK {
			t.Fatalf("the gateway's speed: status %d", code)
		}
	}
	for _, d := range f.drivers {
		f.told(t, d, 1)
	}
	slow(true)
	t.Cleanup(func() { slow(false) })
	for i := range more {
		for _, d := range f.drivers {
			f.book(t, d)
		}
		if i == 0 {
			within(t, 10*time.Second, "a text being sent", func() bool {
				return db(t, `SELECT count(*) FROM sms_messages WHERE status = 'sending'`) != "0"
			})
			compose(t, "kill", "--signal", "SIGKILL", "worker")
			slow(false)
		}
	}
	time.Sleep(3 * time.Second) // work with no one to do it
	enough()
	phones.Wait()
	waiting := db(t, `SELECT count(*) FROM sms_messages WHERE status IN ('queued', 'sending')`)
	compose(t, "up", "--detach", "--no-deps", "--no-recreate", "--wait", "worker")

	f.arrived(t, time.Minute)
	// A text that was being sent is the dead worker's for five minutes more:
	// here they pass at once.
	inHand := db(t, `WITH passed AS (UPDATE sms_messages SET next_attempt_at = now() WHERE status = 'sending' RETURNING 1) SELECT count(*) FROM passed`)
	again, sent := 0, 0
	for _, d := range f.drivers {
		sent += d.sent
		again += f.told(t, d, 1+more)
	}
	t.Logf("%d positions stored once; %s texts waited, %s in the worker's hands, %d of them came twice", sent, waiting, inHand, again)
	if n, _ := strconv.Atoi(inHand); n == 0 {
		t.Error("the worker wasn't sending anything when it died: the drill shows nothing")
	} else if again > n {
		t.Errorf("%d texts came twice, more than the %d that were being sent", again, n)
	}
	for line := range strings.Lines(compose(t, "exec", "-T", "app", "kiflet", "parked")) {
		if n := strings.Fields(line); len(n) == 3 && n[2] == "parked" && n[1] != "0" {
			t.Errorf("messages were given up on: %s", line)
		}
	}
}
