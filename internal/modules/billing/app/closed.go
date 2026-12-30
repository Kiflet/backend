package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/billing/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// CancelOpen cancels the invoices that a company about to be deleted hasn't paid, and is
// their numbers. All of its invoices stay, for the accounts.
func (*Operator) CancelOpen(ctx context.Context, conn database.Conn, company uuid.UUID) ([]string, error) {
	numbers, err := store.New(conn).VoidOpenInvoices(ctx, &company)
	if err != nil {
		return nil, fmt.Errorf("cancel a company's open invoices: %w", err)
	}
	return numbers, nil
}
