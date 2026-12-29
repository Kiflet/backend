//go:build integration

package integration

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/service"
)

// Drivers, vehicles, the office's staff and messages to every driver
// through the API (Kiflet/web's wave 4).

func countOf(tabs []api.Tab, code string) int {
	for _, t := range tabs {
		if t.Code == code && t.Label != "" && t.Label != code {
			return t.Count
		}
	}
	return -1
}

// TestRosterAPI (FR-031): the drivers page: each driver in the group of
// what they are doing, the tabs' counts, the search, the pages, and the
// licences running out.
func TestRosterAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Roster API")
	trip, tripPhone, tripPIN := office.addDriver("Alemitu Bekele")
	free, _, _ := office.addDriver("Birhanu Tesfaye")
	left, _, _ := office.addDriver("Chala Dinsa")
	load, tracking := office.book("Adama", "Addis Ababa", trip)
	driver := e.signIn(tripPhone, tripPIN)
	driver.status(clientID(), load, "in_transit")
	battery := 64
	driver.sync(service.SyncRequest{Battery: &battery})
	e.position(load, 8.541, 39.27, time.Minute)
	exec(t, `UPDATE users SET licence_expires_on = CURRENT_DATE + 5 WHERE id = $1`, free)
	exec(t, `UPDATE users SET licence_expires_on = CURRENT_DATE - 1 WHERE id = $1`, trip)
	office.call(http.StatusOK, "POST", "/api/v1/drivers/"+left+"/active", fields{"active": false}, nil)

	roster := func(b *browser, query string) (out api.DriverRoster) {
		t.Helper()
		b.call(http.StatusOK, "GET", "/api/v1/drivers/roster?"+query, nil, &out)
		return out
	}
	all := roster(office, "")
	if all.Total != 2 || len(all.Drivers) != 2 || countOf(all.Tabs, "all") != 2 || countOf(all.Tabs, "trip") != 1 ||
		countOf(all.Tabs, "off") != 1 || countOf(all.Tabs, "available") != 0 || countOf(all.Tabs, "inactive") != 1 {
		t.Fatalf("everyone: %d of %d, tabs %+v", len(all.Drivers), all.Total, all.Tabs)
	}
	if all.Places.Used != 2 || all.Places.Allowed < 2 || all.Places.Plan == "" || !slices.Equal(all.Actions, []string{"message_drivers", "add_driver"}) {
		t.Errorf("places %+v, actions %v", all.Places, all.Actions)
	}
	if len(all.LicencesDue) != 2 || all.LicencesDue[0].Id.String() != trip || all.LicencesDue[0].Licence.State.Code != "lapsed" ||
		all.LicencesDue[1].Licence.State.Code != "due" || !slices.Contains(all.LicencesDue[1].Actions, "remind_licence") {
		t.Errorf("licences running out: %+v", all.LicencesDue)
	}
	d := all.Drivers[0]
	if d.Name != "Alemitu Bekele" || d.Group.Code != "trip" || d.CurrentLoad == nil || d.CurrentLoad.TrackingNumber != tracking || d.CurrentLoad.Status.Label != "In transit" ||
		d.Connection.Code != "live" || d.Battery == nil || *d.Battery != 64 || d.LastSeen == nil || d.LastSeen.Town != "Adama" || !d.LastSeen.Inside {
		t.Errorf("the driver on a trip: %+v, load %+v, last seen %+v", d, d.CurrentLoad, d.LastSeen)
	}
	if never := all.Drivers[1]; never.Connection.Code != "never" || never.LastSyncAt != nil || never.LastSeen != nil || never.CurrentLoad != nil || never.Vehicle != nil {
		t.Errorf("a driver who never signed in: %+v", never)
	}

	if gone := roster(office, "tab=inactive"); gone.Total != 1 || gone.Drivers[0].Id.String() != left {
		t.Errorf("the deactivated: %+v", gone.Drivers)
	}
	if found := roster(office, "q=birhanu"); found.Total != 1 || found.Drivers[0].Id.String() != free || countOf(found.Tabs, "all") != 1 {
		t.Errorf("a search: %+v", found.Drivers)
	}
	if second := roster(office, "page=2&per_page=1"); second.Total != 2 || len(second.Drivers) != 1 || second.Drivers[0].Id.String() != free {
		t.Errorf("the second page: %+v", second.Drivers)
	}
	if past := roster(office, "page=9000000000000&per_page=100"); len(past.Drivers) != 0 || past.Total != 2 {
		t.Errorf("past the end: %d drivers", len(past.Drivers))
	}
	office.refused("no such tab", http.StatusBadRequest, "validation_error", "GET", "/api/v1/drivers/roster?tab=asleep", nil, nil)

	// A dispatcher sees them and may write to them, not add or edit.
	dispatcher := office.dispatcher()
	if seen := roster(dispatcher, ""); seen.Total != 2 || !slices.Equal(seen.Actions, []string{"message_drivers"}) || len(seen.Drivers[0].Actions) != 0 {
		t.Errorf("a dispatcher's page: actions %v and %v", seen.Actions, seen.Drivers[0].Actions)
	}
	if other := roster(e.company("Other Roster"), ""); other.Total != 0 || len(other.LicencesDue) != 0 {
		t.Errorf("another company sees %+v", other.Drivers)
	}
	e.operator().refused("the operator", http.StatusForbidden, "forbidden", "GET", "/api/v1/drivers/roster", nil, nil)
}

