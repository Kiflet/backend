package app

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/fleet/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/versions"
)

var errFull = apperror.Conflict("the plan has no place left")

// rename is a change to a driver's name, from any version.
func rename(p *played, name string) DriverChange {
	return DriverChange{ID: p.account.ID, Apply: func(d *DriverDetails) { d.Name = name }}
}

func TestAddDriver(t *testing.T) {
	p := someone()
	added, err := p.drivers().Add(t.Context(), p.office(), DriverDetails{
		Name: " Bekele  Alemu ", Phone: "+251 91 123 4567", VehicleID: " " + p.vehicle.ID.String(), LicenceUntil: "2028-01-05",
	})
	if err != nil {
		t.Fatal(err)
	}
	if added.Value != "2580" || !added.Texted || added.Name != "Bekele Alemu" {
		t.Errorf("added %+v", added)
	}
	if p.opened.Role != identity.RoleDriver || p.opened.TenantID != p.company.ID || *p.opened.Phone != number {
		t.Errorf("opened %+v", p.opened)
	}
	want := notify.Text{
		TenantID: p.company.ID, Phone: number, Purpose: notify.Credential,
		Body: "Abay Freight added you as a driver. On your phone open https://kiflet.example/driver and sign in with 0911234567 and PIN 2580.",
	}
	if len(p.texted) != 1 || p.texted[0] != want {
		t.Errorf("texted %+v", p.texted)
	}
	if len(p.audited) != 1 || p.audited[0].Action != "driver_created" || p.audited[0].EntityID != added.ID {
		t.Errorf("audited %+v", p.audited)
	}
	if !p.committed || !slices.Contains(p.ran, "SetDriverProfile") {
		t.Errorf("asked %q, committed: %v", p.ran, p.committed)
	}
}

// TestAddDriverAlone: a driver without a vehicle or a licence has no profile to
// record.
func TestAddDriverAlone(t *testing.T) {
	p := someone()
	if _, err := p.drivers().Add(t.Context(), p.office(), DriverDetails{Name: "Bekele", Phone: number}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"RequirePlace", "Company", "Open"}; !slices.Equal(p.ran, want) {
		t.Errorf("asked %q, want %q", p.ran, want)
	}
}

// TestAddDriverRefuses: the form comes first, then the plan, then the vehicle.
func TestAddDriverRefuses(t *testing.T) {
	good := DriverDetails{Name: "Bekele", Phone: number}
	for name, tt := range map[string]struct {
		change func(*played, *DriverDetails)
		fields []string
		want   error
	}{
		"nothing given, on a full plan": {
			func(p *played, d *DriverDetails) {
				*d, p.full = DriverDetails{LicenceUntil: "soon"}, errFull
			}, []string{"full_name", "phone", "licence_expires_on"}, nil,
		},
		"a full plan, and no such vehicle": {
			func(p *played, d *DriverDetails) { d.VehicleID, p.full = "a truck", errFull }, nil, errFull,
		},
		"an ID that isn't one":    {func(_ *played, d *DriverDetails) { d.VehicleID = "a truck" }, []string{"vehicle_id"}, nil},
		"somebody else's vehicle": {func(_ *played, d *DriverDetails) { d.VehicleID = uuid.NewString() }, []string{"vehicle_id"}, nil},
		"a vehicle that can't be read": {func(p *played, d *DriverDetails) {
			d.VehicleID, p.fails = p.vehicle.ID.String(), map[string]error{"GetVehicleByID": errLost}
		}, nil, errLost},
	} {
		t.Run(name, func(t *testing.T) {
			p, d := someone(), good
			tt.change(p, &d)
			_, err := p.drivers().Add(t.Context(), p.office(), d)
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("got %v, want %v", err, tt.want)
			}
			refused(t, err, tt.fields)
			if p.committed || len(p.texted) > 0 {
				t.Error("something was done all the same")
			}
		})
	}
}

// refused checks which fields an error names.
func refused(t *testing.T, err error, fields []string) {
	t.Helper()
	if len(fields) == 0 {
		return
	}
	e, ok := apperror.As(err)
	if !ok {
		t.Fatalf("got %v, want a refusal of %q", err, fields)
	}
	for _, f := range fields {
		if e.Field != f && e.Fields[f] == "" {
			t.Errorf("%s isn't named by %+v", f, e)
		}
	}
}

