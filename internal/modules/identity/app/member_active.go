package app

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// SetActive deactivates someone's account, or makes it work again. Someone
// deactivated is signed out everywhere at once.
func (t *Team) SetActive(ctx context.Context, by identity.Actor, id uuid.UUID, active bool) error {
	if id == by.UserID {
		return apperror.Invalid("", "You can't deactivate your own account.")
	}
	if !by.CanManageCompany() {
		return identity.ErrNotAllowed
	}
	return t.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		who, err := t.accounts.Hold(ctx, tx, by.TenantID, id)
		if err != nil {
			return err
		}
		if who.IsDriver() {
			return identity.ErrNoUser
		}
		if who.Active == active {
			return nil
		}
		if err := t.maySetActive(ctx, tx, who, active); err != nil {
			return err
		}
		if err := t.accounts.SetActive(ctx, tx, by.TenantID, id, active); err != nil {
			return err
		}
		did := audit.Action("user_deactivated")
		if active {
			did = "user_reactivated"
		}
		t.audit.Write(ctx, tx, audit.Entry{
			Action: did, EntityType: audit.OnPerson, EntityID: id, NewValue: map[string]string{"name": who.Name},
		}.By(by))
		return nil
	})
}

// maySetActive refuses to let someone back in whose details were removed or
// whose company hasn't paid, and to deactivate the last admin.
func (t *Team) maySetActive(ctx context.Context, tx *database.Tx, who identity.Account, active bool) error {
	switch {
	case active && who.DetailsRemovedAt != nil:
		return identity.ErrAnonymised
	case active:
		return t.standing.RequireWritable(ctx, tx, who.TenantID)
	case who.Role == domain.RoleAdmin:
		return keepAnAdmin(ctx, tx, who.TenantID, who.ID)
	default:
		return nil
	}
}
