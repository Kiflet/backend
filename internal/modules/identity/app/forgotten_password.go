package app

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/phone"
)

// ForgotPassword sends whoever signs in with an email address or a phone number
// a way to choose a new password: a link by email, or a code by SMS. The answer
// is the same whether or not anyone does.
func (a *Access) ForgotPassword(
	ctx context.Context, identifier string, from identity.ClientInfo,
) (identity.ResetSent, error) {
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return identity.ResetSent{}, apperror.Invalid("identifier",
			"Enter the email address or phone number you sign in with.")
	}
	if strings.Contains(identifier, "@") {
		email := strings.ToLower(identifier)
		if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email {
			return identity.ResetSent{}, apperror.Invalid("identifier", "Enter the email address you sign in with.")
		}
		return identity.ResetSent{By: identity.ResetByEmail, To: email}, a.emailReset(ctx, email, from)
	}
	number, err := phone.Normalize(identifier)
	if err != nil {
		return identity.ResetSent{}, apperror.Invalid("identifier", err.Error())
	}
	return identity.ResetSent{By: identity.ResetBySMS, To: number}, a.textReset(ctx, number)
}

// emailReset sends the link. For the same reason that nobody is told who has
// an account, requests past the hourly limit are dropped in silence: the links
// already sent still work.
func (a *Access) emailReset(ctx context.Context, email string, from identity.ClientInfo) error {
	u, err := personByEmail(ctx, a.db, email)
	if errors.Is(err, identity.ErrNoUser) {
		return nil
	}
	if err != nil {
		return err
	}
	// Only a confirmed address gets a link: another may be a mistyped one, of
	// somebody else. Such a person resets by phone, or asks an administrator.
	if u.Role == domain.RoleDriver || !u.IsActive || u.Email == nil || u.EmailVerifiedAt == nil {
		return nil
	}
	if tooMany, err := a.sentTooMany(ctx, u, linkNewPassword); err != nil || tooMany {
		return err
	}
	return a.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		link, err := a.newLink(ctx, tx, accountOf(u), linkNewPassword)
		if err != nil {
			return err
		}
		a.emails.Queue(ctx, tx, notify.Email{
			TenantID: u.TenantID, To: *u.Email, Name: u.FullName, Purpose: notify.EmailPasswordReset,
			Subject: "Reset your " + a.names.App + " password",
			Paragraphs: []string{
				"Someone asked to reset the password for your " + a.names.App +
					" account. To choose a new one, open this link within the hour:",
				link,
				"If it wasn't you, ignore this email: your password stays as it is.",
			},
		})
		a.record(ctx, tx, self(u, from), "password_reset_requested", nil)
		return nil
	})
}

// textReset sends the code: someone without a confirmed email address has no
// other way to choose a new password by themselves.
func (a *Access) textReset(ctx context.Context, number string) error {
	code := identity.NewCode{Phone: number, Purpose: identity.CodePasswordReset}
	u, err := personByPhone(ctx, a.db, number)
	if err != nil && !errors.Is(err, identity.ErrNoUser) {
		return err
	}
	if err == nil && hasPassword(u) {
		code.TenantID = u.TenantID
		code.Words = func(code string) string {
			return fmt.Sprintf("%s: your password reset code is %s. It expires in 10 minutes. Never share it.",
				a.names.App, code)
		}
	}
	return a.codes.Send(ctx, code)
}

// hasPassword says whether someone signs in to the dashboard with one.
func hasPassword(u store.User) bool {
	return u.Role != domain.RoleDriver && u.IsActive && u.PasswordHash != nil
}

// ResetFor is whose password a link changes, so that the form can greet them.
// It doesn't use the link up: mail scanners open links too.
func (a *Access) ResetFor(ctx context.Context, token string) (identity.ResetFor, error) {
	l, err := findLink(ctx, a.db, token, linkNewPassword)
	if err != nil {
		return identity.ResetFor{}, err
	}
	return identity.ResetFor{Name: l.FullName, Email: l.Email}, nil
}

// ResetByLink gives someone the password they chose, with a link from an email.
// They are signed in here, and out everywhere else: the old password may be
// what somebody else used.
func (a *Access) ResetByLink(
	ctx context.Context, token, chosen string, from identity.ClientInfo,
) (*identity.SignedIn, error) {
	if err := domain.CheckPassword(chosen); err != nil {
		return nil, err
	}
	h, err := hashPassword(chosen)
	if err != nil {
		return nil, err
	}
	return a.newPassword(ctx, from, nil, func(ctx context.Context, tx *database.Tx) (store.User, error) {
		l, err := findLink(ctx, tx, token, linkNewPassword)
		if err != nil {
			return store.User{}, err
		}
		u, err := personByID(ctx, tx, l.TenantID, l.UserID)
		if err != nil {
			return u, err
		}
		if err := a.open(ctx, tx, u); err != nil {
			return u, err
		}
		q := store.New(tx)
		// Following the link proves the address too.
		err = q.ResetUserPassword(ctx, store.ResetUserPasswordParams{ID: u.ID, TenantID: u.TenantID, PasswordHash: &h})
		if err != nil {
			return u, fmt.Errorf("keep a password: %w", err)
		}
		// The others sent to them stop working.
		err = q.ExpireEmailTokens(ctx, store.ExpireEmailTokensParams{
			TenantID: u.TenantID, UserID: u.ID, Purpose: linkNewPassword.purpose,
		})
		if err != nil {
			return u, fmt.Errorf("use up a link: %w", err)
		}
		return u, nil
	})
}

// ResetByCode is ResetByLink with a code from a text.
func (a *Access) ResetByCode(
	ctx context.Context, number, code, chosen string, from identity.ClientInfo,
) (*identity.SignedIn, error) {
	number, err := phone.Normalize(number)
	if err != nil {
		return nil, apperror.Invalid("phone", err.Error())
	}
	if err := domain.CheckPassword(chosen); err != nil {
		return nil, err
	}
	id, err := a.codes.Verify(ctx, number, identity.CodePasswordReset, strings.TrimSpace(code))
	if err != nil {
		return nil, err
	}
	h, err := hashPassword(chosen)
	if err != nil {
		return nil, err
	}
	bySMS := map[string]any{"by": "sms"}
	return a.newPassword(ctx, from, bySMS, func(ctx context.Context, tx *database.Tx) (store.User, error) {
		if err := a.codes.Consume(ctx, tx, id); err != nil {
			return store.User{}, err
		}
		u, err := personByPhone(ctx, tx, number)
		if errors.Is(err, identity.ErrNoUser) || err == nil && !hasPassword(u) {
			return u, identity.ErrCodeInvalid
		}
		if err != nil {
			return u, err
		}
		if err := a.open(ctx, tx, u); err != nil {
			return u, err
		}
		return u, setPassword(ctx, tx, u.ID, h, false)
	})
}

// newPassword has set give someone a password, and signs them in here and out
// everywhere else, in one transaction. how is kept with it in the audit log.
func (a *Access) newPassword(
	ctx context.Context, from identity.ClientInfo, how any,
	set func(ctx context.Context, tx *database.Tx) (store.User, error),
) (*identity.SignedIn, error) {
	var in *identity.SignedIn
	err := a.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		u, err := set(ctx, tx)
		if err != nil {
			return err
		}
		if err := a.sessions.EndAll(ctx, tx, u.ID); err != nil {
			return err
		}
		a.record(ctx, tx, self(u, from), "password_reset", how)
		in, err = a.sessions.Start(ctx, tx, officeSession(u, from))
		return err
	})
	if err != nil {
		return nil, err
	}
	return in, nil
}
