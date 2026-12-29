package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/app"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/versions"
)

// roster is the use cases about drivers, played: it answers with one driver, and
// remembers what it was asked.
type roster struct {
	page app.DriverPage
	// fails are the errors of what is asked, by its name.
	fails map[string]error

	ran    []string
	tab    domain.Tab
	search string
	given  app.DriverDetails
	became app.DriverDetails // once a change is applied
	active *bool
}

// onTheRoad is a driver with everything there is to say of one.
func onTheRoad() *roster {
	seen, id := today.Add(-20*time.Minute), uuid.New()
	return &roster{page: app.DriverPage{
		Account: identity.Account{
			Contact: identity.Contact{Name: "Abebe", Phone: new("0911234567")}, ID: id, TenantID: company, Version: 4,
			Role: identity.RoleDriver, Active: true, LastSignIn: &seen,
		},
		Now: domain.ListedDriver{
			ID: id, Name: "Abebe", Phone: new("0911234567"), Active: true, Language: new("am"), OnDuty: true, Loads: 2,
			LicenceUntil: dayOn(2026, time.December, 1), Vehicle: &domain.UsualVehicle{ID: truck, Plate: "3-A1 AA"},
			Load: &domain.DriverLoad{ID: uuid.New(), TrackingNumber: "KF-1", Status: "in_transit"},
			App: &domain.DriverApp{
				LastSyncAt: seen, Battery: new(int32(40)), StorageKB: new(int32(900)), LocationOff: true, PowerSaving: true,
				Waiting: 3, ClockOff: -3 * time.Minute,
			},
			Position: &domain.DriverPosition{Lat: 8.54, Lng: 39.27, At: seen},
		},
		Record: fleet.DriverRecord{
			Active: 2, DeliveredToday: 1, DeliveredThisMonth: 5, DeliveredInAll: 50,
			Lately: fleet.Work{Delivered: 5, WithDueTime: 4, OnTime: 3, Issues: 1, AverageHours: 6.5},
		},
		Position: &fleet.Position{Lat: 8.54, Lng: 39.27, SpeedKph: new(62.0), At: seen},
		Loads:    []fleet.Load{{ID: uuid.New(), TrackingNumber: "KF-1", Customer: "Hana", Status: "in_transit", CreatedAt: seen}},
		Phones:   []driversync.Device{{App: driversync.App{Platform: driversync.PlatformAndroid, Version: "1.2.0"}}},
		Reports:  []driversync.Diagnostics{{ID: uuid.New(), CreatedAt: seen, App: driversync.App{Version: "1.2.0"}}, {ID: uuid.New(), CreatedAt: seen}},
	}}
}

func (o *roster) asked(what string) error {
	o.ran = append(o.ran, what)
	return o.fails[what]
}

func (o *roster) List(_ context.Context, _ uuid.UUID, tab domain.Tab, search string) (app.DriversPage, error) {
	o.tab, o.search = tab, search
	return app.DriversPage{
		DriverList: domain.ListDrivers([]domain.ListedDriver{o.page.Now, {Name: "Bekele", Active: true}}, tab, today),
		Places:     fleet.Places{Used: 2, Allowed: 10, Plan: "Starter"},
	}, o.asked("list")
}

func (o *roster) Options(context.Context, uuid.UUID) (app.DriverOptions, error) {
	return app.DriverOptions{
		Places:   fleet.Places{Allowed: 10},
		Vehicles: []fleet.Vehicle{{ID: truck, Vehicle: domain.Vehicle{Plate: "3-A1 AA", Type: domain.Tanker}}},
	}, o.asked("options")
}

func (o *roster) Driver(context.Context, uuid.UUID, uuid.UUID) (identity.Account, error) {
	return o.page.Account, o.asked("driver")
}

func (o *roster) Page(context.Context, uuid.UUID, uuid.UUID) (app.DriverPage, error) {
	return o.page, o.asked("page")
}

