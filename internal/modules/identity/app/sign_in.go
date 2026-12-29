package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/phone"
)

// SignInDriver signs a driver into the app with their phone number and PIN
// (FR-002). A driver is signed in on one phone: the others are signed out.
func (a *Access) SignInDriver(
	ctx context.Context, number, pin string, from identity.ClientInfo,
) (*identity.SignedIn, error) {
	number, err := phone.Normalize(number)
	if err != nil {
		return nil, apperror.Invalid("phone", err.Error())
	}
	u, err := personByPhone(ctx, a.db, number)
	if errors.Is(err, identity.ErrNoUser) {
		pinOf(store.User{}).is(pin)
		return nil, identity.ErrWrongDetails
	}
	if err != nil {
		return nil, err
	}
	if u.Role != domain.RoleDriver {
		// Only the account's own password earns the pointer to the dashboard.
		// Anything else is wrong login details, as for a number nobody has:
		// a stranger learns nothing about whose number it is.
		if err := a.prove(ctx, u, passwordOf(u), pin, from); err != nil {
			return nil, err
		}
		return nil, identity.ErrOfficeAccount
	}
	if err := a.prove(ctx, u, pinOf(u), pin, from); err != nil {
		return nil, err
	}
	if err := a.admit(ctx, u, from); err != nil {
		return nil, err
	}
	var in *identity.SignedIn
	err = a.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		var err error
		if in, err = a.sessions.Start(ctx, tx, driverSession(u, from)); err != nil {
			return err
		}
		return endOthers(ctx, tx, u.ID, in.Principal.SessionID)
	})
	if err != nil {
		return nil, err
	}
	return in, nil
}

// StaffDetails are what someone types to sign in to the dashboard.
type StaffDetails struct {
	// Identifier is their email address or phone number.
	Identifier string
	Password   string
	Remember   bool
}

// SignInStaff signs someone of the office in to the dashboard (FR-001).
func (a *Access) SignInStaff(
	ctx context.Context, d StaffDetails, from identity.ClientInfo,
) (*identity.SignedIn, error) {
	identifier := strings.TrimSpace(d.Identifier)
	if identifier == "" || d.Password == "" {
		return nil, apperror.Invalid("identifier", "Enter your email or phone and your password.")
	}
	u, err := a.personCalled(ctx, identifier)
	if errors.Is(err, identity.ErrNoUser) {
		passwordOf(store.User{}).is(d.Password)
		return nil, identity.ErrWrongDetails
	}
	if err != nil {
		return nil, err
	}
	if u.Role == domain.RoleDriver {
		// As for a driver: only their own PIN earns the pointer to the app.
		if err := a.prove(ctx, u, pinOf(u), d.Password, from); err != nil {
			return nil, err
		}
		return nil, identity.ErrWrongApp
	}
	if err := a.prove(ctx, u, passwordOf(u), d.Password, from); err != nil {
		return nil, err
	}
	if err := a.admit(ctx, u, from); err != nil {
		return nil, err
	}
	session := officeSession(u, from)
	session.Remember = d.Remember
	return a.sessions.Start(ctx, a.db, session)
}

// personCalled finds who signs in with an email address or a phone number.
func (a *Access) personCalled(ctx context.Context, identifier string) (store.User, error) {
	if strings.Contains(identifier, "@") {
		return personByEmail(ctx, a.db, identifier)
	}
	number, err := phone.Normalize(identifier)
	if err != nil {
		return store.User{}, apperror.Invalid("identifier", "Enter a valid email address or phone number.")
	}
	return personByPhone(ctx, a.db, number)
}

func driverSession(u store.User, from identity.ClientInfo) identity.NewSession {
	return identity.NewSession{UserID: u.ID, TenantID: u.TenantID, Kind: identity.SessionAPI, From: from}
}

func officeSession(u store.User, from identity.ClientInfo) identity.NewSession {
	return identity.NewSession{UserID: u.ID, TenantID: u.TenantID, Kind: identity.SessionWeb, From: from}
}

// prove checks what someone typed against their PIN or password. A few wrong
// ones in a row lock the account for a while, which starts the count again.
// What it writes stands though the sign-in fails, so it has no transaction.
func (a *Access) prove(
	ctx context.Context, u store.User, c credential, typed string, from identity.ClientInfo,
) error {
	now := a.now()
	if u.LockedUntil != nil && u.LockedUntil.After(now) {
		c.kept = nil
		c.is(typed)
		return identity.ErrLocked
	}
	if c.is(typed) {
		return nil
	}
	q := store.New(a.db)
	after, err := q.IncrementFailedLoginAttempts(ctx, u.ID)
	if err != nil {
		return fmt.Errorf("count a failed sign-in: %w", err)
	}
	if after.FailedLoginAttempts < domain.MaxFailedSignIns {
		a.record(ctx, a.db, self(u, from), "login_failed", nil)
		return identity.ErrWrongDetails
	}
	err = q.LockUserAccount(ctx, store.LockUserAccountParams{ID: u.ID, LockedUntil: new(now.Add(domain.LockedFor))})
	if err != nil {
		return fmt.Errorf("lock an account: %w", err)
	}
	a.record(ctx, a.db, self(u, from), "login_locked", map[string]any{"attempts": after.FailedLoginAttempts})
	return identity.ErrLocked
}

// admit lets in someone who has proved who they are, if their account and
// their company are active.
func (a *Access) admit(ctx context.Context, u store.User, from identity.ClientInfo) error {
	if !u.IsActive {
		return identity.ErrDeactivated
	}
	if err := a.open(ctx, a.db, u); err != nil {
		return err
	}
	if err := store.New(a.db).RecordSuccessfulLogin(ctx, u.ID); err != nil {
		return fmt.Errorf("note a sign-in: %w", err)
	}
	a.record(ctx, a.db, self(u, from), "login", nil)
	return nil
}

// SignOut ends the session of whoever is signed in with it.
func (a *Access) SignOut(ctx context.Context, by identity.Actor, session uuid.UUID) error {
	if err := a.sessions.End(ctx, by.UserID, session); err != nil {
		return err
	}
	a.record(ctx, a.db, by, "logout", nil)
	return nil
}
