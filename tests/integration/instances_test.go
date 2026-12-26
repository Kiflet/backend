//go:build integration

package integration

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/kiflet/backend/internal/service"
)

// live opens a dashboard's live updates on the browser's own instance and
// returns the update types it receives, with the shipment each is about.
func (b *browser) live() <-chan string {
	b.e.t.Helper()
	raw, out := b.liveRaw(), make(chan string, 64)
	go func() {
		defer close(out)
		for msg := range raw {
			var m struct {
				Type string `json:"type"`
				Data struct {
					ID string `json:"id"`
				} `json:"data"`
			}
			if json.Unmarshal(msg, &m) == nil {
				out <- m.Type + " " + m.Data.ID
			}
		}
	}()
	return out
}

// liveRaw is live with each update as it was sent.
func (b *browser) liveRaw() <-chan []byte {
	b.e.t.Helper()
	return b.liveAt("/app/live")
}

// liveAt is liveRaw on either address of the live socket.
func (b *browser) liveAt(path string) <-chan []byte {
	b.e.t.Helper()
	dialer := websocket.Dialer{Jar: b.c.Jar, HandshakeTimeout: 5 * time.Second}
	conn, res, err := dialer.Dial("ws"+strings.TrimPrefix(b.e.srv.URL, "http")+path, http.Header{"Origin": {b.e.srv.URL}})
	if err != nil {
		status := 0
		if res != nil {
			status = res.StatusCode
		}
		b.e.t.Fatalf("live updates: %v (status %d)", err, status)
	}
	b.e.t.Cleanup(func() { conn.Close() })
	out := make(chan []byte, 64)
	go func() {
		defer close(out)
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			out <- raw
		}
	}()
	return out
}

// on is the same signed-in browser, sending its requests to another
// instance of the app.
func (b *browser) on(e *env) *browser {
	return &browser{e: e, c: b.c, email: b.email, phone: b.phone}
}

// TestTwoInstances (FR-005, FR-027; audit O4): two instances of the app
// share one database. A change made on one reaches the dashboards open on
// the other, and only that company's.
func TestTwoInstances(t *testing.T) {
	first, second := newEnv(t), newEnv(t)
	office := first.company("Twin Freight")
	other := first.company("Other Freight")

	mine, theirs := office.live(), other.live()
	time.Sleep(200 * time.Millisecond) // the hub registers both

	// Signed in on the first, working on the second: the session is the
	// database's, not an instance's.
	id, _ := office.on(second).book("Addis Ababa", "Adama", "")

	want := "shipment " + id
	deadline := time.After(5 * time.Second)
	for got := ""; got != want; {
		select {
		case m, ok := <-mine:
			if !ok {
				t.Fatal("the live updates closed")
			}
			got = m
		case <-deadline:
			t.Fatalf("the dashboard on the first instance had no %q from the second", want)
		}
	}
	select {
	case m := <-theirs:
		t.Errorf("another company's dashboard was sent %q", m)
	case <-time.After(300 * time.Millisecond):
	}
}