// TestDriversAPI (FR-004): adding a driver, whose PIN is shown once and
// texted, editing from a copy that may be old, resetting the PIN,
// deactivating, reactivating and removing the details of one who left.
func TestDriversAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Drivers API")
	const drivers = "/api/v1/drivers"
	f := office.refused("an empty form", http.StatusBadRequest, "validation_error", "POST", drivers, nil,
		map[string]any{"full_name": "", "phone": "12", "licence_expires_on": "soon"})
	for _, field := range []string{"full_name", "phone", "licence_expires_on"} {
		if f.Error.Fields[field] == "" {
			t.Errorf("%s isn't named: %v", field, f.Error.Fields)
		}
	}

	var truck api.VehicleDetail
	office.call(http.StatusCreated, "POST", "/api/v1/vehicles", map[string]any{"plate": "3-a 11223"}, &truck)
	var options api.DriverOptions
	office.call(http.StatusOK, "GET", drivers+"/options", nil, &options)
	if len(options.Vehicles) != 1 || options.Vehicles[0].Plate != "3-A 11223" || options.Places.Used != 0 {
		t.Errorf("the form's choices: %+v", options)
	}

	// The PIN is shown once: a replay has everything but it.
	phone, key := phoneNumber(), newKey()
	driver := map[string]any{"full_name": "Hana  Girma", "phone": phone, "vehicle_id": truck.Id, "licence_expires_on": inDays(200)}
	var added, again api.PersonAdded
	status, h := office.api("POST", drivers, key, driver, &added)
	path := drivers + "/" + added.Id.String()
	if status != http.StatusCreated || added.Name != "Hana Girma" || added.Credential.Kind != "pin" || added.Credential.Value == nil ||
		added.Credential.SignInAs != phone || added.Credential.TextedTo == nil || *added.Credential.TextedTo == phone || h.Get("Location") != path {
		t.Fatalf("add: status %d %+v at %s", status, added, h.Get("Location"))
	}
	if status, h := office.api("POST", drivers, key, driver, &again); status != http.StatusCreated || again.Id != added.Id || again.Credential.Value != nil || h.Get("Idempotent-Replayed") != "true" {
		t.Errorf("a replay: status %d %+v", status, again)
	}
	if n := scalar[int64](t, `SELECT count(*) FROM idempotency_keys WHERE tenant_id = $1 AND convert_from(response_body, 'UTF8') LIKE '%"' || $2 || '"%'`, office.tenant(), *added.Credential.Value); n != 0 {
		t.Error("the PIN is kept for replays")
	}
	app := e.signIn(phone, *added.Credential.Value)
	office.refused("the same number again", http.StatusBadRequest, "validation_error", "POST", drivers, nil, driver)

	var d api.DriverDetail
	_, h = office.api("GET", path, nil, nil, &d)
	first := h.Get("ETag")
	if d.Vehicle == nil || d.Vehicle.Id != truck.Id || d.Licence == nil || d.Licence.Until.String() != inDays(200) || d.Licence.State.Code != "valid" || first == "" ||
		!slices.Equal(d.Actions, []string{"edit", "reset_pin", "deactivate"}) {
		t.Errorf("the driver: %+v, ETag %s", d, first)
	}

	// What is left out stays, null removes, and an old copy is refused with
	// the driver as they are now.
	d = api.DriverDetail{}
	if status, h = office.api("PATCH", path, map[string]string{"If-Match": first}, map[string]any{"full_name": "Hana Girma Wolde", "licence_expires_on": inDays(3)}, &d); status != http.StatusOK ||
		d.Name != "Hana Girma Wolde" || *d.Phone != phone || d.Vehicle == nil || d.Licence.State.Code != "due" || h.Get("ETag") == first {
		t.Errorf("a change: status %d %+v", status, d)
	}
	var stale struct {
		Error   struct{ Code string }
		Current api.DriverDetail
	}
	if status, _ := office.api("PATCH", path, map[string]string{"If-Match": first}, map[string]any{"full_name": "Someone Else"}, &stale); status != http.StatusPreconditionFailed ||
		stale.Error.Code != "version_mismatch" || stale.Current.Name != "Hana Girma Wolde" {
		t.Errorf("a change from an old copy: status %d %+v", status, stale)
	}
	d = api.DriverDetail{}
	office.call(http.StatusOK, "PATCH", path, map[string]any{"vehicle_id": nil, "licence_expires_on": nil}, &d)
	if d.Vehicle != nil || d.Licence != nil || d.Name != "Hana Girma Wolde" {
		t.Errorf("after removing the vehicle and the date: %+v", d)
	}
	office.refused("a licence that isn't due", http.StatusConflict, "conflict", "POST", path+"/licence-reminder", nil, nil)
	office.call(http.StatusOK, "PATCH", path, map[string]any{"licence_expires_on": inDays(3)}, nil)
	office.call(http.StatusOK, "POST", path+"/licence-reminder", nil, nil)
	e.received("sms", phone, "your driving licence runs out")

	// What the phone says of itself, and the reports sent from it.
	app.syncAs(map[string]string{"X-App-Platform": "android", "X-App-Version": "1.4.0"}, service.SyncRequest{})
	if got := e.api("POST", "/api/v1/driver/diagnostics", app.token, map[string]any{"log": []map[string]any{{"at": "2026-12-26T08:00:00Z", "kind": "sync"}}}, nil); got >= 300 {
		t.Fatalf("a report from the app: status %d", got)
	}
	load, tracking := office.book("Adama", "Hawassa", added.Id.String())
	d = api.DriverDetail{}
	office.call(http.StatusOK, "GET", path, nil, &d)
	if d.App == nil || d.App.Connection.Code != "live" || len(d.App.Facts) == 0 || len(d.Reports) != 1 || d.LastSignInAt == nil ||
		len(d.RecentShipments) != 1 || d.RecentShipments[0].TrackingNumber != tracking || d.Figures.ActiveLoads != 1 || d.Group.Code != "trip" {
		t.Fatalf("the driver at work: %+v, app %+v", d, d.App)
	}
	report := path + "/reports/" + d.Reports[0].Id.String()
	var raw map[string]any
	office.call(http.StatusOK, "GET", report, nil, &raw)
	if raw["log"] == nil {
		t.Errorf("the report: %v", raw)
	}

	// A new PIN signs them out.
	var pin api.Credential
	office.call(http.StatusOK, "POST", path+"/reset", nil, &pin)
	if _, status := app.sync(service.SyncRequest{}); status != http.StatusUnauthorized {
		t.Errorf("their phone after a reset: status %d", status)
	}
	e.signIn(phone, *pin.Value)

	// Who may do what, and to whom.
	dispatcher, other := office.dispatcher(), e.company("Other Drivers API")
	dispatcher.call(http.StatusOK, "GET", path, nil, &d)
	if len(d.Actions) != 0 {
		t.Errorf("a dispatcher may %v", d.Actions)
	}
	var staff api.Team
	office.call(http.StatusOK, "GET", "/api/v1/team", nil, &staff)
	colleague := drivers + "/" + staff.Members[0].Id.String()
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"PATCH", "", map[string]any{"full_name": "Taken Over"}},
		{"POST", "/active", map[string]any{"active": false}},
		{"POST", "/reset", nil},
		{"POST", "/licence-reminder", nil},
		{"POST", "/anonymise", nil},
	} {
		dispatcher.refused("a dispatcher's "+c.path, http.StatusForbidden, "forbidden", c.method, path+c.path, nil, c.body)
		other.refused("another company's "+c.path, http.StatusNotFound, "not_found", c.method, path+c.path, nil, c.body)
		office.refused("a member of staff as a driver, "+c.path, http.StatusNotFound, "not_found", c.method, colleague+c.path, nil, c.body)
	}
	dispatcher.refused("a dispatcher adding a driver", http.StatusForbidden, "forbidden", "POST", drivers, nil, driver)
	other.refused("another company's driver", http.StatusNotFound, "not_found", "GET", path, nil, nil)
	other.refused("another company's report", http.StatusNotFound, "not_found", "GET", report, nil, nil)
	other.refused("another company's vehicle", http.StatusBadRequest, "validation_error", "POST", drivers, nil,
		map[string]any{"full_name": "Someone", "phone": phoneNumber(), "vehicle_id": truck.Id})

	// Leaving: not with a load, and the details only once deactivated.
	office.refused("deactivating a driver with a load", http.StatusConflict, "conflict", "POST", path+"/active", nil, map[string]any{"active": false})
	office.refused("active neither way", http.StatusBadRequest, "validation_error", "POST", path+"/active", nil, map[string]any{})
	exec(t, `UPDATE shipments SET status = 'cancelled' WHERE id = $1`, load)
	office.refused("removing the details of a driver at work", http.StatusConflict, "conflict", "POST", path+"/anonymise", nil, nil)
	d = api.DriverDetail{}
	office.call(http.StatusOK, "POST", path+"/active", map[string]any{"active": false}, &d)
	if d.Active || d.Group.Code != "inactive" || !slices.Equal(d.Actions, []string{"edit", "reset_pin", "reactivate", "anonymise"}) {
		t.Errorf("deactivated: %+v", d)
	}
	office.call(http.StatusOK, "POST", path+"/active", map[string]any{"active": true}, nil)
	office.call(http.StatusOK, "POST", path+"/active", map[string]any{"active": false}, nil)
	d = api.DriverDetail{}
	office.call(http.StatusOK, "POST", path+"/anonymise", nil, &d)
	if d.Name != "Former driver" || d.Phone != nil || d.DetailsRemovedAt == nil || d.App != nil || len(d.Actions) != 0 {
		t.Errorf("without their details: %+v", d)
	}
	office.refused("editing someone removed", http.StatusConflict, "conflict", "PATCH", path, nil, map[string]any{"full_name": "Back Again"})
}

