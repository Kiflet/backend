//go:build integration

package integration

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/api"
)

// TestOverviewAPI (FR-027, AC-048.5): the dispatcher's first page through
// the API: a new company's set-up, the figures, what needs attention, each
// board, what just happened and who is free for a load.
func TestOverviewAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Overview API")
	overview := func(b *browser, board string) (out api.Overview) {
		t.Helper()
		b.call(http.StatusOK, "GET", "/api/v1/overview?board="+board, nil, &out)
		return out
	}

	o := overview(office, "")
	if o.Setup == nil || o.Setup.Vehicle || o.Setup.Driver || o.Setup.Shipment || !strings.HasSuffix(o.Setup.DriverAppUrl, "/driver") || o.Figures != (api.OverviewFigures{}) || len(o.Alerts)+len(o.Activity)+len(o.FreeDrivers) != 0 || o.Board.Tab != "active" {
		t.Errorf("a new company: %+v", o)
	}

	var truck api.VehicleDetail
	office.call(http.StatusCreated, "POST", "/api/v1/vehicles", map[string]any{"plate": "3-A 66778", "type": "trailer"}, &truck)
	busy, busyPhone, busyPIN := office.addDriver("Busy Driver")
	free, freePhone, freePIN := office.addDriver("Free Driver")
	lapsed, lapsedPhone, lapsedPIN := office.addDriver("Lapsed Driver")
	office.addDriver("Resting Driver") // never signed in, so not on duty
	office.call(http.StatusOK, "PATCH", "/api/v1/drivers/"+free, map[string]any{"vehicle_id": truck.Id}, nil)
	if o := overview(office, ""); o.Setup == nil || !o.Setup.Vehicle || !o.Setup.Driver || o.Setup.Shipment {
		t.Errorf("with a vehicle and drivers: %+v", o.Setup)
	}

	road, _ := office.book("Addis Ababa", "Adama", busy)
	waiting, _ := office.book("Hawassa", "Mojo", "")
	gone, _ := office.book("Adama", "Mojo", busy)
	app := e.signIn(busyPhone, busyPIN)
	app.status(clientID(), road, "in_transit")
	e.position(road, 8.75, 38.98, time.Minute)
	app.status(clientID(), gone, "in_transit")
	office.call(http.StatusOK, "POST", shipmentsPath+"/"+gone+"/status", map[string]any{"status": "delivered"}, nil)
	office.call(http.StatusOK, "POST", shipmentsPath+"/"+road+"/status", map[string]any{"status": "issue", "reason": "breakdown", "note": "Near Mojo"}, nil)
	exec(t, `UPDATE users SET licence_expires_on = CURRENT_DATE - 1 WHERE id = $1`, lapsed)
	e.signIn(freePhone, freePIN)
	e.signIn(lapsedPhone, lapsedPIN)
	exec(t, `INSERT INTO sync_metadata (driver_id, last_sync_at) SELECT id, now() FROM users WHERE id = ANY($1::uuid[]) ON CONFLICT (driver_id) DO UPDATE SET last_sync_at = now()`, []string{busy, free, lapsed})

	o = overview(office, "")
	if f := o.Figures; f.Active != 1 || f.OnTheRoad != 1 || f.Attention != 1 || f.Waiting != 1 || f.DeliveredToday != 1 || f.Drivers != 4 || f.OnDuty != 3 || o.Setup != nil {
		t.Errorf("the figures: %+v, set-up %+v", f, o.Setup)
	}
	at := slices.IndexFunc(o.Alerts, func(a api.Alert) bool { return a.Type.Code == "issue_reported" })
	if at < 0 || o.OpenAlerts < 1 {
		t.Fatalf("the alerts: %+v", o.Alerts)
	}
	if a := o.Alerts[at]; a.Type.Label != "Issue reported" || a.Severity.Label != "Critical" || a.Shipment == nil || a.Shipment.Id.String() != road || a.Driver == nil || orEmpty(a.Driver.Phone) == "" || a.Customer == nil || a.Resolved != nil || !slices.Equal(a.Actions, []string{"resolve"}) {
		t.Errorf("an alert: %+v", a)
	}
	if row := o.Board.Shipments; len(row) != 1 || row[0].Id.String() != road || row[0].Progress == nil || o.Board.Total != 1 || o.Board.ListTab != "active" {
		t.Errorf("the board: %+v", o.Board)
	}
	tabs := map[string]int{}
	for _, tab := range o.Board.Tabs {
		if tab.Count != nil {
			tabs[tab.Code] = *tab.Count
		}
	}
	if len(o.Board.Tabs) != 4 || len(tabs) != 3 || tabs["active"] != 1 || tabs["attention"] != 1 || tabs["waiting"] != 1 {
		t.Errorf("the board's tabs: %+v", o.Board.Tabs)
	}
	for board, want := range map[string]string{"attention": road, "waiting": waiting, "delivered": gone} {
		if rows := overview(office, board).Board.Shipments; len(rows) != 1 || rows[0].Id.String() != want {
			t.Errorf("the %s board: %+v", board, rows)
		}
	}
	if n := len(o.Activity); n < 6 || o.Activity[0].Event.Title != "Issue" || o.Activity[0].Shipment.Id.String() != road || o.Activity[n-1].Event.Title != "Shipment booked" || o.Activity[n-2].Event.Title != "Assigned to Busy Driver" {
		t.Errorf("the activity: %+v", o.Activity)
	}
	if o.FreeDriverCount != 1 || len(o.FreeDrivers) != 1 || o.FreeDrivers[0].Id.String() != free || o.FreeDrivers[0].Vehicle == nil || o.FreeDrivers[0].Near != nil {
		t.Errorf("who is free: %d, %+v", o.FreeDriverCount, o.FreeDrivers)
	}

	office.refused("a board nobody has", http.StatusBadRequest, "validation_error", "GET", "/api/v1/overview?board=lost", nil, nil)
	if o := overview(e.company("Other Overview API"), ""); o.Figures != (api.OverviewFigures{}) || len(o.Alerts)+len(o.Activity)+len(o.Board.Shipments) != 0 {
		t.Errorf("another company sees %+v", o)
	}
	e.operator().refused("the operator", http.StatusForbidden, "forbidden", "GET", "/api/v1/overview", nil, nil)
}

