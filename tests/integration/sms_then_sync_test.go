//go:build integration

package integration

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/service"
)

// textedTrip is a load booked three hours ago, whose driver has been
// without data since: they tell the office by SMS, and their app sends what
// it kept once it can.
type textedTrip struct {
	t          *testing.T
	e          *env
	office     *browser
	d          *driverApp
	phone      string
	shipmentID string
	tracking   string
	booked     time.Time
}

func newTextedTrip(t *testing.T, name string) *textedTrip {
	t.Helper()
	e := newEnv(t)
	office := e.company(name)
	driverID, phone, pin := office.addDriver("Abel Tadesse")
	shipmentID, tracking := office.book("Addis Ababa", "Adama", driverID)
	tx, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	for _, sql := range []string{
		`SELECT set_config('kiflet.purge', 'on', true)`,
		`UPDATE shipment_events SET occurred_at = occurred_at - interval '3 hours', created_at = created_at - interval '3 hours' WHERE shipment_id = '` + shipmentID + `'`,
		`UPDATE shipments SET status_changed_at = status_changed_at - interval '3 hours', created_at = created_at - interval '3 hours' WHERE id = '` + shipmentID + `'`,
	} {
		if _, err := tx.Exec(context.Background(), sql); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
	return &textedTrip{t: t, e: e, office: office, d: e.signIn(phone, pin), phone: phone,
		shipmentID: shipmentID, tracking: tracking, booked: time.Now().Add(-3 * time.Hour)}
}

// text sends the code for this load by SMS, and checks what came of it.
func (r *textedTrip) text(code, outcome string) {
	r.t.Helper()
	var out service.InboundResult
	body := map[string]string{"from": r.phone, "message": "ET " + r.tracking[len(r.tracking)-4:] + " " + code}
	if status := r.e.api("POST", "/api/callbacks/sms/inbound", "", body, &out); status != http.StatusOK || out.Outcome != outcome {
		r.t.Fatalf("text %q: status %d, %+v, want %s", code, status, out, outcome)
	}
	time.Sleep(2 * time.Millisecond) // the next text comes later
}

// move is a tap in the app, minutes after the booking.
func (r *textedTrip) move(status string, minutes int) service.SyncStatus {
	return service.SyncStatus{ClientID: clientID(), ShipmentID: r.shipmentID, Status: status, RecordedAt: r.at(minutes)}
}

func (r *textedTrip) at(minutes int) time.Time {
	return r.booked.Add(time.Duration(minutes) * time.Minute)
}

// send syncs the moves, twice, since a phone sends them again when the
// answer is lost: each is accepted both times.
func (r *textedTrip) send(moves ...service.SyncStatus) {
	r.t.Helper()
	for attempt := range 2 {
		resp, code := r.d.sync(service.SyncRequest{Statuses: moves})
		if code != http.StatusOK || len(resp.Results) != len(moves) {
			r.t.Fatalf("attempt %d: status %d, results %+v", attempt+1, code, resp.Results)
		}
		for i, res := range resp.Results {
			if !res.OK {
				r.t.Errorf("attempt %d: %s: %+v, want ok", attempt+1, moves[i].Status, res)
			}
		}
	}
}

func (r *textedTrip) wantStatus(want string) {
	r.t.Helper()
	if got := scalar[string](r.t, `SELECT status FROM shipments WHERE id = $1`, r.shipmentID); got != want {
		r.t.Errorf("status %q, want %q", got, want)
	}
}

// wantTime checks one of the load's times, in minutes after the booking.
func (r *textedTrip) wantTime(column string, minutes int) {
	r.t.Helper()
	got := scalar[time.Time](r.t, `SELECT `+column+` FROM shipments WHERE id = $1`, r.shipmentID)
	if d := got.Sub(r.at(minutes)).Abs(); d > 5*time.Second {
		r.t.Errorf("%s is %s from minute %d", column, d, minutes)
	}
}

func (r *textedTrip) count(where string) int64 {
	r.t.Helper()
	return scalar[int64](r.t, `SELECT count(*) FROM shipment_events WHERE shipment_id = $1 AND `+where, r.shipmentID)
}

// TestTextedStartKeepsTheArrival (FR-024, FR-040): a driver starts and
// arrives without data, then texts only the start. The text comes after the
// arrival was made, but is about the move before it: the arrival stands, and
// the trip began when the phone says.
func TestTextedStartKeepsTheArrival(t *testing.T) {
	r := newTextedTrip(t, "Texted Start Freight")
	r.text("1", "recorded")
	eta := scalar[time.Time](t, `SELECT estimated_delivery FROM shipments WHERE id = $1`, r.shipmentID)
	r.send(r.move("in_transit", 10), r.move("arrived", 130))

	r.wantStatus("arrived")
	r.wantTime("picked_up_at", 10)
	r.wantTime("status_changed_at", 130)
	if n := r.count(`event_type = 'conflict'`); n != 0 {
		t.Errorf("%d conflicts, want none", n)
	}
	if n := r.count(`event_type = 'status_updated' AND to_status = 'in_transit' AND source = 'app'`); n != 1 {
		t.Errorf("the start is dated %d times in the history, want once", n)
	}
	// Expected that much sooner too.
	now := scalar[time.Time](t, `SELECT estimated_delivery FROM shipments WHERE id = $1`, r.shipmentID)
	if sooner := eta.Sub(now); sooner < 168*time.Minute || sooner > 172*time.Minute {
		t.Errorf("expected %s sooner, want about 170 minutes", sooner)
	}

	// The customer sees one start, before the arrival; the office, both
	// reports of it.
	page := r.e.browser().get("/track/" + r.tracking).Body
	started, arrived := `<p class="tl-title">In transit</p>`, `<p class="tl-title">Arrived`
	if n := strings.Count(page, started); n != 1 || strings.Index(page, started) > strings.Index(page, arrived) {
		t.Errorf("the tracking page says %d times that the load left, or after it arrived", n)
	}
	if page := r.office.get("/app/shipments/" + r.shipmentID).Body; !strings.Contains(page, "First told by SMS") {
		t.Error("the shipment's page doesn't say the start was told by SMS first")
	}
	if n := scalar[int64](t, `SELECT count(*) FROM alerts WHERE shipment_id = $1`, r.shipmentID); n != 0 {
		t.Errorf("%d alerts, want none", n)
	}
}

// TestTextedMovesAreNotConflicts (FR-024, FR-040): every move made without
// data was texted as well. The sync brings the same moves: nothing is
// refused, nor told to the office again, but the delay's reason, which a
// text can't give, is new.
func TestTextedMovesAreNotConflicts(t *testing.T) {
	r := newTextedTrip(t, "Texted Moves Freight")
	r.text("1", "recorded")
	r.text("2", "recorded")
	delay := r.move("delayed", 60)
	delay.Reason = "traffic"
	r.send(r.move("in_transit", 10), delay)

	r.wantStatus("delayed")
	r.wantTime("picked_up_at", 10)
	r.wantTime("status_changed_at", 60)
	if got := scalar[string](t, `SELECT status_reason FROM shipments WHERE id = $1`, r.shipmentID); got != "traffic" {
		t.Errorf("reason %q, want the app's", got)
	}
	if n := scalar[int64](t, `SELECT count(*) FROM alerts WHERE shipment_id = $1 AND alert_type = 'delay_reported' AND acknowledged_at IS NULL`, r.shipmentID); n != 1 {
		t.Errorf("%d open delay alerts, want the one with the reason", n)
	}
	if n := r.count(`event_type = 'conflict'`); n != 0 {
		t.Errorf("%d conflicts, want none", n)
	}

	// The trip goes on from there.
	r.send(r.move("in_transit", 90), r.move("arrived", 130))
	r.wantStatus("arrived")
	r.wantTime("status_changed_at", 130)
	r.wantTime("picked_up_at", 10)
}

// TestEveryMoveTexted (FR-024, FR-040): a whole trip was texted, move by
// move, before the app could send it. Each of the app's moves dates the text
// that told of it, in order, and the office hears nothing twice.
func TestEveryMoveTexted(t *testing.T) {
	r := newTextedTrip(t, "Every Move Freight")
	for _, code := range []string{"1", "2", "1", "3"} {
		r.text(code, "recorded")
	}
	alerts := func() int64 {
		return scalar[int64](t, `SELECT count(*) FROM alerts WHERE shipment_id = $1`, r.shipmentID)
	}
	before := alerts()
	delay := r.move("delayed", 60)
	delay.Reason = "weather"
	back := r.move("in_transit", 90)
	back.Note = "Road open again"
	r.send(r.move("in_transit", 10), delay, back, r.move("arrived", 130))

	r.wantStatus("arrived")
	r.wantTime("picked_up_at", 10)
	r.wantTime("status_changed_at", 130)
	if n := r.count(`event_type = 'conflict'`); n != 0 {
		t.Errorf("%d conflicts, want none", n)
	}
	if n := r.count(`event_type = 'status_updated' AND source = 'app'`); n != 4 {
		t.Errorf("%d texts dated, want 4", n)
	}
	if n := alerts(); n != before {
		t.Errorf("%d alerts more, want none", n-before)
	}
}

// TestTextOvertakesAnUnsentMove (FR-024, FR-040): the driver's text is their
// latest word. A move it doesn't mention, made before it, is kept in the
// history without rolling the load back or being called refused.
func TestTextOvertakesAnUnsentMove(t *testing.T) {
	r := newTextedTrip(t, "Overtaken Freight")
	r.send(r.move("in_transit", 10))
	r.text("3", "recorded")
	problem := r.move("issue", 60)
	problem.Reason = "breakdown"
	r.send(problem)

	r.wantStatus("arrived")
	if n := r.count(`event_type = 'conflict' AND to_status = 'issue' AND note LIKE '%by SMS%'`); n != 1 {
		t.Errorf("the problem is in the history %d times, want once", n)
	}
	// The office never heard of it.
	if n := scalar[int64](t, `SELECT count(*) FROM alerts WHERE shipment_id = $1 AND alert_type = 'sync_conflict'`, r.shipmentID); n != 1 {
		t.Errorf("%d alerts about the problem, want 1", n)
	}
}

// TestOfficeStillWinsOverATextedMove (FR-040): a text doesn't open the way
// for a move made before the office's own change.
func TestOfficeStillWinsOverATextedMove(t *testing.T) {
	r := newTextedTrip(t, "Office First Freight")
	r.office.mustPost("/app/shipments/"+r.shipmentID+"/status", url.Values{"status": {"in_transit"}})
	r.text("3", "recorded")
	delay := r.move("delayed", 60)
	delay.Reason = "traffic"
	resp, _ := r.d.sync(service.SyncRequest{Statuses: []service.SyncStatus{delay}})
	if len(resp.Results) != 1 || resp.Results[0].OK || resp.Results[0].Code != "stale" {
		t.Errorf("a delay from before the office's change: %+v, want stale", resp.Results)
	}
	r.wantStatus("arrived")
}
