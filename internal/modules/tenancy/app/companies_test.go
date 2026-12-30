package app

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/modules/tenancy/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/versions"
)

var errDown = errors.New("the database is down")

// abay is a company there is.
func abay() store.Tenant {
	return store.Tenant{
		ID: uuid.New(), Version: 4, IsActive: true, Plan: "fleet", Name: "Abay Freight", Tin: new("0012345678"),
		ContactPhone: new("0911234567"), RegionCity: "Adama", MaxActivePerDriver: 3, SmsOnDelayed: true, CustomerLanguage: "am",
	}
}

func companiesOn(p *played) (*Companies, *recorded) {
	log := &recorded{}
	return NewCompanies(CompaniesDeps{DB: p, Audit: log}), log
}

func TestGet(t *testing.T) {
	p := &played{company: abay()}
	c, _ := companiesOn(p)
	got, err := c.Get(t.Context(), p, p.company.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := tenancy.Company{
		ID: p.company.ID, Version: 4, Active: true, Plan: "fleet",
		Settings: tenancy.Settings{
			Name: "Abay Freight", TIN: "0012345678", ContactPhone: "0911234567", RegionCity: "Adama",
			MaxActivePerDriver: 3, SMSOnDelayed: true, CustomerLanguage: "am",
		},
	}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if _, err := c.Get(t.Context(), p, uuid.New()); !errors.Is(err, tenancy.ErrNoCompany) {
		t.Errorf("one that isn't there: %v, want %v", err, tenancy.ErrNoCompany)
	}
	p.fails = map[string]error{"GetTenantByID": errDown}
	if _, err := c.Get(t.Context(), p, p.company.ID); !errors.Is(err, errDown) || apperror.IsNotFound(err) {
		t.Errorf("a query that fails: %v, want %v", err, errDown)
	}
}

func TestNames(t *testing.T) {
	p := &played{}
	c, _ := companiesOn(p)
	if got, err := c.Names(t.Context(), p, nil); err != nil || got == nil || len(p.ran) != 0 {
		t.Errorf("of none: %v, %v, asking %v", got, err, p.ran)
	}
	// Names cut short by a lost connection must not pass for all of them.
	for when, p := range map[string]*played{
		"asking":         {fails: map[string]error{"TenantNamesByIDs": errDown}},
		"reading a name": {lost: lostRows{scan: errDown}},
		"at the end":     {lost: lostRows{end: errDown}},
	} {
		if got, err := c.Names(t.Context(), p, []uuid.UUID{uuid.New()}); !errors.Is(err, errDown) || got != nil {
			t.Errorf("the database lost %s: %v, %v, want %v", when, got, err, errDown)
		}
	}
}

func TestHold(t *testing.T) {
	p := &played{company: abay()}
	c, _ := companiesOn(p)
	hold := func(id uuid.UUID) (got tenancy.Company, err error) {
		err = p.InTx(t.Context(), func(ctx context.Context, tx *database.Tx) error {
			got, err = c.Hold(ctx, tx, id)
			return err
		})
		return got, err
	}
	if got, err := hold(p.company.ID); err != nil || got != companyOf(p.company) || !slices.Equal(p.ran, []string{"GetTenantForUpdate"}) {
		t.Errorf("held %+v, %v, by %v", got, err, p.ran)
	}
	if got, err := hold(uuid.New()); !errors.Is(err, tenancy.ErrNoCompany) || got != (tenancy.Company{}) {
		t.Errorf("one that isn't there: %+v, %v", got, err)
	}
	p.fails = map[string]error{"GetTenantForUpdate": errDown}
	if _, err := hold(p.company.ID); !errors.Is(err, errDown) || apperror.IsNotFound(err) {
		t.Errorf("a query that fails: %v, want %v", err, errDown)
	}
}

func TestCreate(t *testing.T) {
	p := &played{taken: 2}
	c, _ := companiesOn(p)
	got, err := c.Create(t.Context(), p, tenancy.NewCompany{Name: "Selam & Sons"})
	if err != nil || got.Name != "Selam & Sons" || got.ID == uuid.Nil {
		t.Fatalf("%+v, %v", got, err)
	}
	for i, want := range []string{`^selam-sons$`, `^selam-sons-\d{4}$`, `^selam-sons-\d{4}$`} {
		if !regexp.MustCompile(want).MatchString(p.addresses[i]) {
			t.Errorf("address %d: %q, want %s", i+1, p.addresses[i], want)
		}
	}
}

func TestCreateFails(t *testing.T) {
	// It gives up after a few, rather than trying for ever.
	taken := &played{taken: 1000}
	c, _ := companiesOn(taken)
	if _, err := c.Create(t.Context(), taken, tenancy.NewCompany{Name: "Selam"}); !errors.Is(err, errNoAddress) {
		t.Errorf("every address taken: %v, want %v", err, errNoAddress)
	}
	if len(taken.addresses) != addressTries {
		t.Errorf("tried %d addresses, want %d", len(taken.addresses), addressTries)
	}
	down := &played{fails: map[string]error{"CreateTenant": errDown}}
	if _, err := c.Create(t.Context(), down, tenancy.NewCompany{Name: "Selam"}); !errors.Is(err, errDown) {
		t.Errorf("%v, want %v", err, errDown)
	}
}

func TestChangeSettings(t *testing.T) {
	p := &played{company: abay()}
	c, log := companiesOn(p)
	by := identity.Actor{Role: "admin", TenantID: p.company.ID, UserID: uuid.New()}
	got, err := c.ChangeSettings(t.Context(), by, SettingsChange{
		Expected: versions.Expected{4},
		Apply: func(s *tenancy.Settings) {
			if s.Name != "Abay Freight" {
				t.Errorf("given %q, want the settings as they are", s.Name)
			}
			s.Name, s.CustomerLanguage = "  Abay   Transport ", ""
		},
	})
	if err != nil || got.Name != "Abay Transport" || got.Version != 5 || !p.committed {
		t.Fatalf("%+v, %v, committed %v", got, err, p.committed)
	}
	if got.CustomerLanguage != "am" {
		t.Errorf("the language left empty became %q, want the company's", got.CustomerLanguage)
	}
	if len(*log) != 1 {
		t.Fatalf("recorded %v", *log)
	}
	e := (*log)[0]
	was, _ := e.OldValue.(store.Tenant)
	now, _ := e.NewValue.(store.Tenant)
	if e.Action != "settings_updated" || e.EntityType != audit.OnCompany || e.EntityID != p.company.ID || e.UserID != by.UserID ||
		was.Name != "Abay Freight" || now.Name != "Abay Transport" {
		t.Errorf("recorded %+v", e)
	}
}

// TestChangeSettingsRefused: nothing is stored, and nothing recorded.
func TestChangeSettingsRefused(t *testing.T) {
	for _, tt := range []struct {
		name   string
		role   string
		change SettingsChange
		fails  string
		want   error
	}{
		{name: "a fleet manager", role: "fleet_manager", want: identity.ErrNotAllowed},
		{name: "a dispatcher", role: "dispatcher", want: identity.ErrNotAllowed},
		{name: "changed since", role: "admin", change: SettingsChange{Expected: versions.Expected{3}}, want: versions.ErrMismatch},
		{name: "held by a failing query", role: "admin", fails: "GetTenantForUpdate", want: errDown},
		{name: "not saved", role: "admin", fails: "UpdateTenantSettings", want: errDown},
	} {
		p := &played{company: abay(), fails: map[string]error{tt.fails: errDown}}
		c, log := companiesOn(p)
		if tt.change.Apply == nil {
			tt.change.Apply = func(*tenancy.Settings) {}
		}
		by := identity.Actor{Role: tt.role, TenantID: p.company.ID}
		if _, err := c.ChangeSettings(t.Context(), by, tt.change); !errors.Is(err, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, err, tt.want)
		}
		if p.committed || len(*log) != 0 {
			t.Errorf("%s: committed %v, recorded %v", tt.name, p.committed, *log)
		}
	}

	p := &played{company: abay()}
	c, _ := companiesOn(p)
	_, err := c.ChangeSettings(t.Context(), identity.Actor{Role: "admin", TenantID: p.company.ID}, SettingsChange{
		Apply: func(s *tenancy.Settings) { s.RegionCity = "Atlantis" },
	})
	if e, ok := apperror.As(err); !ok || e.Field != "region_city" || slices.Contains(p.ran, "UpdateTenantSettings") {
		t.Errorf("a town there is none of: %v, after %v", err, p.ran)
	}
}

