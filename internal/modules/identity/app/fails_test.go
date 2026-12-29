package app

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/identity/store"
)

// TestWhenAQueryFails runs each use case with each of its queries failing in
// turn: the caller is told of it, and nothing is saved in part.
func TestWhenAQueryFails(t *testing.T) {
	t.Parallel() // passwords take long to hash
	ctx := t.Context()
	in := func(in *identity.SignedIn, err error) error {
		if err == nil && in == nil {
			return errors.New("signed in as nobody")
		}
		return err
	}
	for name, c := range map[string]struct {
		role string
		// purpose is of the code that was sent to them.
		purpose identity.CodePurpose
		call    func(p *played) error
	}{
		"a driver signs in": {domain.RoleDriver, "", func(p *played) error {
			return in(p.access().SignInDriver(ctx, number, pin, browser))
		}},
		"the office signs in": {domain.RoleAdmin, "", func(p *played) error {
			return in(p.access().SignInStaff(ctx, StaffDetails{Identifier: address, Password: password}, browser))
		}},
		"a wrong password": {domain.RoleAdmin, "", func(p *played) error {
			p.person.FailedLoginAttempts = 4
			_, err := p.access().SignInStaff(ctx, StaffDetails{Identifier: number, Password: "wrong"}, browser)
			if errors.Is(err, identity.ErrLocked) {
				return nil
			}
			return err
		}},
		"signing out": {domain.RoleAdmin, "", func(p *played) error {
			return p.access().SignOut(ctx, p.actor(), p.session.SessionID)
		}},
		"another password": {domain.RoleAdmin, "", func(p *played) error {
			return p.access().ChangePassword(ctx, p.actor(), p.session.SessionID, password, "another-horse-2")
		}},
		"another PIN": {domain.RoleDriver, "", func(p *played) error {
			return p.access().ChangePIN(ctx, p.actor(), pin, "7391")
		}},
		"a forgotten PIN": {domain.RoleDriver, "", func(p *played) error { return p.access().ForgotPIN(ctx, number) }},
		"a PIN with a code": {domain.RoleDriver, identity.CodePINReset, func(p *played) error {
			return in(p.access().ResetPIN(ctx, number, "123456", "7391", browser))
		}},
		"a forgotten password, by email": {domain.RoleAdmin, "", func(p *played) error {
			_, err := p.access().ForgotPassword(ctx, address, browser)
			return err
		}},
		"a forgotten password, by text": {domain.RoleAdmin, "", func(p *played) error {
			_, err := p.access().ForgotPassword(ctx, number, browser)
			return err
		}},
		"whose password a link changes": {domain.RoleAdmin, "", func(p *played) error {
			_, err := p.access().ResetFor(ctx, "token")
			return err
		}},
		"a password with a link": {domain.RoleAdmin, "", func(p *played) error {
			return in(p.access().ResetByLink(ctx, "token", "another-horse-2", browser))
		}},
		"a password with a code": {domain.RoleAdmin, identity.CodePasswordReset, func(p *played) error {
			return in(p.access().ResetByCode(ctx, number, "123456", "another-horse-2", browser))
		}},
		"confirming an address": {domain.RoleAdmin, "", func(p *played) error {
			_, err := p.access().ConfirmEmail(ctx, "token", browser)
			return err
		}},
		"another link to confirm it": {domain.RoleAdmin, "", func(p *played) error {
			p.person.EmailVerifiedAt = nil
			return p.access().ResendConfirmation(ctx, p.actor())
		}},
		"a temporary PIN": {domain.RoleDriver, "", func(p *played) error {
			_, err := p.access().GiveTemporary(ctx, admin(p), p.person.ID)
			return err
		}},
		"a temporary password": {domain.RoleDispatcher, "", func(p *played) error {
			_, err := p.access().GiveTemporary(ctx, admin(p), p.person.ID)
			return err
		}},
		"the team": {domain.RoleAdmin, "", func(p *played) error {
			_, err := p.team().List(ctx, p.person.TenantID, "")
			return err
		}},
		"someone on it": {domain.RoleDispatcher, "", func(p *played) error {
			_, err := p.team().Member(ctx, p.person.TenantID, p.person.ID)
			return err
		}},
		"inviting someone": {domain.RoleAdmin, "", func(p *played) error {
			_, err := p.team().Invite(ctx, admin(p), dawit)
			return err
		}},
		"another name, address and role": {domain.RoleAdmin, "", func(p *played) error {
			p.office = []store.User{{ID: uuid.New(), Role: domain.RoleAdmin, IsActive: true}}
			_, err := p.team().Change(ctx, admin(p), MemberChange{ID: p.person.ID, Apply: func(d *domain.Details) { *d = dawit }})
			return err
		}},
		"deactivating someone": {domain.RoleDispatcher, "", func(p *played) error {
			return p.team().SetActive(ctx, admin(p), p.person.ID, false)
		}},
		"letting them back in": {domain.RoleDispatcher, "", func(p *played) error {
			p.person.IsActive = false
			return p.team().SetActive(ctx, admin(p), p.person.ID, true)
		}},
		"another code for a sign-up": {domain.RoleAdmin, "", func(p *played) error {
			p.waiting = gondar
			return p.signUp().Resend(ctx, "token")
		}},
		"the sign-up that waits": {domain.RoleAdmin, "", func(p *played) error {
			p.waiting = gondar
			_, err := p.signUp().Waiting(ctx, "token")
			return err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			good := someone(c.role).sent(c.purpose)
			if err := c.call(good); err != nil {
				t.Fatalf("when nothing fails: %v", err)
			}
			slices.Sort(good.ran)
			for _, query := range slices.Compact(good.ran) {
				p := someone(c.role).sent(c.purpose)
				p.fails = map[string]error{query: errLost}
				if err := c.call(p); !errors.Is(err, errLost) {
					t.Errorf("%s fails: %v", query, err)
				}
				if p.committed {
					t.Errorf("%s fails, and something was saved", query)
				}
			}
		})
	}
}
