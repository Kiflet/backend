// Package app is the integrations module's use cases, on Postgres: a company's keys
// (Keys), its webhooks (Webhooks), and the messages that these are sent (Messages).
package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/work"
)

// What the audit log says that an action was done to.
const (
	onKey     = "api_key"
	onWebhook = "webhook"
)

// db is the database (database.Pool).
type db interface {
	database.Conn
	InTx(ctx context.Context, fn func(context.Context, *database.Tx) error) error
}

// companies are the companies (tenancy/app.Companies).
type companies interface {
	// Hold keeps a company as it is until the transaction ends.
	Hold(ctx context.Context, tx *database.Tx, id uuid.UUID) (tenancy.Company, error)
}

// auditLog records who did what (audit/app.Log).
type auditLog interface {
	Write(ctx context.Context, conn database.Conn, e audit.Entry)
}

// handoff gets messages to whoever sends them (work.Handoff).
type handoff interface {
	Give(ctx context.Context, k work.Kind, ids []uuid.UUID)
	Wake(ctx context.Context, k work.Kind)
	Run(ctx context.Context, s work.Sender)
}

// found is the error of a query for one row: missing when there is none.
func found(err, missing error, doing string) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return missing
	}
	if err != nil {
		return fmt.Errorf("%s: %w", doing, err)
	}
	return nil
}