func TestChangeDriver(t *testing.T) {
	p := someone()
	p.account.Email = new("abebe@example.com")
	var was DriverDetails
	err := p.drivers().Change(t.Context(), p.office(), DriverChange{
		ID: p.account.ID, Expected: versions.Parse(versions.Tag(3)),
		Apply: func(d *DriverDetails) { was = *d; d.Name, d.VehicleID, d.LicenceUntil = "Abebe Kebede", "", "" },
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := (DriverDetails{Name: "Abebe", Phone: number, VehicleID: p.vehicle.ID.String(), LicenceUntil: "2027-01-05"}); was != want {
		t.Errorf("changed from %+v, want %+v", was, want)
	}
	// The office doesn't give a driver's address, so it stays.
	if p.saved.Name != "Abebe Kebede" || valueOf(p.saved.Email) != "abebe@example.com" {
		t.Errorf("saved %+v", p.saved)
	}
	if !slices.Contains(p.ran, "PaperRenewed licence") || !p.committed {
		t.Errorf("asked %q, committed: %v", p.ran, p.committed)
	}
	if len(p.audited) != 1 {
		t.Fatalf("audited %+v", p.audited)
	}
	before, after := p.audited[0].OldValue, p.audited[0].NewValue
	if before != (auditedDriver{"Abebe", number, "5 Jan 2027"}) || after != (auditedDriver{"Abebe Kebede", number, ""}) {
		t.Errorf("audited %+v as %+v", before, after)
	}
}

// TestSameLicence: the office is still reminded of a licence that a change
// leaves as it is.
func TestSameLicence(t *testing.T) {
	p := someone()
	if err := p.drivers().Change(t.Context(), p.office(), rename(p, "Abebe Kebede")); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(p.ran, "PaperRenewed licence") {
		t.Errorf("asked %q", p.ran)
	}
}

func TestChangeDriverRefuses(t *testing.T) {
	for name, tt := range map[string]struct {
		who    func(*played)
		change func(*DriverChange)
		fields []string
		want   error
	}{
		"nobody":              {func(p *played) { p.account.ID = uuid.Nil }, nil, nil, fleet.ErrNoDriver},
		"someone in the team": {func(p *played) { p.account.Role = "dispatcher" }, nil, nil, fleet.ErrNoDriver},
		"details removed":     {func(p *played) { p.account.DetailsRemovedAt = &now }, nil, nil, identity.ErrAnonymised},
		"a driver not listed": {func(p *played) { p.driver.ID = uuid.Nil }, nil, nil, fleet.ErrNoDriver},
		"an old copy": {
			nil, func(c *DriverChange) { c.Expected = versions.Parse(versions.Tag(2)) }, nil, versions.ErrMismatch,
		},
		"no name": {nil, func(c *DriverChange) { c.Apply = func(d *DriverDetails) { d.Name = "" } }, []string{"full_name"}, nil},
		"no such vehicle": {
			nil, func(c *DriverChange) { c.Apply = func(d *DriverDetails) { d.VehicleID = uuid.NewString() } }, []string{"vehicle_id"}, nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := someone()
			c := rename(p, "Kebede")
			if tt.who != nil {
				tt.who(p)
			}
			if tt.change != nil {
				tt.change(&c)
			}
			err := p.drivers().Change(t.Context(), p.office(), c)
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("got %v, want %v", err, tt.want)
			}
			refused(t, err, tt.fields)
			if p.committed {
				t.Error("something was stored all the same")
			}
		})
	}
}

func TestDriverLeavesAndReturns(t *testing.T) {
	p := someone()
	if err := p.drivers().SetActive(t.Context(), p.office(), p.account.ID, false); err != nil {
		t.Fatal(err)
	}
	if p.active == nil || *p.active || !slices.Contains(p.ran, "PaperRenewed licence") || p.audited[0].Action != "user_deactivated" {
		t.Errorf("left: active %v, asked %q, audited %+v", p.active, p.ran, p.audited)
	}
	p = someone()
	p.account.Active = false
	if err := p.drivers().SetActive(t.Context(), p.office(), p.account.ID, true); err != nil {
		t.Fatal(err)
	}
	if p.active == nil || !*p.active || slices.Contains(p.ran, "PaperRenewed licence") || p.audited[0].Action != "user_reactivated" {
		t.Errorf("returned: active %v, asked %q, audited %+v", p.active, p.ran, p.audited)
	}
	// Said twice, it is done once.
	p = someone()
	if err := p.drivers().SetActive(t.Context(), p.office(), p.account.ID, true); err != nil || p.active != nil || len(p.audited) > 0 {
		t.Errorf("already active: %v, %v, %+v", err, p.active, p.audited)
	}
}

