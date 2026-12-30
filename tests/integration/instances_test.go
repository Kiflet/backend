//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/pkg/broker"
	"github.com/kiflet/backend/pkg/logger"

	trackingapp "github.com/kiflet/backend/internal/modules/tracking/app"
	"github.com/kiflet/backend/internal/service"
)

// TestTwoInstances (FR-005, FR-027; audit O4): two instances of the app
// share one database. A change made on one reaches the dashboards open on
// the other, and only that company's.
func TestTwoInstances(t *testing.T) {
	first, second := newEnv(t), newEnv(t)
	office := first.company("Twin Freight")
	other := first.company("Other Freight")

	mine, theirs := office.live(), other.live()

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

// TestLiveFromTheStart (FR-027): the page fetches what it shows once its socket opens,
// so an update sent the moment it has must reach it, on a company's first dashboard
// too, whose updates this instance hadn't asked RabbitMQ for until then.
func TestLiveFromTheStart(t *testing.T) {
	e := newEnv(t, withRabbitMQ(rabbitURL(t)))
	elsewhere, err := broker.Dial(t.Context(), rabbitURL(t), logger.Discard())
	if err != nil {
		t.Fatal(err)
	}
	defer elsewhere.Close()
	for i := range 5 {
		office := e.company(fmt.Sprintf("First Look Freight %d", i))
		live := office.live()
		if err := elsewhere.PublishLive(t.Context(), office.tenant(), []byte(`{"type":"shipment","data":{"id":"first"}}`)); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-live:
			if got != "shipment first" {
				t.Errorf("company %d: the first update is %q", i, got)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("company %d: what changed as its first dashboard opened never reached it", i)
		}
	}
}

// TestLiveUpdatesByRole (FR-004, FR-027; audit P1): a payment's live update
// reaches the company's admins and not its dispatchers, who still get the
// shipments'.
func TestLiveUpdatesByRole(t *testing.T) {
	e := newEnv(t)
	admin := e.company("Live Roles Freight")
	dispatcher := admin.dispatcher()

	adminLive, dispatcherLive := admin.live(), dispatcher.live()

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

	send(0, 9.01, now.Add(-2*time.Minute))
	send(0, 9.02, now.Add(-time.Minute))
	send(1, 8.95, now.Add(-time.Minute))
	send(0, 9.50, now.Add(-time.Hour))
	e.app.Live.Publish(t.Context())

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
					Drivers []trackingapp.Truck `json:"drivers"`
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