// TestFleetMapAPI (FR-028): the trucks where they were last seen, the loads
// they carry, and how the map opens.
func TestFleetMapAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Map API")
	fleet := func(b *browser) (out api.FleetMap) {
		t.Helper()
		b.call(http.StatusOK, "GET", "/api/v1/map/fleet", nil, &out)
		return out
	}
	if m := fleet(office); len(m.Drivers) != 0 || len(m.Shipments) != 0 || m.Center.Zoom != 8 || len(m.Regions) < 5 || len(m.Regions[0].Bounds) != 2 || m.Regions[0].Bounds[0][0] >= m.Regions[0].Bounds[1][0] {
		t.Errorf("with nothing on it: %+v", m)
	}
	driver, phone, pin := office.addDriver("Mapped Driver")
	id, number := office.book("Addis Ababa", "Adama", driver)
	office.book("Hawassa", "Mojo", "") // waits, so isn't on the map
	e.signIn(phone, pin).status(clientID(), id, "in_transit")
	e.position(id, 8.75, 38.98, time.Minute)
	exec(t, `UPDATE shipments SET estimated_delivery = now() - INTERVAL '1 hour' WHERE id = $1`, id)

	m := fleet(office)
	if len(m.Drivers) != 1 || m.Drivers[0].Id.String() != driver || m.Drivers[0].Lat != 8.75 || m.Drivers[0].Connection.Code != "live" || m.Drivers[0].Region == "" || m.Drivers[0].LastSyncAt == nil {
		t.Errorf("the truck: %+v", m.Drivers)
	}
	if len(m.Shipments) != 1 {
		t.Fatalf("the loads: %+v", m.Shipments)
	}
	if sh := m.Shipments[0]; sh.TrackingNumber != number || !sh.Late || sh.DriverId == nil || sh.DriverId.String() != driver || orEmpty(sh.DriverName) != "Mapped Driver" || orEmpty(sh.Origin.Town) != "Addis Ababa" || sh.Destination.Lat == nil ||
		sh.Progress == nil || *sh.Progress < 20 || *sh.Progress > 80 || len(sh.Regions) == 0 {
		t.Errorf("the load: %+v", sh)
	}
	if m := fleet(e.company("Other Map API")); len(m.Drivers)+len(m.Shipments) != 0 {
		t.Errorf("another company sees %+v", m)
	}
}