// TestVehiclesAPI (FR-005, FR-031): the vehicles page, adding a vehicle,
// editing it from a copy that may be old, and taking it out of service.
func TestVehiclesAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Vehicles API")
	const vehicles = "/api/v1/vehicles"
	var options api.VehicleOptions
	office.call(http.StatusOK, "GET", vehicles+"/options", nil, &options)
	if len(options.Types) < 5 || options.Types[0].Label == options.Types[0].Code {
		t.Errorf("the kinds of vehicle: %+v", options.Types)
	}
	f := office.refused("an empty form", http.StatusBadRequest, "validation_error", "POST", vehicles, nil,
		map[string]any{"plate": " ", "type": "rocket", "capacity_kg": -4, "inspection_due_on": "soon"})
	for _, field := range []string{"plate", "type", "capacity_kg", "inspection_due_on"} {
		if f.Error.Fields[field] == "" {
			t.Errorf("%s isn't named: %v", field, f.Error.Fields)
		}
	}

	truck := map[string]any{"plate": "3-a  44556", "type": "tanker", "capacity_kg": 12000, "insurance_expires_on": inDays(4), "inspection_due_on": inDays(-2)}
	key := newKey()
	var v, again api.VehicleDetail
	status, h := office.api("POST", vehicles, key, truck, &v)
	first, path := h.Get("ETag"), vehicles+"/"+v.Id.String()
	if status != http.StatusCreated || v.Plate != "3-A 44556" || v.Type == nil || v.Type.Label != "Tanker" || v.CapacityKg == nil || *v.CapacityKg != 12000 || !v.InService ||
		v.Insurance == nil || v.Insurance.State.Code != "due" || v.Inspection == nil || v.Inspection.State.Code != "lapsed" || first == "" || h.Get("Location") != path {
		t.Fatalf("add: status %d %+v", status, v)
	}
	if _, h := office.api("POST", vehicles, key, truck, &again); again.Id != v.Id || h.Get("Idempotent-Replayed") != "true" || h.Get("ETag") != first {
		t.Errorf("a replay: %+v", again)
	}
	office.refused("the plate again", http.StatusBadRequest, "validation_error", "POST", vehicles, nil, truck)
	var spare api.VehicleDetail
	office.call(http.StatusCreated, "POST", vehicles, map[string]any{"plate": "3-A 99887", "capacity_kg": 500}, &spare)

	driver, _, _ := office.addDriver("Dawit Lemma")
	office.call(http.StatusOK, "PATCH", "/api/v1/drivers/"+driver, map[string]any{"vehicle_id": v.Id}, nil)
	_, tracking := office.book("Adama", "Hawassa", driver)

	var list api.Vehicles
	office.call(http.StatusOK, "GET", vehicles, nil, &list)
	if list.Total != 2 || countOf(list.Tabs, "all") != 2 || countOf(list.Tabs, "booked") != 1 || countOf(list.Tabs, "available") != 1 || countOf(list.Tabs, "papers") != 1 ||
		list.CapacityKg != 12500 || !slices.Equal(list.Actions, []string{"add_vehicle"}) {
		t.Errorf("the vehicles: %d, tabs %+v, %v kg", list.Total, list.Tabs, list.CapacityKg)
	}
	if len(list.PapersDue) != 2 || list.PapersDue[0].Paper.Code != "inspection" || list.PapersDue[1].Paper.Code != "insurance" || list.PapersDue[0].Drivers != "Dawit Lemma" {
		t.Errorf("papers due: %+v", list.PapersDue)
	}
	office.call(http.StatusOK, "GET", vehicles+"?tab=booked&q=dawit", nil, &list)
	if list.Total != 1 || list.Vehicles[0].Id != v.Id || list.Vehicles[0].Group.Label != "Waiting to leave" {
		t.Errorf("found by its driver: %+v", list.Vehicles)
	}
	v = api.VehicleDetail{}
	office.call(http.StatusOK, "GET", path, nil, &v)
	if len(v.Drivers) != 1 || v.Drivers[0].Name != "Dawit Lemma" || len(v.RecentShipments) != 1 || v.RecentShipments[0].TrackingNumber != tracking || v.RecentShipments[0].Driver == nil {
		t.Errorf("the vehicle: %+v", v)
	}

	v = api.VehicleDetail{}
	if status, _ := office.api("PATCH", path, map[string]string{"If-Match": first}, map[string]any{"insurance_expires_on": inDays(365), "type": nil}, &v); status != http.StatusOK ||
		v.Insurance.State.Code != "valid" || v.Type != nil || v.CapacityKg == nil || v.Inspection == nil {
		t.Errorf("a change: status %d %+v", status, v)
	}
	var stale struct{ Current api.VehicleDetail }
	if status, _ := office.api("PATCH", path, map[string]string{"If-Match": first}, map[string]any{"capacity_kg": 1}, &stale); status != http.StatusPreconditionFailed || *stale.Current.CapacityKg != 12000 {
		t.Errorf("a change from an old copy: status %d %+v", status, stale)
	}
	v = api.VehicleDetail{}
	office.call(http.StatusOK, "PATCH", path, map[string]any{"in_service": false}, &v)
	if v.InService || len(v.Drivers) != 0 {
		t.Errorf("out of service: %+v", v)
	}

	dispatcher, other := office.dispatcher(), e.company("Other Vehicles API")
	dispatcher.call(http.StatusOK, "GET", path, nil, nil)
	dispatcher.refused("a dispatcher's change", http.StatusForbidden, "forbidden", "PATCH", path, nil, map[string]any{"in_service": true})
	dispatcher.refused("a dispatcher adding one", http.StatusForbidden, "forbidden", "POST", vehicles, nil, truck)
	other.refused("another company's vehicle", http.StatusNotFound, "not_found", "GET", path, nil, nil)
	other.refused("a change to another company's", http.StatusNotFound, "not_found", "PATCH", path, nil, map[string]any{"in_service": true})
	office.endTrial()
	office.refused("a vehicle, read-only", http.StatusPaymentRequired, "plan_limit", "POST", vehicles, nil, fields{"plate": "3-A12345", "type": "heavy_truck"})
}

