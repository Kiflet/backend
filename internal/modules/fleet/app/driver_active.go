package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// SetActive deactivates a driver, or lets them back in. One who is deactivated
// is signed out everywhere at once, and the office is no longer reminded of
// their licence.
func (d *Drivers) SetActive(ctx context.Context, by identity.Actor, id uuid.UUID, active bool) error {
	if !by.CanManageFleet() {
		return identity.ErrNotAllowed
	}
	return d.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		who, err := d.hold(ctx, tx, by.TenantID, id)
		if err != nil {
			return err
		}
		if who.Active == active {
			return nil
		}
		if active {
			err = d.mayReturn(ctx, tx, who)
		} else {
			err = d.mayLeave(ctx, tx, who)
		}
		if err != nil {
			return err
		}
		if err := d.accounts.SetActive(ctx, tx, by.TenantID, id, active); err != nil {
			return err
		}
		did := audit.Action("user_reactivated")
		if !active {
			did = "user_deactivated"
			if err := d.licenceSettled(ctx, tx, by.TenantID, id); err != nil {
				return err
			}
		}
		d.audit.Write(ctx, tx, audit.Entry{
			Action: did, EntityType: audit.OnPerson, EntityID: id, NewValue: map[string]string{"name": who.Name},
		}.By(by))
		return nil
	})
}

// mayLeave refuses to deactivate a driver who has loads.
func (d *Drivers) mayLeave(ctx context.Context, tx *database.Tx, who identity.Account) error {
	n, err := d.work.CountDriverLoads(ctx, tx, who.TenantID, who.ID)
	if err != nil {
		return fmt.Errorf("count a driver's loads: %w", err)
	}
	if n > 0 {
		return apperror.Conflict(fmt.Sprintf("%s has %d active shipments. Reassign them first.", who.Name, n))
	}
	return nil
}

// mayReturn refuses to let a driver back in whose details were removed, or for
// whom the plan has no place.
func (d *Drivers) mayReturn(ctx context.Context, tx *database.Tx, who identity.Account) error {
	if who.DetailsRemovedAt != nil {
		return identity.ErrAnonymised
	}
	return d.places.RequirePlace(ctx, tx, who.TenantID)
}

// ResetPIN gives a driver a PIN to sign in with once.
func (d *Drivers) ResetPIN(ctx context.Context, by identity.Actor, id uuid.UUID) (identity.Added, error) {
	who, err := d.Driver(ctx, by.TenantID, id)
	if err != nil {
		return identity.Added{}, err
	}
	given, err := d.access.GiveTemporary(ctx, by, id)
	if err != nil {
		return identity.Added{}, err
	}
	return identity.Added{Account: who, Temporary: given}, nil
}

// RemoveDetails removes what identifies a driver who left.
func (d *Drivers) RemoveDetails(ctx context.Context, by identity.Actor, id uuid.UUID) error {
	if _, err := d.Driver(ctx, by.TenantID, id); err != nil {
		return err
	}
	return d.details.AnonymisePerson(ctx, by, id)
}
