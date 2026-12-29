package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/tenancy/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// SetActive suspends or restores a company, for the platform's operator.
// Suspension signs everyone in it out on their next request.
func (c *Companies) SetActive(ctx context.Context, by identity.Actor, id uuid.UUID, active bool) error {
	if !by.IsPlatformAdmin() {
		return identity.ErrNotAllowed
	}
	if id == by.TenantID {
		return apperror.Invalid("", "You can't suspend the platform's own account.")
	}
	done := audit.Entry{Action: "tenant_suspended", EntityType: audit.OnCompany, EntityID: id}
	if active {
		done.Action = "tenant_restored"
	}
	return c.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		if _, err := hold(ctx, tx, id); err != nil {
			return err
		}
		err := store.New(tx).SetTenantActive(ctx, store.SetTenantActiveParams{ID: id, IsActive: active})
		if err != nil {
			return fmt.Errorf("suspend or restore a company: %w", err)
		}
		c.audit.Write(ctx, tx, done.By(by))
		return nil
	})
}
