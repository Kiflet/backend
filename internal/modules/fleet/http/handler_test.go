package http

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/app"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/versions"
)

var (
	today   = time.Date(2026, time.November, 19, 15, 0, 0, 0, time.UTC)
	company = uuid.New()
	truck   = uuid.New()
)

func dayOn(y int, m time.Month, d int) *time.Time {
	return new(time.Date(y, m, d, 0, 0, 0, 0, time.UTC))
}

// office is the use cases, played: it answers with what it is given and
// remembers what it was asked.
type office struct {
	page  app.VehiclePage
	all   []domain.ListedVehicle
	fails error

	asked   uuid.UUID // the company
	created domain.Details
	change  app.VehicleChange
	became  domain.Details // the page's vehicle once change is applied
	by      identity.Actor
	driver  uuid.UUID // reminded
}

func (o *office) List(_ context.Context, tenantID uuid.UUID, tab domain.Tab, search string) (domain.VehicleList, error) {
	o.asked = tenantID
	return domain.List(o.all, tab, search, today), o.fails
}

func (o *office) Page(_ context.Context, tenantID, _ uuid.UUID) (app.VehiclePage, error) {
	o.asked = tenantID
	return o.page, o.fails
}

func (o *office) Create(_ context.Context, by identity.Actor, d domain.Details) (fleet.Vehicle, error) {
	o.by, o.created = by, d
	return o.page.Vehicle, o.fails
}

func (o *office) Update(_ context.Context, by identity.Actor, c app.VehicleChange) error {
	o.by, o.change = by, c
	o.became = o.page.Details()
	c.Apply(&o.became)
	return c.Expected.Check(o.page.Version)
}

func (o *office) RemindDriver(_ context.Context, by identity.Actor, driverID uuid.UUID) error {
	o.by, o.driver = by, driverID
	return o.fails
}

// call sends the operations a request, as someone of a role, and reads the
// answer into out.
func (o *office) call(t *testing.T, role, method, path, body string, header http.Header, out any) *http.Response {
	t.Helper()
	return request(t, Deps{Vehicles: o, Papers: o}, role, method, path, body, header, out)
}

// request sends the operations a request.
func request(t *testing.T, d Deps, role, method, path, body string, header http.Header, out any) *http.Response {
	t.Helper()
	d.Site, d.Today = "https://kiflet.example", func() time.Time { return today }
	d.ReadOnly = func(p *identity.Principal) bool { return p.TenantName == "In debt" }
	h := New(d)
	ops := apihttp.Operations(struct {
		apihttp.NotMoved
		*Handler
	}{Handler: h}, apihttp.NewErrors(slog.New(slog.DiscardHandler)))
	r := chi.NewRouter()
	r.Get("/vehicles", ops.ListVehicles)
	r.Get("/vehicles/options", ops.GetVehicleOptions)
	r.Get("/vehicles/{id}", ops.GetVehicle)
	r.Post("/vehicles", ops.CreateVehicle)
	r.Patch("/vehicles/{id}", ops.UpdateVehicle)
	r.Post("/drivers/{id}/licence-reminder", ops.RemindLicence)
	r.Get("/drivers/roster", ops.GetRoster)
	r.Get("/drivers/options", ops.GetDriverOptions)
	r.Get("/drivers", ops.ListDrivers)
	r.Post("/drivers", ops.CreateDriver)
	r.Get("/drivers/{id}", ops.GetDriver)
	r.Patch("/drivers/{id}", ops.UpdateDriver)
	r.Post("/drivers/{id}/active", ops.SetDriverActive)
	r.Post("/drivers/{id}/reset", ops.ResetDriverPin)
	r.Post("/drivers/{id}/anonymise", ops.AnonymiseDriver)
	r.Get("/drivers/{id}/reports/{report}", ops.GetDriverReport)

	p := &identity.Principal{UserID: uuid.New(), TenantID: company, Role: strings.TrimSuffix(role, " in debt")}
	if p.Role != role {
		p.TenantName = "In debt"
	}
	ctx := identity.WithActor(identity.WithPrincipal(t.Context(), p), p.Actor(identity.SourceDashboard, "10.0.0.1", "test"))
	req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		req.Header[k] = v
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
	}
	return w.Result()
}