func TestSetActiveRefuses(t *testing.T) {
	for name, tt := range map[string]struct {
		who    func(*played)
		active bool
		want   string
	}{
		"nobody":                {func(p *played) { p.account.ID = uuid.Nil }, false, "Driver not found."},
		"someone in the team":   {func(p *played) { p.account.Role = "dispatcher" }, false, "Driver not found."},
		"with loads":            {func(p *played) { p.loads = 2 }, false, "Abebe has 2 active shipments. Reassign them first."},
		"whose details went":    {func(p *played) { p.account.Active, p.account.DetailsRemovedAt = false, &now }, true, identity.ErrAnonymised.Error()},
		"with no place for one": {func(p *played) { p.account.Active, p.full = false, errFull }, true, errFull.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			p := someone()
			id := p.account.ID
			tt.who(p)
			err := p.drivers().SetActive(t.Context(), p.office(), id, tt.active)
			if e, ok := apperror.As(err); !ok || e.Message != tt.want {
				t.Errorf("got %v, want %q", err, tt.want)
			}
			if p.active != nil || p.committed {
				t.Error("it was done all the same")
			}
		})
	}
}

func TestResetPINAndRemoveDetails(t *testing.T) {
	p := someone()
	given, err := p.drivers().ResetPIN(t.Context(), p.office(), p.account.ID)
	if err != nil || given.Value != "1470" || !given.Texted || given.ID != p.account.ID {
		t.Errorf("a new PIN: %+v, %v", given, err)
	}
	if err := p.drivers().RemoveDetails(t.Context(), p.office(), p.account.ID); err != nil || !slices.Contains(p.ran, "AnonymisePerson") {
		t.Errorf("details removed: %v, asked %q", err, p.ran)
	}
	p = someone()
	p.account.Role = "admin"
	_, err = p.drivers().ResetPIN(t.Context(), p.office(), p.account.ID)
	if gone := p.drivers().RemoveDetails(t.Context(), p.office(), p.account.ID); !errors.Is(err, fleet.ErrNoDriver) || !errors.Is(gone, fleet.ErrNoDriver) {
		t.Errorf("someone in the team: %v and %v", err, gone)
	}
	if slices.Contains(p.ran, "GiveTemporary") || slices.Contains(p.ran, "AnonymisePerson") {
		t.Errorf("asked %q", p.ran)
	}
}

func TestDriversPage(t *testing.T) {
	p := someone()
	page, err := p.drivers().List(t.Context(), p.company.ID, domain.TabAll, " 50%_ ")
	if err != nil || len(page.Shown) != 1 || len(page.LicencesDue) != 1 || page.Places.Plan != "Starter" {
		t.Errorf("the page: %+v, %v", page, err)
	}
	if !slices.ContainsFunc(p.args["ListDrivers"], func(a any) bool { s, ok := a.(*string); return ok && s != nil && *s == `50\%\_` }) {
		t.Errorf("searched with %v", p.args["ListDrivers"])
	}
	options, err := p.drivers().Options(t.Context(), p.company.ID)
	if err != nil || len(options.Vehicles) != 1 || options.Places.Allowed != 10 {
		t.Errorf("the form's options: %+v, %v", options, err)
	}
	one, err := p.drivers().Page(t.Context(), p.company.ID, p.account.ID)
	if err != nil || one.Name != "Abebe" || one.Now.Vehicle.Plate != "3-A1 AA" || one.Position == nil ||
		len(one.Loads) != 1 || len(one.Phones) != 1 || len(one.Reports) != 1 {
		t.Errorf("a driver's page: %+v, %v", one, err)
	}
	if _, err := p.drivers().Page(t.Context(), uuid.New(), p.account.ID); !errors.Is(err, identity.ErrNoUser) {
		t.Errorf("another company's: %v", err)
	}
	if report, err := p.drivers().Report(t.Context(), p.company.ID, p.account.ID, uuid.New()); err != nil || !json.Valid(report) {
		t.Errorf("a report: %s, %v", report, err)
	}
}

// TestDriverOf: what isn't stored of a driver is nothing, and not a zero.
func TestNames(t *testing.T) {
	p := someone()
	names, err := Fleet{}.Names(t.Context(), p, p.company.ID)
	if err != nil || len(names.Drivers) != 1 || names.Drivers[0] != (fleet.DriverName{ID: p.account.ID, Name: "Abebe", Active: true}) {
		t.Errorf("drivers: %+v, %v", names.Drivers, err)
	}
	if len(names.Vehicles) != 1 || names.Vehicles[0].Plate != "3-A1 AA" {
		t.Errorf("vehicles: %+v", names.Vehicles)
	}
	for _, query := range []string{"ListDriverNames", "ListVehiclesWithDrivers"} {
		p := someone()
		p.fails = map[string]error{query: errors.New("the database is down")}
		if _, err := (Fleet{}).Names(t.Context(), p, p.company.ID); err == nil {
			t.Errorf("without %s, no error", query)
		}
	}
}

