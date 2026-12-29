package service

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/platform/database"
)

// AuditLog records who did what (audit/app.Log).
type AuditLog interface {
	Write(ctx context.Context, conn database.Conn, e audit.Entry)
	DeleteTenant(ctx context.Context, conn database.Conn, tenantID uuid.UUID) error
}

// audit records an action within the caller's transaction (q's). A failure
// is logged rather than returned: losing an audit row must not undo the
// action.
func (c *core) audit(ctx context.Context, q *db.Queries, a Actor, action audit.Action, entityType string, entityID uuid.UUID, oldValue, newValue any) {
	c.auditLog.Write(ctx, q.Conn(), audit.Entry{
		Action: action, EntityType: entityType, EntityID: entityID, OldValue: oldValue, NewValue: newValue,
	}.By(a))
}