func TestListVehicles(t *testing.T) {
	o := &office{all: []domain.ListedVehicle{
		{ID: truck, Vehicle: domain.Vehicle{Plate: "3-A1 AA", Type: domain.Tanker, CapacityKg: 1000, InService: true, InsuredUntil: dayOn(2026, time.December, 1)}, Drivers: "Abebe", Loads: 1, OnRoad: true},
		{ID: uuid.New(), Vehicle: domain.Vehicle{Plate: "3-B2 AA", InService: true}},
	}}
	var got api.Vehicles
	if res := o.call(t, "fleet_manager", "GET", "/vehicles", "", nil, &got); res.StatusCode != http.StatusOK {
		t.Fatalf("answered %d", res.StatusCode)
	}
	if o.asked != company {
		t.Errorf("asked for company %s, want the caller's, %s", o.asked, company)
	}
	if got.Total != 2 || got.Page != 1 || got.PerPage != 50 || len(got.Vehicles) != 2 || got.CapacityKg != 1000 {
		t.Fatalf("the list: %+v", got)
	}
	first, second := got.Vehicles[0], got.Vehicles[1]
	if first.Id != truck || first.Type.Label != "Tanker" || *first.CapacityKg != 1000 || first.Group.Code != "road" || first.Insurance.State.Code != "due" {
		t.Errorf("the first: %+v", first)
	}
	if second.Type != nil || second.CapacityKg != nil || second.Insurance != nil || second.Group.Code != "available" {
		t.Errorf("what isn't recorded should be null: %+v", second)
	}
	if len(got.PapersDue) != 1 || got.PapersDue[0].Paper.Code != "insurance" || !got.PapersDue[0].OnRoad || got.PapersDue[0].Vehicle.Id != truck {
		t.Errorf("papers due: %+v", got.PapersDue)
	}
	if len(got.Tabs) != 6 || got.Tabs[0].Count != 2 || got.Tabs[5].Code != "papers" || got.Tabs[5].Count != 1 {
		t.Errorf("tabs: %+v", got.Tabs)
	}
}

func TestListVehiclesNarrowed(t *testing.T) {
	o := &office{all: []domain.ListedVehicle{
		{Vehicle: domain.Vehicle{Plate: "3-A1 AA", InService: true}, OnRoad: true},
		{Vehicle: domain.Vehicle{Plate: "3-B2 AA", InService: true}},
		{Vehicle: domain.Vehicle{Plate: "3-C3 AA"}},
	}}
	for _, tt := range []struct {
		query string
		want  []string
		total int
	}{
		{"?tab=out", []string{"3-C3 AA"}, 1},
		{"?q=b2", []string{"3-B2 AA"}, 1},
		{"?per_page=2", []string{"3-A1 AA", "3-B2 AA"}, 3},
		{"?per_page=2&page=2", []string{"3-C3 AA"}, 3},
		{"?page=9", []string{}, 3},
	} {
		var got api.Vehicles
		o.call(t, "dispatcher", "GET", "/vehicles"+tt.query, "", nil, &got)
		plates := []string{}
		for _, v := range got.Vehicles {
			plates = append(plates, v.Plate)
		}
		if !slices.Equal(plates, tt.want) || got.Total != tt.total {
			t.Errorf("%s: %v of %d, want %v of %d", tt.query, plates, got.Total, tt.want, tt.total)
		}
	}
	var failed api.Error
	if res := o.call(t, "dispatcher", "GET", "/vehicles?tab=lost", "", nil, &failed); res.StatusCode != http.StatusBadRequest || failed.Error.Message != `There is no tab "lost".` {
		t.Errorf("an unknown tab: %d, %+v", res.StatusCode, failed)
	}
}

// TestVehicleActions: what the page offers is what the caller may do.
func TestVehicleActions(t *testing.T) {
	o := &office{all: []domain.ListedVehicle{{Vehicle: domain.Vehicle{Plate: "3-A1 AA"}}}}
	for _, tt := range []struct {
		role      string
		page, row []string
	}{
		{"fleet_manager", []string{"add_vehicle"}, []string{"edit"}},
		{"admin in debt", []string{}, []string{"edit"}},
		{"dispatcher", []string{}, []string{}},
	} {
		var got api.Vehicles
		o.call(t, tt.role, "GET", "/vehicles", "", nil, &got)
		if !slices.Equal(got.Actions, tt.page) || !slices.Equal(got.Vehicles[0].Actions, tt.row) {
			t.Errorf("a %s: %v and %v, want %v and %v", tt.role, got.Actions, got.Vehicles[0].Actions, tt.page, tt.row)
		}
	}
}

