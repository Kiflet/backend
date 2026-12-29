package app

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// TestSigningIn is who gets in to the dashboard and to the driver app, what
// the others are told, and what the audit log says of it.
func TestSigningIn(t *testing.T) {
	const office, app = "dashboard", "driver app"
	suspended := identity.Suspended("help@kiflet.example")
	for name, c := range map[string]struct {
		at, role, with string
		but            func(p *played)
		want           error
		did            []audit.Action
	}{
		"the office":            {office, domain.RoleDispatcher, password, nil, nil, []audit.Action{"login"}},
		"a driver":              {app, domain.RoleDriver, pin, nil, nil, []audit.Action{"login"}},
		"a wrong password":      {office, domain.RoleAdmin, "wrong", nil, identity.ErrWrongDetails, []audit.Action{"login_failed"}},
		"a wrong PIN":           {app, domain.RoleDriver, "9999", nil, identity.ErrWrongDetails, []audit.Action{"login_failed"}},
		"nobody, in the app":    {app, domain.RoleDriver, pin, func(p *played) { p.nobody = true }, identity.ErrWrongDetails, nil},
		"nobody, at the office": {office, domain.RoleAdmin, password, func(p *played) { p.nobody = true }, identity.ErrWrongDetails, nil},
		"no password yet": {
			office, domain.RoleAdmin, "nobody's",
			func(p *played) { p.person.PasswordHash = nil }, identity.ErrWrongDetails, []audit.Action{"login_failed"},
		},
		"the fifth wrong one": {
			office, domain.RoleAdmin, "wrong",
			func(p *played) { p.person.FailedLoginAttempts = 4 }, identity.ErrLocked, []audit.Action{"login_locked"},
		},
		"locked, with the right one": {
			office, domain.RoleAdmin, password,
			func(p *played) { p.person.LockedUntil = new(now.Add(time.Second)) }, identity.ErrLocked, nil,
		},
		"a lock that has ended": {
			office, domain.RoleAdmin, password,
			func(p *played) { p.person.LockedUntil = new(now) }, nil, []audit.Action{"login"},
		},
		// Whose number it is, is told only to whoever proves that it is theirs.
		"a driver at the office":              {office, domain.RoleDriver, pin, nil, identity.ErrWrongApp, nil},
		"a driver at the office, guessed at":  {office, domain.RoleDriver, "9999", nil, identity.ErrWrongDetails, []audit.Action{"login_failed"}},
		"the office in the app":               {app, domain.RoleAdmin, password, nil, identity.ErrOfficeAccount, nil},
		"the office in the app, guessed at":   {app, domain.RoleAdmin, "9999", nil, identity.ErrWrongDetails, []audit.Action{"login_failed"}},
		"deactivated":                         {office, domain.RoleAdmin, password, func(p *played) { p.person.IsActive = false }, identity.ErrDeactivated, nil},
		"of a suspended company":              {app, domain.RoleDriver, pin, func(p *played) { p.company.Active = false }, suspended, nil},
		"the operator of a suspended company": {office, domain.RolePlatformAdmin, password, func(p *played) { p.company.Active = false }, nil, []audit.Action{"login"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := someone(c.role)
			if c.but != nil {
				c.but(p)
			}
			var in *identity.SignedIn
			var err error
			if c.at == app {
				in, err = p.access().SignInDriver(t.Context(), "+251 911 23 45 67", c.with, browser)
			} else {
				in, err = p.access().SignInStaff(t.Context(), StaffDetails{Identifier: " +251911234567 ", Password: c.with}, browser)
			}
			if !same(err, c.want) {
				t.Fatalf("%v, want %v", err, c.want)
			}
			if !slices.Equal(p.did(), c.did) {
				t.Errorf("recorded %v, want %v", p.did(), c.did)
			}
			for _, e := range p.audited {
				if e.EntityID != p.person.ID || e.UserID != p.person.ID || e.TenantID != p.company.ID || e.IP != browser.IP {
					t.Errorf("recorded %+v", e)
				}
			}
			if (in != nil) != (c.want == nil) || p.asked("CreateSession") != (c.want == nil) {
				t.Errorf("signed in: %+v", in)
			}
			if in != nil && c.at == app != p.asked("RevokeOtherUserSessions") {
				t.Errorf("a driver is signed in on one phone, the office on several: %v", p.ran)
			}
		})
	}
}

// same says whether two errors are one, or tell a person the same.
func same(got, want error) bool {
	if errors.Is(got, want) {
		return true
	}
	a, ok := apperror.As(got)
	b, also := apperror.As(want)
	return ok && also && a.Kind == b.Kind && a.Code == b.Code && a.Message == b.Message
}

func TestLockingAnAccount(t *testing.T) {
	p := someone(domain.RoleDriver)
	p.person.FailedLoginAttempts = 4
	if _, err := p.access().SignInDriver(t.Context(), number, "9999", browser); !errors.Is(err, identity.ErrLocked) {
		t.Fatal(err)
	}
	until, _ := p.args["LockUserAccount"][1].(*time.Time)
	if until == nil || !until.Equal(now.Add(15*time.Minute)) {
		t.Errorf("locked until %v", until)
	}
}

// TestWhatCannotBeSignedInWith is refused before anybody is looked for.
func TestWhatCannotBeSignedInWith(t *testing.T) {
	for name, c := range map[string]struct{ identifier, password, field string }{
		"nothing":         {" ", password, "identifier"},
		"no password":     {address, "", "identifier"},
		"neither of them": {"almaz", password, "identifier"},
	} {
		p := someone(domain.RoleAdmin)
		_, err := p.access().SignInStaff(t.Context(), StaffDetails{Identifier: c.identifier, Password: c.password}, browser)
		if e, ok := apperror.As(err); !ok || e.Field != c.field || len(p.ran) != 0 {
			t.Errorf("%s: %v, after %v", name, err, p.ran)
		}
	}
	p := someone(domain.RoleDriver)
	_, err := p.access().SignInDriver(t.Context(), "12", pin, browser)
	if e, ok := apperror.As(err); !ok || e.Field != "phone" || len(p.ran) != 0 {
		t.Errorf("a number that isn't one: %v, after %v", err, p.ran)
	}
}

func TestSigningOut(t *testing.T) {
	p := someone(domain.RoleDriver)
	if err := p.access().SignOut(t.Context(), p.actor(), p.session.SessionID); err != nil {
		t.Fatal(err)
	}
	if got := p.args["RevokeSessionByUser"]; got[0] != p.session.SessionID || got[1] != p.person.ID {
		t.Errorf("ended %v", got)
	}
	if !slices.Equal(p.did(), []audit.Action{"logout"}) {
		t.Errorf("recorded %v", p.did())
	}
}