func TestSettings(t *testing.T) {
	p := &played{company: abay()}
	c, _ := companiesOn(p)
	by := identity.Actor{Role: "admin", TenantID: p.company.ID}
	if got, err := c.Settings(t.Context(), by); err != nil || got.Name != "Abay Freight" {
		t.Errorf("an admin reads %+v, %v", got, err)
	}
	by.Role = "dispatcher"
	if _, err := c.Settings(t.Context(), by); !errors.Is(err, identity.ErrNotAllowed) {
		t.Errorf("a dispatcher: %v, want %v", err, identity.ErrNotAllowed)
	}
}

func TestSetActive(t *testing.T) {
	p := &played{company: abay()}
	c, log := companiesOn(p)
	operator := identity.Actor{Role: "platform_admin", TenantID: uuid.New(), UserID: uuid.New()}
	for _, active := range []bool{false, true} {
		if err := c.SetActive(t.Context(), operator, p.company.ID, active); err != nil || p.company.IsActive != active {
			t.Errorf("made active %v: it is %v, %v", active, p.company.IsActive, err)
		}
	}
	if len(*log) != 2 || (*log)[0].Action != "tenant_suspended" || (*log)[1].Action != "tenant_restored" ||
		(*log)[0].EntityID != p.company.ID || (*log)[0].TenantID != operator.TenantID {
		t.Errorf("recorded %+v", *log)
	}
}

func TestSetActiveRefused(t *testing.T) {
	p := &played{company: abay()}
	c, log := companiesOn(p)
	operator := identity.Actor{Role: "platform_admin", TenantID: uuid.New()}
	if err := c.SetActive(t.Context(), identity.Actor{Role: "admin", TenantID: uuid.New()}, p.company.ID, false); !errors.Is(err, identity.ErrNotAllowed) {
		t.Errorf("another company's admin: %v, want %v", err, identity.ErrNotAllowed)
	}
	if err := c.SetActive(t.Context(), operator, operator.TenantID, false); apperror.IsNotFound(err) || err == nil {
		t.Errorf("the operator's own account: %v", err)
	}
	if err := c.SetActive(t.Context(), operator, uuid.New(), false); !errors.Is(err, tenancy.ErrNoCompany) {
		t.Errorf("one that isn't there: %v, want %v", err, tenancy.ErrNoCompany)
	}
	p.fails = map[string]error{"SetTenantActive": errDown}
	if err := c.SetActive(t.Context(), operator, p.company.ID, false); !errors.Is(err, errDown) {
		t.Errorf("%v, want %v", err, errDown)
	}
	if !p.company.IsActive || p.committed || len(*log) != 0 {
		t.Errorf("active %v, committed %v, recorded %v", p.company.IsActive, p.committed, *log)
	}
}