// TestTeamAPI (FR-004): inviting someone to the office, changing their role,
// and the rules that keep a company with an admin.
func TestTeamAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Team API")
	const team = "/api/v1/team"
	f := office.refused("an empty form", http.StatusBadRequest, "validation_error", "POST", team, nil, map[string]any{"full_name": "", "role": "boss"})
	for _, field := range []string{"full_name", "email", "role"} {
		if f.Error.Fields[field] == "" {
			t.Errorf("%s isn't named: %v", field, f.Error.Fields)
		}
	}

	email, key := fmt.Sprintf("selam%d@example.et", rand.IntN(1e9)), newKey()
	f = office.refused("no role", http.StatusBadRequest, "validation_error", "POST", team, nil, fields{"full_name": "Selam Tadesse", "email": email})
	if f.Error.Message != "Choose a role." {
		t.Errorf("without a role they were told %q", f.Error.Message)
	}
	invite := map[string]any{"full_name": "Selam Tadesse", "email": email, "role": "dispatcher"}
	var added, again api.PersonAdded
	if status, h := office.api("POST", team, key, invite, &added); status != http.StatusCreated || added.Credential.Kind != "password" || added.Credential.Value == nil ||
		added.Credential.TextedTo != nil || added.Credential.SignInAs != email || h.Get("Location") != team+"/"+added.Id.String() {
		t.Fatalf("invite: status %d %+v", status, added)
	}
	if office.api("POST", team, key, invite, &again); again.Id != added.Id || again.Credential.Value != nil {
		t.Errorf("a replay: %+v", again)
	}
	path := team + "/" + added.Id.String()

	groups := func(query string) (members, waiting, former int, out api.Team) {
		t.Helper()
		office.call(http.StatusOK, "GET", team+query, nil, &out)
		return len(out.Members), len(out.Waiting), len(out.Former), out
	}
	m, w, g, list := groups("")
	if m != 1 || w != 1 || g != 0 || !list.Members[0].You || !slices.Equal(list.Members[0].Actions, []string{"edit"}) || len(list.Roles) != 3 || !strings.Contains(list.Roles[0].Can, "Books") {
		t.Fatalf("the team: %d members, %d waiting, %d former, %+v", m, w, g, list)
	}
	me := team + "/" + list.Members[0].Id.String()
	if m, w, _, _ := groups("?q=selam"); m != 0 || w != 1 {
		t.Errorf("a search found %d and %d", m, w)
	}

	// They sign in with it, and must choose their own.
	const chosen = "teff-injera-99"
	selam := e.browser()
	selam.call(http.StatusCreated, "POST", "/api/v1/session", map[string]any{"identifier": email, "password": *added.Credential.Value}, nil)
	selam.refused("a page before choosing a password", http.StatusForbidden, "password_change_required", "GET", "/api/v1/drivers/roster", nil, nil)
	selam.call(http.StatusOK, "POST", "/api/v1/me/password", map[string]any{"new_password": chosen}, nil)
	selam.refused("the team, to a dispatcher", http.StatusForbidden, "forbidden", "GET", team, nil, nil)

	// A role changes at once; an old copy is refused.
	var person api.TeamMember
	_, h := office.api("GET", path, nil, nil, &person)
	first := h.Get("ETag")
	if !slices.Equal(person.Actions, []string{"edit", "change_role", "reset_password", "deactivate"}) || person.Phone != nil {
		t.Errorf("the person: %+v", person)
	}
	if status, _ := office.api("PATCH", path, map[string]string{"If-Match": first}, map[string]any{"role": "fleet_manager"}, &person); status != http.StatusOK || person.Role.Code != "fleet_manager" || person.Name != "Selam Tadesse" {
		t.Errorf("a new role: status %d %+v", status, person)
	}
	selam.call(http.StatusOK, "GET", "/api/v1/drivers/options", nil, nil)
	office.refused("a change from an old copy", http.StatusPreconditionFailed, "version_mismatch", "PATCH", path, map[string]string{"If-Match": first}, map[string]any{"role": "admin"})
	office.refused("no way to sign in", http.StatusBadRequest, "validation_error", "PATCH", path, nil, map[string]any{"email": ""})
	office.refused("one's own role", http.StatusBadRequest, "validation_error", "PATCH", me, nil, map[string]any{"role": "dispatcher"})
	office.refused("one's own account", http.StatusBadRequest, "validation_error", "POST", me+"/active", nil, map[string]any{"active": false})
	office.refused("one's own password", http.StatusBadRequest, "validation_error", "POST", me+"/reset", nil, nil)

	// The only other admin can't take the last admin's role once they have
	// left, and someone who leaves is signed out.
	office.call(http.StatusOK, "PATCH", path, map[string]any{"role": "admin"}, nil)
	selam.call(http.StatusOK, "PATCH", me, map[string]any{"role": "dispatcher"}, nil)
	office.refused("no longer an admin", http.StatusForbidden, "forbidden", "GET", team, nil, nil)
	selam.call(http.StatusOK, "PATCH", me, map[string]any{"role": "admin"}, nil)
	var fresh api.Credential
	office.call(http.StatusOK, "POST", path+"/reset", nil, &fresh)
	selam.refused("after a reset", http.StatusUnauthorized, "unauthorized", "GET", "/api/v1/me", nil, nil)

	driver, _, _ := office.addDriver("Not Staff")
	other := e.company("Other Team API")
	for _, c := range []struct {
		method, path string
		body         any
	}{{"GET", "", nil}, {"PATCH", "", map[string]any{"full_name": "Taken Over"}}, {"POST", "/active", map[string]any{"active": false}}, {"POST", "/reset", nil}, {"POST", "/anonymise", nil}} {
		other.refused("another company's "+c.method+c.path, http.StatusNotFound, "not_found", c.method, path+c.path, nil, c.body)
		office.refused("a driver as staff, "+c.method+c.path, http.StatusNotFound, "not_found", c.method, team+"/"+driver+c.path, nil, c.body)
	}
	office.refused("removing the details of someone at work", http.StatusConflict, "conflict", "POST", path+"/anonymise", nil, nil)
	office.call(http.StatusOK, "POST", path+"/active", map[string]any{"active": false}, &person)
	if person.Active || !slices.Contains(person.Actions, "anonymise") {
		t.Errorf("deactivated: %+v", person)
	}
	office.endTrial()
	office.refused("inviting someone, read-only", http.StatusPaymentRequired, "plan_limit", "POST", team, nil, fields{"full_name": "Late Colleague", "phone": phoneNumber(), "role": "dispatcher"})
	office.refused("someone's return, read-only", http.StatusPaymentRequired, "plan_limit", "POST", path+"/active", nil, fields{"active": true})
	person = api.TeamMember{}
	office.call(http.StatusOK, "POST", path+"/anonymise", nil, &person)
	if person.Name != "Former staff member" || person.Email != nil || person.DetailsRemovedAt == nil || len(person.Actions) != 0 {
		t.Errorf("without their details: %+v", person)
	}
}

