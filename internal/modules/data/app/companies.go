package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/data/domain"
	"github.com/kiflet/backend/internal/modules/data/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// companies are the companies (tenancy/app.Companies).
type companies interface {
	Delete(ctx context.Context, conn database.Conn, id uuid.UUID) error
}

// uploads are the files that drivers' apps sent for deliveries still to come
// (proof/app.Uploads).
type uploads interface {
	TenantKeys(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]string, error)
}

// invoices are what the companies owe (billing/app.Operator).
type invoices interface {
	CancelOpen(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]string, error)
}

// Companies are the companies, for whoever runs Kiflet to delete (AC-049.3).
type Companies struct{ CompaniesDeps }

// CompaniesDeps are what Companies need.
type CompaniesDeps struct {
	DB         db
	Companies  companies
	Loads      loads
	Deliveries deliveries
	Uploads    uploads
	Invoices   invoices
	Audit      auditLog
	Files      files
	Log        *slog.Logger
}

// NewCompanies makes Companies.
func NewCompanies(d CompaniesDeps) *Companies { return &Companies{d} }

// Delete removes a company and everything it holds: people, vehicles, loads, deliveries and
// their files. Its invoices stay for the accounts, the open ones cancelled, and the audit log
// keeps the deletion. The operator types the company's name to confirm it.
func (c *Companies) Delete(ctx context.Context, by identity.Actor, id uuid.UUID, typed string) error {
	if !by.IsPlatformAdmin() {
		return identity.ErrNotAllowed
	}
	if id == by.TenantID {
		return apperror.Invalid("", "You can't delete the platform's own account.")
	}
	return forgetting(ctx, c.DB, func(ctx context.Context, tx *database.Tx) error {
		held, err := store.New(tx).HoldCompany(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return tenancy.ErrNoCompany
		}
		if err != nil {
			return fmt.Errorf("find a company to delete: %w", err)
		}
		if err := domain.Confirm(held.Name, typed); err != nil {
			return err
		}
		gone, err := c.files(ctx, tx, id)
		if err != nil {
			return err
		}
		cancelled, err := c.Invoices.CancelOpen(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := c.Audit.DeleteTenant(ctx, tx, id); err != nil {
			return err
		}
		if err := c.Companies.Delete(ctx, tx, id); err != nil {
			return err
		}
		c.Audit.Write(ctx, tx, audit.Entry{
			Action: "tenant_deleted", EntityType: audit.OnCompany, EntityID: id,
			NewValue: map[string]any{
				"name": held.Name, "shipments": held.Shipments, "people": held.People, "vehicles": held.Vehicles,
				"invoices_kept": held.Invoices, "invoices_cancelled": strings.Join(cancelled, ", "),
			},
		}.By(by))
		// A large fleet has thousands of photos, which nobody should wait for.
		tx.AfterCommit(func() { go c.remove(context.WithoutCancel(ctx), id, gone) })
		return nil
	})
}

// files are all that storage has of a company.
func (c *Companies) files(ctx context.Context, tx *database.Tx, id uuid.UUID) ([]string, error) {
	var out []string
	for _, of := range []func(context.Context, database.Conn, uuid.UUID) ([]string, error){
		c.Deliveries.Pictures, c.Loads.Documents, c.Uploads.TenantKeys,
	} {
		keys, err := of(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, keys...)
	}
	return out, nil
}

func (c *Companies) remove(ctx context.Context, id uuid.UUID, keys []string) {
	remove(ctx, c.Files, c.Log, keys)
	c.Log.InfoContext(ctx, "deleted a company's files",
		slog.String("company_id", id.String()), slog.Int("files", len(keys)))
}