func TestGetVehicleOptions(t *testing.T) {
	var got api.VehicleOptions
	(&office{}).call(t, "admin", "GET", "/vehicles/options", "", nil, &got)
	if len(got.Types) != len(domain.VehicleTypes) || got.Types[0].Code != "pickup" || got.Types[0].Label == "pickup" {
		t.Errorf("the types, with their words: %+v", got.Types)
	}
}

// tanker is a vehicle's page with everything recorded.
func tanker() app.VehiclePage {
	return app.VehiclePage{
		Vehicle: fleet.Vehicle{ID: truck, Version: 3, Vehicle: domain.Vehicle{
			Plate: "3-A1 AA", Type: domain.Tanker, CapacityKg: 1000, InService: true,
			InsuredUntil: dayOn(2026, time.November, 1), InspectionDue: dayOn(2027, time.May, 1),
		}},
		Drivers: []app.VehicleDriver{{ID: uuid.New(), Name: "Abebe", Active: true}},
		Loads: []fleet.Load{{
			ID: uuid.New(), TrackingNumber: "ET-20261101-ABCDEFGH23", Customer: "Selam", Origin: "Adama", Destination: "Mekelle",
			Status: "delivered", CreatedAt: today, DeliveredAt: &today,
		}},
	}
}

func TestGetVehicle(t *testing.T) {
	o := &office{page: tanker()}
	var got api.VehicleDetail
	res := o.call(t, "fleet_manager", "GET", "/vehicles/"+truck.String(), "", nil, &got)
	if res.StatusCode != http.StatusOK || res.Header.Get("Etag") != versions.Tag(3) {
		t.Errorf("answered %d with ETag %q", res.StatusCode, res.Header.Get("Etag"))
	}
	if o.asked != company || got.Id != truck || got.Insurance.State.Code != "lapsed" || got.Inspection.State.Code != "valid" {
		t.Errorf("the vehicle: %+v", got)
	}
	if len(got.Drivers) != 1 || got.Drivers[0].Name != "Abebe" || !got.Drivers[0].Active {
		t.Errorf("its drivers: %+v", got.Drivers)
	}
	if l := got.RecentShipments; len(l) != 1 || l[0].Status.Label != "Delivered" || l[0].Driver != nil || !l[0].DeliveredAt.Equal(today) {
		t.Errorf("its loads: %+v", l)
	}

	o.fails = fleet.ErrNoVehicle
	if res := o.call(t, "fleet_manager", "GET", "/vehicles/"+truck.String(), "", nil, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("one that isn't there: %d", res.StatusCode)
	}
}

func TestCreateVehicle(t *testing.T) {
	o := &office{page: tanker()}
	var got api.VehicleDetail
	res := o.call(t, "fleet_manager", "POST", "/vehicles",
		`{"plate":"3-A1 AA","type":"tanker","capacity_kg":1000,"insurance_expires_on":"2026-11-01","inspection_due_on":null}`, nil, &got)
	if res.StatusCode != http.StatusCreated || res.Header.Get("Location") != "/api/v1/vehicles/"+truck.String() || res.Header.Get("Etag") != versions.Tag(3) {
		t.Errorf("answered %d with %v", res.StatusCode, res.Header)
	}
	want := domain.Details{Plate: "3-A1 AA", Type: "tanker", CapacityKg: 1000, InService: true, InsuredUntil: "2026-11-01"}
	if o.created != want {
		t.Errorf("registered %+v, want %+v", o.created, want)
	}
	if o.by.TenantID != company || o.by.IP != "10.0.0.1" || got.Id != truck {
		t.Errorf("by %+v, answered %+v", o.by, got)
	}
}

