package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/versions"
)

// MemberChange is a change to someone in the office.
type MemberChange struct {
	ID uuid.UUID
	// Expected are the versions it may be made to.
	Expected versions.Expected
	// Apply is given their details as they are, held so that nobody else
	// changes them meanwhile, and makes them what they become.
	Apply func(*domain.Details)
}

// Change changes someone's details: an admin anyone's, with their role, and
// everyone their own. A role that the caller may not change stays as it is.
func (t *Team) Change(ctx context.Context, by identity.Actor, c MemberChange) (identity.Account, error) {
	if !by.CanManageCompany() && c.ID != by.UserID {
		return identity.Account{}, identity.ErrNotAllowed
	}
	var is identity.Account
	err := t.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		was, err := t.hold(ctx, tx, by.TenantID, c)
		if err != nil {
			return err
		}
		d := detailsOf(was)
		c.Apply(&d)
		if d.Role == "" || !by.CanManageCompany() {
			d.Role = was.Role
		}
		contact, err := d.CheckStaff(was.Role)
		if err != nil {
			return err
		}
		if is, err = t.accounts.Save(ctx, tx, was, contact); err != nil {
			return err
		}
		if d.Role != was.Role {
			if err := changeRole(ctx, tx, by, was, d.Role); err != nil {
				return err
			}
			is.Role = d.Role
		}
		t.audit.Write(ctx, tx, audit.Entry{
			Action: "staff_updated", EntityType: audit.OnPerson, EntityID: c.ID,
			OldValue: map[string]string{"name": was.Name, "role": was.Role},
			NewValue: map[string]string{"name": is.Name, "role": is.Role},
		}.By(by))
		return nil
	})
	if err != nil {
		return identity.Account{}, err
	}
	return is, nil
}

// hold is someone in the office about to be changed, if they still can be.
func (t *Team) hold(
	ctx context.Context, tx *database.Tx, company uuid.UUID, c MemberChange,
) (identity.Account, error) {
	was, err := t.accounts.Hold(ctx, tx, company, c.ID)
	switch {
	case errors.Is(err, identity.ErrNoUser), err == nil && was.IsDriver():
		return identity.Account{}, identity.ErrNoStaff
	case err != nil:
		return identity.Account{}, err
	case was.DetailsRemovedAt != nil:
		return identity.Account{}, identity.ErrAnonymised
	}
	return was, c.Expected.Check(was.Version)
}

func detailsOf(a identity.Account) domain.Details {
	return domain.Details{
		Name: a.Name, Phone: database.OrZero(a.Phone), Email: database.OrZero(a.Email), Role: a.Role,
	}
}

func changeRole(ctx context.Context, tx *database.Tx, by identity.Actor, of identity.Account, to string) error {
	if of.ID == by.UserID {
		return apperror.Invalid("role", "You can't change your own role.")
	}
	if of.Role == domain.RoleAdmin {
		if err := keepAnAdmin(ctx, tx, of.TenantID, of.ID); err != nil {
			return err
		}
	}
	err := store.New(tx).SetUserRole(ctx, store.SetUserRoleParams{ID: of.ID, TenantID: of.TenantID, Role: to})
	if err != nil {
		return fmt.Errorf("change a person's role: %w", err)
	}
	return nil
}
