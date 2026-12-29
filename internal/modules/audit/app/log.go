// Package app is the audit module's use cases, on Postgres. Log is what the
// rest of the app writes to; Reader is what the office and the operator read.
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/audit/store"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
)

// Log records what is done.
type Log struct{ log *slog.Logger }

// NewLog makes it. What can't be recorded goes to log.
func NewLog(log *slog.Logger) *Log { return &Log{log: log} }

// Write records an action, in the transaction that does it. A failure is
// logged and not returned: losing a row of the log must not undo the action.
func (l *Log) Write(ctx context.Context, conn database.Conn, e audit.Entry) {
	err := store.New(conn).CreateAuditLog(ctx, store.CreateAuditLogParams{
		TenantID:   database.OrNull(e.TenantID),
		UserID:     database.OrNull(e.UserID),
		Action:     string(e.Action),
		EntityType: e.EntityType,
		EntityID:   database.OrNull(e.EntityID),
		OldValue:   l.kept(ctx, e.Action, e.OldValue),
		NewValue:   l.kept(ctx, e.Action, e.NewValue),
		IpAddress:  database.OrNull(e.IP),
		UserAgent:  database.OrNull(e.UserAgent),
	})
	if err != nil {
		l.log.ErrorContext(ctx, "write audit log", logger.Err(err), slog.String("action", string(e.Action)))
	}
}

// kept is a value as the log keeps it: JSON, or nothing for nil. One that has
// no JSON is left out, and the action recorded without it.
func (l *Log) kept(ctx context.Context, a audit.Action, v any) []byte {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		l.log.ErrorContext(ctx, "a value left out of the audit log", logger.Err(err), slog.String("action", string(a)))
		return nil
	}
	return b
}

// DeleteTenant removes a deleted company's rows, in the transaction that
// deletes it, which must allow it (purgeTx in internal/service/data.go).
func (l *Log) DeleteTenant(ctx context.Context, conn database.Conn, tenantID uuid.UUID) error {
	if err := store.New(conn).DeleteTenantAuditLogs(ctx, &tenantID); err != nil {
		return fmt.Errorf("delete a company's audit log: %w", err)
	}
	return nil
}