func (o *roster) Report(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (json.RawMessage, error) {
	return json.RawMessage(`{"queue": [1, 2]}`), o.asked("report")
}

func (o *roster) Add(_ context.Context, _ identity.Actor, in app.DriverDetails) (identity.Added, error) {
	o.given = in
	return identity.Added{Account: o.page.Account, Temporary: identity.Temporary{Value: "2580", Texted: true}}, o.asked("add")
}

func (o *roster) Change(_ context.Context, _ identity.Actor, c app.DriverChange) error {
	o.became = app.DriverDetails{Name: "Abebe", Phone: "0911234567", VehicleID: truck.String(), LicenceUntil: "2026-12-01"}
	c.Apply(&o.became)
	return errors.Join(o.asked("change"), c.Expected.Check(o.page.Version))
}

func (o *roster) SetActive(_ context.Context, _ identity.Actor, _ uuid.UUID, active bool) error {
	o.active = &active
	return o.asked("set active")
}

func (o *roster) ResetPIN(context.Context, identity.Actor, uuid.UUID) (identity.Added, error) {
	return identity.Added{Account: o.page.Account, Temporary: identity.Temporary{Value: "1470"}}, o.asked("reset")
}

func (o *roster) RemoveDetails(context.Context, identity.Actor, uuid.UUID) error {
	return o.asked("remove")
}

func (o *roster) call(t *testing.T, role, method, path, body string, out any) *http.Response {
	t.Helper()
	return request(t, Deps{Drivers: o}, role, method, path, body, nil, out)
}

func TestGetRoster(t *testing.T) {
	o := onTheRoad()
	var got api.DriverRoster
	if res := o.call(t, "fleet_manager", "GET", "/drivers/roster?q=abe&tab=trip", "", &got); res.StatusCode != http.StatusOK {
		t.Fatalf("answered %d", res.StatusCode)
	}
	if o.search != "abe" || o.tab != "trip" || got.Total != 1 || got.Page != 1 || got.PerPage != 50 || len(got.LicencesDue) != 1 {
		t.Fatalf("asked for %q in %q: %+v", o.search, o.tab, got)
	}
	if want := (api.PlanPlaces{Used: 2, Allowed: 10, Plan: "Starter"}); got.Places != want {
		t.Errorf("places %+v, want %+v", got.Places, want)
	}
	if !slices.Equal(got.Actions, []string{"message_drivers", "add_driver"}) {
		t.Errorf("the page's actions: %q", got.Actions)
	}
	d := got.Drivers[0]
	if d.Group.Code != "trip" || d.ActiveLoads != 2 || d.Vehicle.Plate != "3-A1 AA" || d.CurrentLoad.Status.Code != "in_transit" ||
		d.Connection.Code != "stale" || *d.Battery != 40 || !d.LocationOff || d.Licence.State.Code != "due" ||
		d.LastSeen.Town != "Adama" || !d.LastSeen.Inside {
		t.Errorf("the driver: %+v", d)
	}
	if !slices.Equal(d.Actions, []string{"edit", "remind_licence"}) {
		t.Errorf("the driver's actions: %q", d.Actions)
	}

	// One who has only been added, for someone who may only look.
	if res := o.call(t, "dispatcher", "GET", "/drivers/roster?tab=off", "", &got); res.StatusCode != http.StatusOK {
		t.Fatalf("answered %d", res.StatusCode)
	}
	d = got.Drivers[0]
	if d.Vehicle != nil || d.CurrentLoad != nil || d.LastSeen != nil || d.LastSyncAt != nil || d.Battery != nil || d.Licence != nil ||
		d.Connection.Code != "never" || len(d.Actions) != 0 {
		t.Errorf("a driver just added: %+v", d)
	}
	if !slices.Equal(got.Actions, []string{"message_drivers"}) {
		t.Errorf("what a dispatcher may do: %q", got.Actions)
	}
	if o.call(t, "admin in debt", "GET", "/drivers/roster", "", &got); slices.Contains(got.Actions, "add_driver") {
		t.Errorf("what a company in debt may do: %q", got.Actions)
	}
	if res := o.call(t, "admin", "GET", "/drivers/roster?tab=lost", "", nil); res.StatusCode != http.StatusBadRequest {
		t.Errorf("no such tab: answered %d", res.StatusCode)
	}
}

func TestGetDriverOptions(t *testing.T) {
	var got api.DriverOptions
	onTheRoad().call(t, "admin", "GET", "/drivers/options", "", &got)
	if len(got.Vehicles) != 1 || got.Vehicles[0].Id != truck || got.Vehicles[0].Type.Code != "tanker" || got.Places.Allowed != 10 {
		t.Errorf("the options: %+v", got)
	}
}

func TestGetDriver(t *testing.T) {
	o := onTheRoad()
	var got api.DriverDetail
	res := o.call(t, "admin", "GET", "/drivers/"+o.page.ID.String(), "", &got)
	if res.StatusCode != http.StatusOK || res.Header.Get("ETag") != versions.Tag(4) {
		t.Fatalf("answered %d, version %s", res.StatusCode, res.Header.Get("ETag"))
	}
	if got.Figures != (api.DriverFigures{ActiveLoads: 2, DeliveredToday: 1, DeliveredThisMonth: 5, DeliveredInAll: 50}) {
		t.Errorf("figures: %+v", got.Figures)
	}
	if r := got.Last30Days; r.Delivered != 5 || *r.OnTimeRate != 0.75 || *r.AverageTransitHours != 6.5 || r.Issues != 1 {
		t.Errorf("record: %+v", r)
	}
	if a := got.App; a.Connection.Code != "stale" || *a.Battery != 40 || *a.StorageKb != 900 || a.Waiting != 3 ||
		*a.ClockOffBySeconds != -180 || *a.Language != "am" || len(a.Facts) != 1 {
		t.Errorf("app: %+v", a)
	}
	if got.Position == nil || *got.Position.SpeedKph != 62 || got.Vehicle.Plate != "3-A1 AA" || *got.RecentShipments[0].Driver != "Abebe" {
		t.Errorf("the page: %+v", got)
	}
	if len(got.Reports) != 2 || *got.Reports[0].AppVersion != "1.2.0" || got.Reports[1].AppVersion != nil {
		t.Errorf("reports: %+v", got.Reports)
	}
}

// TestDriverJustAdded: what nobody knows of a driver is null.
func TestDriverJustAdded(t *testing.T) {
	o := &roster{page: app.DriverPage{Account: identity.Account{Active: true}, Now: domain.ListedDriver{Active: true}}}
	var got api.DriverDetail
	o.call(t, "dispatcher", "GET", "/drivers/"+uuid.NewString(), "", &got)
	if got.App != nil || got.Position != nil || got.Vehicle != nil || got.Licence != nil || got.LastSignInAt != nil ||
		got.Last30Days.OnTimeRate != nil || got.Last30Days.AverageTransitHours != nil {
		t.Errorf("the page: %+v", got)
	}
	// A clock two minutes off is right, and a phone that said nothing has no
	// facts.
	o.page.Now.App = &domain.DriverApp{LastSyncAt: today, ClockOff: 2 * time.Minute}
	if o.call(t, "dispatcher", "GET", "/drivers/"+uuid.NewString(), "", &got); got.App.ClockOffBySeconds != nil || len(got.App.Facts) != 0 || got.App.Facts == nil {
		t.Errorf("the app: %+v", got.App)
	}
}

func TestDriverActions(t *testing.T) {
	for name, tt := range map[string]struct {
		role string
		who  func(*app.DriverPage)
		want []string
	}{
		"on the road":           {"fleet_manager", func(*app.DriverPage) {}, []string{"edit", "reset_pin", "deactivate", "remind_licence"}},
		"with a good licence":   {"admin", func(p *app.DriverPage) { p.Now.LicenceUntil = nil }, []string{"edit", "reset_pin", "deactivate"}},
		"without a phone":       {"admin", func(p *app.DriverPage) { p.Now.Phone = nil }, []string{"edit", "reset_pin", "deactivate"}},
		"to a dispatcher":       {"dispatcher", func(*app.DriverPage) {}, []string{}},
		"who left":              {"admin", func(p *app.DriverPage) { p.Active = false }, []string{"edit", "reset_pin", "reactivate", "anonymise"}},
		"who left, to a deputy": {"fleet_manager", func(p *app.DriverPage) { p.Active = false }, []string{"edit", "reset_pin", "reactivate"}},
		"whose details went": {
			"admin", func(p *app.DriverPage) { p.Active, p.DetailsRemovedAt = false, &today }, []string{},
		},
	} {
		t.Run(name, func(t *testing.T) {
			o := onTheRoad()
			tt.who(&o.page)
			var got api.DriverDetail
			o.call(t, tt.role, "GET", "/drivers/"+o.page.ID.String(), "", &got)
			if !slices.Equal(got.Actions, tt.want) {
				t.Errorf("got %q, want %q", got.Actions, tt.want)
			}
			if gone := got.DetailsRemovedAt != nil; gone != (got.App == nil) {
				t.Errorf("details removed: %v, and their phone: %+v", gone, got.App)
			}
		})
	}
}

func TestCreateDriver(t *testing.T) {
	o := onTheRoad()
	var got api.PersonAdded
	res := o.call(t, "admin", "POST", "/drivers", `{"full_name": "Abebe", "phone": "0911234567", "licence_expires_on": "2027-01-01"}`, &got)
	if res.StatusCode != http.StatusCreated || res.Header.Get("Location") != "/api/v1/drivers/"+o.page.ID.String() {
		t.Fatalf("answered %d at %s", res.StatusCode, res.Header.Get("Location"))
	}
	if want := (app.DriverDetails{Name: "Abebe", Phone: "0911234567", LicenceUntil: "2027-01-01"}); o.given != want {
		t.Errorf("added %+v, want %+v", o.given, want)
	}
	if c := got.Credential; c.Kind != "pin" || *c.Value != "2580" || c.SignInAs != "0911234567" ||
		c.SignInAt != "https://kiflet.example/driver/" || *c.TextedTo != "0911••••67" {
		t.Errorf("how they sign in: %+v", c)
	}
}

func TestUpdateDriver(t *testing.T) {
	o := onTheRoad()
	path := "/drivers/" + o.page.ID.String()
	var got api.DriverDetail
	if res := o.call(t, "admin", "PATCH", path, `{"full_name": "Kebede", "vehicle_id": null}`, &got); res.StatusCode != http.StatusOK || got.Id != o.page.ID {
		t.Fatalf("answered %d: %+v", res.StatusCode, got)
	}
	if want := (app.DriverDetails{Name: "Kebede", Phone: "0911234567", LicenceUntil: "2026-12-01"}); o.became != want {
		t.Errorf("became %+v, want %+v", o.became, want)
	}
	if o.call(t, "admin", "PATCH", path, `{"phone": "0922000000", "licence_expires_on": "2028-01-01"}`, nil); o.became.Phone != "0922000000" || o.became.LicenceUntil != "2028-01-01" {
		t.Errorf("became %+v", o.became)
	}

	// From a copy that is no longer current: the answer has the one that is.
	var old struct {
		Error   struct{ Code string } `json:"error"`
		Current api.DriverDetail      `json:"current"`
	}
	res := request(t, Deps{Drivers: o}, "admin", "PATCH", path, `{"full_name": "Kebede"}`, http.Header{"If-Match": {versions.Tag(3)}}, &old)
	if res.StatusCode != http.StatusPreconditionFailed || res.Header.Get("ETag") != versions.Tag(4) || old.Error.Code == "" || old.Current.Id != o.page.ID {
		t.Errorf("an old copy: answered %d, version %s: %+v", res.StatusCode, res.Header.Get("ETag"), old)
	}
}

func TestSetDriverActive(t *testing.T) {
	o := onTheRoad()
	path := "/drivers/" + o.page.ID.String() + "/active"
	if res := o.call(t, "admin", "POST", path, `{"active": false}`, nil); res.StatusCode != http.StatusOK || o.active == nil || *o.active {
		t.Errorf("answered %d, active: %v", res.StatusCode, o.active)
	}
	o.active = nil
	if res := o.call(t, "admin", "POST", path, `{}`, nil); res.StatusCode < 400 || o.active != nil {
		t.Errorf("without saying which: answered %d, active: %v", res.StatusCode, o.active)
	}
	// Whether there is such a driver comes first.
	o.fails = map[string]error{"driver": fleet.ErrNoDriver}
	if res := o.call(t, "admin", "POST", path, `{}`, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("nobody: answered %d", res.StatusCode)
	}
}

func TestResetPINAndAnonymise(t *testing.T) {
	o := onTheRoad()
	path := "/drivers/" + o.page.ID.String()
	var pin api.Credential
	if o.call(t, "admin", "POST", path+"/reset", "", &pin); *pin.Value != "1470" || pin.TextedTo != nil {
		t.Errorf("a new PIN: %+v", pin)
	}
	var got api.DriverDetail
	if o.call(t, "admin", "POST", path+"/anonymise", "", &got); got.Id != o.page.ID || !slices.Contains(o.ran, "remove") {
		t.Errorf("details removed: %+v, asked %q", got, o.ran)
	}
	var report struct{ Queue []int }
	if o.call(t, "admin", "GET", path+"/reports/"+uuid.NewString(), "", &report); len(report.Queue) != 2 {
		t.Errorf("a report: %+v", report)
	}
}

// TestDriversRefused: what a use case refuses is what is answered, also once a
// change is made and the driver can't be read any more.
func TestDriversRefused(t *testing.T) {
	id := "/drivers/" + uuid.NewString()
	for _, tt := range []struct {
		fails, method, path, body string
	}{
		{"list", "GET", "/drivers/roster", ""},
		{"options", "GET", "/drivers/options", ""},
		{"page", "GET", id, ""},
		{"report", "GET", id + "/reports/" + uuid.NewString(), ""},
		{"add", "POST", "/drivers", `{"full_name": "Abebe", "phone": "0911234567"}`},
		{"change", "PATCH", id, `{}`},
		{"page", "PATCH", id, `{}`},
		{"set active", "POST", id + "/active", `{"active": true}`},
		{"page", "POST", id + "/active", `{"active": true}`},
		{"reset", "POST", id + "/reset", ""},
		{"remove", "POST", id + "/anonymise", ""},
		{"page", "POST", id + "/anonymise", ""},
	} {
		o := onTheRoad()
		o.fails = map[string]error{tt.fails: fleet.ErrNoDriver}
		if res := o.call(t, "admin", tt.method, tt.path, tt.body, nil); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s %s when %q fails: answered %d", tt.method, tt.path, tt.fails, res.StatusCode)
		}
	}
}