// TestBroadcastsAPI (FR-035 AC-035.4): one message to every driver on the
// road, sent once however often the request is, by SMS too to those whose
// app is silent.
func TestBroadcastsAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Broadcast API")
	const broadcasts = "/api/v1/broadcasts"
	message := map[string]any{"body": "The road at Modjo is closed. Wait there."}
	office.refused("nobody on the road", http.StatusConflict, "conflict", "POST", broadcasts, nil, message)
	silent, silentPhone, _ := office.addDriver("Silent Driver")
	lively, phone, pin := office.addDriver("Lively Driver")
	office.addDriver("Idle Driver")
	office.book("Adama", "Hawassa", silent)
	office.book("Adama", "Jimma", lively)
	app := e.signIn(phone, pin)
	app.sync(service.SyncRequest{})

	dispatcher := office.dispatcher()
	var page api.Broadcasts
	dispatcher.call(http.StatusOK, "GET", broadcasts, nil, &page)
	bySMS := map[string]bool{}
	for _, r := range page.Recipients {
		bySMS[r.Id.String()] = r.BySms
	}
	if len(bySMS) != 2 || !bySMS[silent] || bySMS[lively] || len(page.QuickMessages) == 0 || len(page.Sent) != 0 {
		t.Errorf("before sending: %+v", page)
	}
	dispatcher.refused("no words", http.StatusBadRequest, "validation_error", "POST", broadcasts, nil, map[string]any{"body": " "})

	key := newKey()
	var sent api.BroadcastSent
	for range 2 {
		if status, _ := dispatcher.api("POST", broadcasts, key, message, &sent); status != http.StatusCreated || sent.Drivers != 2 || sent.BySms != 1 {
			t.Fatalf("send: status %d %+v", status, sent)
		}
	}
	e.received("sms", silentPhone, "The road at Modjo is closed")
	if resp, _ := app.sync(service.SyncRequest{}); len(resp.Messages) != 1 || !strings.Contains(resp.Messages[0].Text, "The road at Modjo is closed") || resp.Messages[0].From == "" {
		t.Errorf("the driver's app should show it: %+v", resp.Messages)
	}
	dispatcher.call(http.StatusOK, "GET", broadcasts, nil, &page)
	if len(page.Sent) != 1 || page.Sent[0].Drivers != 2 || page.Sent[0].BySms != 1 || page.Sent[0].Body != message["body"] {
		t.Errorf("sent: %+v", page.Sent)
	}
	var none api.Broadcasts
	e.company("Other Broadcast API").call(http.StatusOK, "GET", broadcasts, nil, &none)
	if len(none.Recipients) != 0 || len(none.Sent) != 0 {
		t.Errorf("another company sees %+v", none)
	}
}
