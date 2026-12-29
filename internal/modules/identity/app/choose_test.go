package app

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/pkg/hash"
)

// TestChoosing a password or a PIN: the current one is asked for, except of
// someone who signed in with a temporary one.
func TestChoosing(t *testing.T) {
	t.Parallel() // passwords take long to hash
	temporary := func(p *played) { p.person.PasswordResetRequired = true }
	for name, c := range map[string]struct {
		role, current, chosen string
		but                   func(p *played)
		// field is what the refusal names, and refused any other.
		field   string
		refused error
	}{
		"a password":                     {domain.RoleAdmin, password, "another-horse-2", nil, "", nil},
		"a PIN":                          {domain.RoleDriver, pin, "7391", nil, "", nil},
		"a password after a temporary":   {domain.RoleAdmin, "", "another-horse-2", temporary, "", nil},
		"a PIN after a temporary":        {domain.RoleDriver, "", "7391", temporary, "", nil},
		"not knowing the password":       {domain.RoleAdmin, "wrong", "another-horse-2", nil, "current_password", nil},
		"not knowing the PIN":            {domain.RoleDriver, "9999", "7391", nil, "current_pin", nil},
		"the same password":              {domain.RoleAdmin, password, password, nil, "new_password", nil},
		"the same PIN, after an admin's": {domain.RoleDriver, "", pin, temporary, "new_pin", nil},
		"a short password":               {domain.RoleAdmin, password, "short", nil, "new_password", nil},
		"a PIN anyone would guess":       {domain.RoleDriver, pin, "1234", nil, "new_pin", nil},
		"someone gone": {
			domain.RoleAdmin, password, "another-horse-2", func(p *played) { p.nobody = true }, "", identity.ErrNoUser,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := someone(c.role)
			if c.but != nil {
				c.but(p)
			}
			var err error
			query, did := "UpdatePassword", audit.Action("password_changed")
			check := hash.CheckPassword
			if c.role == domain.RoleDriver {
				query, did, check = "UpdatePIN", "pin_changed", hash.CheckPIN
				err = p.access().ChangePIN(t.Context(), p.actor(), c.current, c.chosen)
			} else {
				err = p.access().ChangePassword(t.Context(), p.actor(), p.session.SessionID, c.current, c.chosen)
			}
			if c.field != "" || c.refused != nil {
				if e, ok := apperror.As(err); !ok || e.Field != c.field || c.refused != nil && !errors.Is(err, c.refused) {
					t.Errorf("%v, want one about %q", err, c.field)
				}
				if p.asked(query) || len(p.did()) != 0 {
					t.Errorf("refused, and yet: %v", p.ran)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			h, _ := p.args[query][1].(*string)
			if !p.committed || !check(c.chosen, *h) || p.args[query][2] != false || !slices.Equal(p.did(), []audit.Action{did}) {
				t.Errorf("%v with %v, recorded %v", p.ran, p.args[query], p.did())
			}
			if ended := p.args["RevokeOtherUserSessions"]; c.role != domain.RoleDriver && ended[1] != p.session.SessionID {
				t.Errorf("signed out of all but %v", ended)
			}
		})
	}

	p := someone(domain.RoleDriver)
	if err := p.access().ChangePassword(t.Context(), p.actor(), uuid.Nil, pin, "another-horse-2"); !errors.Is(err, identity.ErrNotAllowed) {
		t.Errorf("a driver's password: %v", err)
	}
	p = someone(domain.RoleAdmin)
	if err := p.access().ChangePIN(t.Context(), p.actor(), password, "7391"); !errors.Is(err, identity.ErrNotAllowed) {
		t.Errorf("the office's PIN: %v", err)
	}
}

// admin is an administrator of p's company, and somebody else.
func admin(p *played) identity.Actor {
	return identity.Actor{UserID: uuid.New(), TenantID: p.company.ID, Name: "Office", Role: domain.RoleAdmin}
}

// TestGivingATemporaryOne is who may, to whom, and how it is passed on.
func TestGivingATemporaryOne(t *testing.T) {
	t.Parallel() // passwords take long to hash
	const drivers = "Abay Freight: your temporary driver app PIN is "
	const offices = "Abay Freight: your temporary dashboard password is "
	for name, c := range map[string]struct {
		to, by  string
		but     func(p *played)
		refused error
		text    string
	}{
		"a driver, by the fleet's manager":      {domain.RoleDriver, domain.RoleFleetManager, nil, nil, drivers},
		"a dispatcher, by an administrator":     {domain.RoleDispatcher, domain.RoleAdmin, nil, nil, offices},
		"a driver without a phone":              {domain.RoleDriver, domain.RoleAdmin, func(p *played) { p.person.Phone = nil }, nil, ""},
		"a dispatcher, by the fleet's manager":  {domain.RoleDispatcher, domain.RoleFleetManager, nil, identity.ErrNotAllowed, ""},
		"a driver, by a dispatcher":             {domain.RoleDriver, domain.RoleDispatcher, nil, identity.ErrNotAllowed, ""},
		"someone whose details were removed":    {domain.RoleDriver, domain.RoleAdmin, func(p *played) { p.person.AnonymisedAt = &now }, identity.ErrAnonymised, ""},
		"someone of another company, or nobody": {domain.RoleDriver, domain.RoleAdmin, func(p *played) { p.nobody = true }, identity.ErrNoUser, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := someone(c.to)
			if c.but != nil {
				c.but(p)
			}
			by := admin(p)
			by.Role = c.by
			got, err := p.access().GiveTemporary(t.Context(), by, p.person.ID)
			if !errors.Is(err, c.refused) {
				t.Fatalf("%v, want %v", err, c.refused)
			}
			if c.refused != nil {
				if got.Value != "" || p.committed || len(p.texted) != 0 {
					t.Errorf("refused, and yet %+v and %v", got, p.texted)
				}
				return
			}
			query, check, valid := "UpdatePassword", hash.CheckPassword, domain.CheckPassword
			if c.to == domain.RoleDriver {
				query, check, valid = "UpdatePIN", hash.CheckPIN, domain.CheckPIN
			}
			h, _ := p.args[query][1].(*string)
			if !check(got.Value, *h) || p.args[query][2] != true || valid(got.Value) != nil {
				t.Errorf("%q, kept with %v", got.Value, p.args[query])
			}
			if !p.committed || !p.asked("RevokeAllUserSessions") || len(p.audited) != 1 || p.audited[0].EntityID != p.person.ID || p.audited[0].UserID != by.UserID {
				t.Errorf("ran %v, recorded %+v", p.ran, p.audited)
			}
			if got.Texted != (c.text != "") || got.Texted != (len(p.texted) == 1) {
				t.Fatalf("texted: %t, %v", got.Texted, p.texted)
			}
			if want := c.text + got.Value + ". You'll choose a new one when you sign in."; got.Texted &&
				(p.texted[0].Body != want || p.texted[0].Purpose != notify.Credential || p.texted[0].Phone != number) {
				t.Errorf("texted %+v, want %q", p.texted[0], want)
			}
		})
	}

	p := someone(domain.RoleAdmin)
	if _, err := p.access().GiveTemporary(t.Context(), p.actor(), p.person.ID); err == nil || len(p.ran) != 0 {
		t.Errorf("to oneself: %v, after %v", err, p.ran)
	}
}

// TestDrawn is that what is drawn has no favourites and no look-alikes.
func TestDrawn(t *testing.T) {
	seen := map[rune]int{}
	for range 2000 {
		p := TemporaryPassword()
		if err := domain.CheckPassword(p); err != nil || len(p) != 10 {
			t.Fatalf("%q: %v", p, err)
		}
		for _, r := range p {
			seen[r]++
		}
		if pin := TemporaryPIN(); domain.CheckPIN(pin) != nil || len(pin) != 6 {
			t.Fatalf("PIN %q", pin)
		}
	}
	// 20,000 characters of 55 are some 364 of each: one drawn half or twice as
	// often would be no accident.
	for _, r := range readable {
		if n := seen[r]; n < 200 || n > 600 {
			t.Errorf("%q was drawn %d times", r, n)
		}
		delete(seen, r)
	}
	if len(seen) != 0 {
		t.Errorf("drawn from outside the alphabet: %v", seen)
	}
	for _, r := range "0O1lIio" {
		if slices.Contains([]rune(readable), r) {
			t.Errorf("%q is misread for another", r)
		}
	}
	if one, another := newToken(), newToken(); one == another {
		t.Error("the same token twice")
	}
}