// TestLiveUpdatesByRole (FR-004, FR-027; audit P1): a payment's live update
// reaches the company's admins and not its dispatchers, who still get the
// shipments'.
func TestLiveUpdatesByRole(t *testing.T) {
	e := newEnv(t)
	admin := e.company("Live Roles Freight")
	email := "dispatch" + phoneNumber() + "@example.et"
	p := admin.post("/app/team", url.Values{"full_name": {"Dawit Bekele"}, "email": {email}, "phone": {phoneNumber()}, "role": {"dispatcher"}})
	m := secretRe.FindStringSubmatch(p.Body)
	if m == nil {
		t.Fatalf("add dispatcher: status %d %s", p.Status, errorText(p.Body))
	}
	dispatcher := e.browser()
	dispatcher.mustPost("/login", url.Values{"identifier": {email}, "password": {strings.TrimSpace(m[1])}})
	dispatcher.mustPost("/app/account/password", url.Values{
		"current_password": {strings.TrimSpace(m[1])}, "new_password": {"dispatch-pass-9"}, "confirm_password": {"dispatch-pass-9"},
	})

	adminLive, dispatcherLive := admin.live(), dispatcher.live()
	time.Sleep(200 * time.Millisecond) // the hub registers both

	// A payment declined at the checkout, then a load booked.
	invoiceID := admin.choose("business", "monthly")
	admin.confirmEmail()
	_, checkout := admin.startPayment(invoiceID)
	e.answer(checkout, "decline")
	shipment, _ := admin.book("Addis Ababa", "Adama", "")

	seen := func(live <-chan string, until string) []string {
		t.Helper()
		var got []string
		deadline := time.After(5 * time.Second)
		for {
			select {
			case msg, ok := <-live:
				if !ok {
					t.Fatal("the live updates closed")
				}
				got = append(got, strings.Fields(msg)[0])
				if msg == until {
					return got
				}
			case <-deadline:
				t.Fatalf("no %q among %v", until, got)
			}
		}
	}
	if got := seen(adminLive, "shipment "+shipment); !slices.Contains(got, "payment") {
		t.Errorf("the admin's live updates %v have no payment", got)
	}
	if got := seen(dispatcherLive, "shipment "+shipment); slices.Contains(got, "payment") || slices.Contains(got, "invoice") {
		t.Errorf("the dispatcher was sent billing updates: %v", got)
	}
}

// TestLivePositions (FR-026, FR-027): where a company's trucks have moved to
// reaches its dashboards in one update, the newest position of each, and no
// other company's. What a phone saved while it was offline moves nobody back.
func TestLivePositions(t *testing.T) {
	e := newEnv(t)
	office, other := e.company("Moving Freight"), e.company("Watching Freight")
	var phones []*driverApp
	var loads []string
	for _, name := range []string{"Hana Girma", "Abebe Kebede"} {
		driverID, phone, pin := office.addDriver(name)
		id, _ := office.book("Addis Ababa", "Adama", driverID)
		phones, loads = append(phones, e.signIn(phone, pin)), append(loads, id)
	}
	now := time.Now().Truncate(time.Second)
	send := func(i int, lat float64, at time.Time) {
		t.Helper()
		resp, _ := phones[i].sync(service.SyncRequest{Locations: []service.SyncLocation{{ClientID: clientID(), ShipmentID: loads[i], Lat: lat, Lng: 38.75, RecordedAt: at}}})
		if resp.LocationsStored != 1 {
			t.Fatalf("%d positions stored, want 1", resp.LocationsStored)
		}
	}
	mine, theirs := office.liveRaw(), other.liveRaw()
	time.Sleep(200 * time.Millisecond) // the hub registers both

	send(0, 9.01, now.Add(-2*time.Minute))
	send(0, 9.02, now.Add(-time.Minute))
	send(1, 8.95, now.Add(-time.Minute))
	send(0, 9.50, now.Add(-time.Hour))
	e.svc.Tracking.PublishMoved()

	// The updates' own clock may tick between two syncs, so take them until
	// both trucks are where they should be; an update never moves one back.
	at := map[string]float64{}
	deadline := time.After(10 * time.Second)
	for at["Hana Girma"] != 9.02 || at["Abebe Kebede"] != 8.95 {
		select {
		case raw, ok := <-mine:
			if !ok {
				t.Fatal("the live updates closed")
			}
			var m struct {
				Type string `json:"type"`
				Data struct {
					Drivers []service.LivePosition `json:"drivers"`
				} `json:"data"`
			}
			if err := json.Unmarshal(raw, &m); err != nil {
				t.Fatal(err)
			}
			if m.Type != "locations" {
				continue
			}
			for _, d := range m.Data.Drivers {
				if d.Lat == 9.50 {
					t.Error("a position saved while offline moved the truck back")
				}
				at[d.Name] = d.Lat
			}
		case <-deadline:
			t.Fatalf("the dashboard has the trucks at %v", at)
		}
	}
	select {
	case m := <-theirs:
		t.Errorf("another company's dashboard was sent %s", m)
	case <-time.After(300 * time.Millisecond):
	}
}
