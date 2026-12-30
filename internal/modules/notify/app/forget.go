package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/notify/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// ForgetLoads deletes the texts about loads whose customers' details are removed.
func (*Texts) ForgetLoads(ctx context.Context, conn database.Conn, loads []uuid.UUID) error {
	if err := store.New(conn).DeleteTextsOfLoads(ctx, loads); err != nil {
		return fmt.Errorf("delete the texts about loads: %w", err)
	}
	return nil
}

// Forget deletes a company's texts with a phone, whose owner's details are removed.
func (*Texts) Forget(ctx context.Context, conn database.Conn, tenantID uuid.UUID, phone string) error {
	err := store.New(conn).DeleteTextsTo(ctx, store.DeleteTextsToParams{TenantID: &tenantID, Phone: phone})
	if err != nil {
		return fmt.Errorf("delete the texts to someone: %w", err)
	}
	return nil
}

// Forget deletes a company's email to an address, whose owner's details are removed.
func (*Emails) Forget(ctx context.Context, conn database.Conn, tenantID uuid.UUID, address string) error {
	err := store.New(conn).DeleteEmailsTo(ctx, store.DeleteEmailsToParams{TenantID: &tenantID, Address: address})
	if err != nil {
		return fmt.Errorf("delete the email to someone: %w", err)
	}
	return nil
}
