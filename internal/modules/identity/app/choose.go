package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/hash"
)

// ChangePassword gives someone of the office the password they chose, and signs
// them out everywhere but in the session they did it from. Someone who signed
// in with a temporary one isn't asked for it again.
func (a *Access) ChangePassword(
	ctx context.Context, by identity.Actor, session uuid.UUID, current, chosen string,
) error {
	if by.IsDriver() {
		return identity.ErrNotAllowed
	}
	if err := domain.CheckPassword(chosen); err != nil {
		return err
	}
	u, err := personByID(ctx, a.db, by.TenantID, by.UserID)
	if err != nil {
		return err
	}
	kept := passwordOf(u)
	if !u.PasswordResetRequired && !kept.is(current) {
		return apperror.Invalid("current_password", "Your current password is incorrect.")
	}
	if kept.is(chosen) {
		return apperror.Invalid("new_password", "Choose a password different from the current one.")
	}
	h, err := hashPassword(chosen)
	if err != nil {
		return err
	}
	return a.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		if err := setPassword(ctx, tx, u.ID, h, false); err != nil {
			return err
		}
		if err := endOthers(ctx, tx, u.ID, session); err != nil {
			return err
		}
		a.record(ctx, tx, by, "password_changed", nil)
		return nil
	})
}

// ChangePIN gives a driver the PIN they chose.
func (a *Access) ChangePIN(ctx context.Context, by identity.Actor, current, chosen string) error {
	if !by.IsDriver() {
		return identity.ErrNotAllowed
	}
	if err := domain.CheckPIN(chosen); err != nil {
		return err
	}
	u, err := personByID(ctx, a.db, by.TenantID, by.UserID)
	if err != nil {
		return err
	}
	kept := pinOf(u)
	if !u.PasswordResetRequired && !kept.is(current) {
		return apperror.Invalid("current_pin", "Your current PIN is incorrect.")
	}
	if kept.is(chosen) {
		return apperror.Invalid("new_pin", "Choose a PIN different from the current one.")
	}
	h, err := hashPIN(chosen)
	if err != nil {
		return err
	}
	return a.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		if err := setPIN(ctx, tx, u.ID, h, false); err != nil {
			return err
		}
		a.record(ctx, tx, by, "pin_changed", nil)
		return nil
	})
}

func hashPassword(password string) (string, error) {
	h, err := hash.Password(password)
	if err != nil {
		return "", fmt.Errorf("hash a password: %w", err)
	}
	return h, nil
}

func hashPIN(pin string) (string, error) {
	h, err := hash.PIN(pin)
	if err != nil {
		return "", fmt.Errorf("hash a PIN: %w", err)
	}
	return h, nil
}

// setPassword and setPIN keep a hash, which also ends a lock. mustChange asks
// for another at the next sign-in.
func setPassword(ctx context.Context, conn database.Conn, id uuid.UUID, h string, mustChange bool) error {
	err := store.New(conn).UpdatePassword(ctx, store.UpdatePasswordParams{
		ID: id, PasswordHash: &h, PasswordResetRequired: mustChange,
	})
	if err != nil {
		return fmt.Errorf("keep a password: %w", err)
	}
	return nil
}

func setPIN(ctx context.Context, conn database.Conn, id uuid.UUID, h string, mustChange bool) error {
	err := store.New(conn).UpdatePIN(ctx, store.UpdatePINParams{ID: id, PinHash: &h, PasswordResetRequired: mustChange})
	if err != nil {
		return fmt.Errorf("keep a PIN: %w", err)
	}
	return nil
}