func TestDriverOf(t *testing.T) {
	if d := driverOf(store.ListDriversRow{}); d.Vehicle != nil || d.Load != nil || d.App != nil || d.Position != nil {
		t.Errorf("a driver just added: %+v", d)
	}
	d := driverOf(store.ListDriversRow{
		LoadID: uuid.New(), LoadTracking: "KF-1", LoadStatus: "in_transit", LastSyncAt: &now, ClockOffSeconds: -90,
		PositionLat: 9, PositionAt: &now,
	})
	if d.Load.TrackingNumber != "KF-1" || d.App.ClockOff != -90*time.Second || d.Position.Lat != 9 {
		t.Errorf("a driver on the road: %+v", d)
	}
}

func TestRemindDriver(t *testing.T) {
	p := someone()
	if err := p.papers().RemindDriver(t.Context(), p.office(), p.account.ID); err != nil {
		t.Fatal(err)
	}
	want := notify.Text{
		TenantID: p.company.ID, Phone: number, Purpose: notify.DriverMessage,
		Body: "Abay Freight: your driving licence runs out on 5 Jan 2027. Please renew it and show the office the new one.",
	}
	if len(p.texted) != 1 || p.texted[0] != want || len(p.audited) != 1 || p.audited[0].Action != "licence_reminder_sent" {
		t.Errorf("texted %+v, audited %+v", p.texted, p.audited)
	}

	for name, tt := range map[string]struct {
		who  func(*played)
		want string
	}{
		"nobody":              {func(p *played) { p.account.ID = uuid.Nil }, "Person not found."},
		"someone in the team": {func(p *played) { p.account.Role = "dispatcher" }, "Driver not found."},
		"who left":            {func(p *played) { p.account.Active = false }, "Driver not found."},
		"not due": {
			func(p *played) { p.driver.LicenceExpiresOn = nil }, "Abebe's licence isn't due for renewal.",
		},
		"without a phone": {func(p *played) { p.account.Phone = nil }, "Abebe has no phone number to text."},
	} {
		t.Run(name, func(t *testing.T) {
			p := someone()
			id := p.account.ID
			tt.who(p)
			err := p.papers().RemindDriver(t.Context(), p.office(), id)
			if e, ok := apperror.As(err); !ok || e.Message != tt.want || len(p.texted) > 0 {
				t.Errorf("got %v and texted %+v, want %q", err, p.texted, tt.want)
			}
		})
	}
}

// TestDriversLeftUndone: when any step fails, the caller is told, and nothing of
// a change is stored.
func TestDriversLeftUndone(t *testing.T) {
	change := func(p *played) error {
		c := rename(p, "Kebede")
		c.Apply = func(d *DriverDetails) { d.LicenceUntil = "2029-01-01" }
		return p.drivers().Change(t.Context(), p.office(), c)
	}
	for name, do := range map[string]func(p *played) error{
		"add": func(p *played) error {
			_, err := p.drivers().Add(t.Context(), p.office(), DriverDetails{Name: "Bekele", Phone: number, VehicleID: p.vehicle.ID.String()})
			return err
		},
		"change": change,
		"leave":  func(p *played) error { return p.drivers().SetActive(t.Context(), p.office(), p.account.ID, false) },
		"return": func(p *played) error {
			p.account.Active = false
			return p.drivers().SetActive(t.Context(), p.office(), p.account.ID, true)
		},
		"reset": func(p *played) error {
			_, err := p.drivers().ResetPIN(t.Context(), p.office(), p.account.ID)
			return err
		},
		"remove": func(p *played) error { return p.drivers().RemoveDetails(t.Context(), p.office(), p.account.ID) },
		"remind": func(p *played) error { return p.papers().RemindDriver(t.Context(), p.office(), p.account.ID) },
		"list": func(p *played) error {
			_, err := p.drivers().List(t.Context(), p.company.ID, domain.TabAll, "")
			return err
		},
		"options": func(p *played) error {
			_, err := p.drivers().Options(t.Context(), p.company.ID)
			return err
		},
		"page": func(p *played) error {
			_, err := p.drivers().Page(t.Context(), p.company.ID, p.account.ID)
			return err
		},
		"report": func(p *played) error {
			_, err := p.drivers().Report(t.Context(), p.company.ID, p.account.ID, uuid.New())
			return err
		},
	} {
		all := someone()
		if err := do(all); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, step := range all.ran {
			p := someone()
			p.fails = map[string]error{step: errLost}
			if err := do(p); !errors.Is(err, errLost) {
				t.Errorf("%s, when %s fails: %v", name, step, err)
			}
			if p.committed {
				t.Errorf("%s, when %s fails: stored all the same", name, step)
			}
		}
	}
}