// TestUpdateVehicleApplies: a field left out stays as it is, and null clears
// it.
func TestUpdateVehicleApplies(t *testing.T) {
	was := tanker().Details()
	for body, change := range map[string]func(*domain.Details){
		`{}`:                                  func(*domain.Details) {},
		`{"plate":"3-Z9 AA"}`:                 func(d *domain.Details) { d.Plate = "3-Z9 AA" },
		`{"in_service":false}`:                func(d *domain.Details) { d.InService = false },
		`{"type":null,"capacity_kg":null}`:    func(d *domain.Details) { d.Type, d.CapacityKg = "", 0 },
		`{"type":"van","capacity_kg":750.5}`:  func(d *domain.Details) { d.Type, d.CapacityKg = "van", 750.5 },
		`{"insurance_expires_on":null}`:       func(d *domain.Details) { d.InsuredUntil = "" },
		`{"inspection_due_on":"2028-01-31"}`:  func(d *domain.Details) { d.InspectionDue = "2028-01-31" },
		`{"insurance_expires_on":"2-12-26"}`:  func(d *domain.Details) { d.InsuredUntil = "2-12-26" }, // for the rules to refuse
		`{"in_service":null,"plate":null}`:    func(*domain.Details) {},
		`{"inspection_due_on":"","type":""}`:  func(d *domain.Details) { d.InspectionDue, d.Type = "", "" },
		`{"capacity_kg":0,"in_service":true}`: func(d *domain.Details) { d.CapacityKg = 0 },
	} {
		o, want := &office{page: tanker()}, was
		change(&want)
		if res := o.call(t, "admin", "PATCH", "/vehicles/"+truck.String(), body, nil, nil); res.StatusCode != http.StatusOK {
			t.Errorf("%s: answered %d", body, res.StatusCode)
		}
		if o.became != want || o.change.ID != truck {
			t.Errorf("%s:\n got %+v\nwant %+v", body, o.became, want)
		}
	}
}

func TestUpdateVehicleFromAnOldCopy(t *testing.T) {
	o := &office{page: tanker()}
	path := "/vehicles/" + truck.String()
	var stale api.VehicleVersionMismatch
	res := o.call(t, "admin", "PATCH", path, `{"plate":"3-Z9 AA"}`, http.Header{"If-Match": {versions.Tag(2)}}, &stale)
	if res.StatusCode != http.StatusPreconditionFailed || res.Header.Get("Etag") != versions.Tag(3) {
		t.Errorf("answered %d with ETag %q", res.StatusCode, res.Header.Get("Etag"))
	}
	if stale.Error.Code != versions.ErrMismatch.APICode() || stale.Current.Plate != "3-A1 AA" {
		t.Errorf("answered %+v", stale)
	}
	if res := o.call(t, "admin", "PATCH", path, `{"plate":"3-Z9 AA"}`, http.Header{"If-Match": {versions.Tag(3)}}, nil); res.StatusCode != http.StatusOK {
		t.Errorf("from the current copy: %d", res.StatusCode)
	}
}

func TestRemindLicence(t *testing.T) {
	o, driver := &office{}, uuid.New()
	var got api.OK
	if res := o.call(t, "admin", "POST", "/drivers/"+driver.String()+"/licence-reminder", "", nil, &got); res.StatusCode != http.StatusOK || !got.Ok {
		t.Errorf("answered %d, %+v", res.StatusCode, got)
	}
	if o.driver != driver || o.by.TenantID != company {
		t.Errorf("reminded %s, by %+v", o.driver, o.by)
	}
}

// TestFaults: a use case that fails is answered in the API's shape, and what
// went wrong inside isn't told.
func TestFaults(t *testing.T) {
	id := truck.String()
	for _, tt := range []struct{ method, path, body string }{
		{"GET", "/vehicles", ""},
		{"GET", "/vehicles/" + id, ""},
		{"POST", "/vehicles", `{"plate":"3-A1 AA"}`},
		{"PATCH", "/vehicles/" + id, `{}`},
		{"POST", "/drivers/" + id + "/licence-reminder", ""},
	} {
		o := &office{page: tanker(), fails: errors.New("connection refused")}
		var got api.Error
		res := o.call(t, "admin", tt.method, tt.path, tt.body, nil, &got)
		if res.StatusCode != http.StatusInternalServerError || strings.Contains(got.Error.Message, "refused") || got.Error.Message == "" {
			t.Errorf("%s %s: %d, %+v", tt.method, tt.path, res.StatusCode, got)
		}
	}
}
