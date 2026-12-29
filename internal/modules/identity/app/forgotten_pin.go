package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/phone"
)

// ForgotPIN texts a driver a code to choose a new PIN with. The answer is the
// same whether or not the number is a driver's, even once the hourly limit is
// reached.
func (a *Access) ForgotPIN(ctx context.Context, number string) error {
	number, err := phone.Normalize(number)
	if err != nil {
		return apperror.Invalid("phone", err.Error())
	}
	code := identity.NewCode{Phone: number, Purpose: identity.CodePINReset}
	u, err := personByPhone(ctx, a.db, number)
	if err != nil && !errors.Is(err, identity.ErrNoUser) {
		return err
	}
	if err == nil && u.Role == domain.RoleDriver && u.IsActive {
		code.TenantID = u.TenantID
		code.Words = func(code string) string {
			return fmt.Sprintf("%s: your PIN reset code is %s. It expires in 10 minutes. Never share it.",
				a.names.App, code)
		}
	}
	return a.codes.Send(ctx, code)
}

// ResetPIN gives a driver the PIN they chose, with the code texted to them.
// They are signed in here, and out everywhere else.
func (a *Access) ResetPIN(
	ctx context.Context, number, code, chosen string, from identity.ClientInfo,
) (*identity.SignedIn, error) {
	number, err := phone.Normalize(number)
	if err != nil {
		return nil, apperror.Invalid("phone", err.Error())
	}
	if err := domain.CheckPIN(chosen); err != nil {
		return nil, err
	}
	if err := a.codes.Check(ctx, number, identity.CodePINReset, strings.TrimSpace(code)); err != nil {
		return nil, err
	}
	u, err := personByPhone(ctx, a.db, number)
	if errors.Is(err, identity.ErrNoUser) || err == nil && (u.Role != domain.RoleDriver || !u.IsActive) {
		return nil, identity.ErrCodeInvalid
	}
	if err != nil {
		return nil, err
	}
	h, err := hashPIN(chosen)
	if err != nil {
		return nil, err
	}
	var in *identity.SignedIn
	err = a.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		if err := setPIN(ctx, tx, u.ID, h, false); err != nil {
			return err
		}
		if err := a.sessions.EndAll(ctx, tx, u.ID); err != nil {
			return err
		}
		a.record(ctx, tx, self(u, from), "pin_reset", nil)
		var err error
		in, err = a.sessions.Start(ctx, tx, driverSession(u, from))
		return err
	})
	if err != nil {
		return nil, err
	}
	return in, nil
}
