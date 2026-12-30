package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/tenancy/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// Delete removes a company, and with it every row that refers to it but its invoices. conn's
// transaction must be one that may change the history of its loads.
func (*Companies) Delete(ctx context.Context, conn database.Conn, id uuid.UUID) error {
	if err := store.New(conn).DeleteTenant(ctx, id); err != nil {
		return fmt.Errorf("delete a company: %w", err)
	}
	return nil
}
