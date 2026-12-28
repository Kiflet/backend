// Package app is the audit module's implementation of audit.Log.
package app

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/audit/store"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
)

// Service is audit.Log on Postgres.
type Service struct {
	q   *store.Queries
	log *slog.Logger
}

var _ audit.Log = (*Service)(nil)

// New is the audit module, reading through conn (the pool).
func New(conn database.Conn, log *slog.Logger) *Service {
	return &Service{q: store.New(conn), log: log}
}

func (s *Service) Write(ctx context.Context, conn database.Conn, e audit.Entry) {
	err := store.New(conn).CreateAuditLog(ctx, store.CreateAuditLogParams{
		TenantID: database.OrNull(e.TenantID), UserID: database.OrNull(e.UserID), Action: e.Action,
		EntityType: e.EntityType, EntityID: database.OrNull(e.EntityID),
		OldValue: marshal(e.OldValue), NewValue: marshal(e.NewValue),
		IpAddress: text(e.IP), UserAgent: text(e.UserAgent),
	})
	if err != nil {
		s.log.ErrorContext(ctx, "write audit log", logger.Err(err), slog.String("action", e.Action))
	}
}

func (s *Service) After(ctx context.Context, tenantID uuid.UUID, p audit.Place, limit int) ([]audit.Record, error) {
	rows, err := s.q.ListAuditLogsAfter(ctx, store.ListAuditLogsAfterParams{
		TenantID: database.OrNull(tenantID), At: database.OrNull(p.At), ID: database.OrNull(p.ID), MaxRows: int32(limit), // a page's size
	})
	return records(rows), err
}

func (s *Service) Search(ctx context.Context, f audit.Filter, page, perPage int) ([]audit.Record, error) {
	limit, offset := database.Page(page, perPage)
	arg := store.SearchAuditLogsParams{TenantID: database.OrNull(f.TenantID), Action: text(f.Action), Ip: text(f.IP), MaxRows: limit, Skip: offset}
	if !f.Since.IsZero() {
		arg.Since = new(f.Since)
	}
	if !f.Until.IsZero() {
		arg.Until = new(f.Until)
	}
	if !f.After.At.IsZero() {
		arg.AfterAt, arg.AfterID = new(f.After.At), database.OrNull(f.After.ID)
	}
	rows, err := s.q.SearchAuditLogs(ctx, arg)
	return records(rows), err
}

func (s *Service) DeleteTenant(ctx context.Context, conn database.Conn, tenantID uuid.UUID) error {
	return store.New(conn).DeleteTenantAuditLogs(ctx, database.OrNull(tenantID))
}

func records(rows []store.AuditLog) []audit.Record {
	out := make([]audit.Record, len(rows))
	for i, r := range rows {
		out[i] = audit.Record{
			ID: r.ID, TenantID: database.OrZero(r.TenantID), UserID: database.OrZero(r.UserID), Action: r.Action,
			EntityType: r.EntityType, EntityID: database.OrZero(r.EntityID), OldValue: r.OldValue, NewValue: r.NewValue,
			IP: deref(r.IpAddress), UserAgent: deref(r.UserAgent), At: r.CreatedAt,
		}
	}
	return out
}

// marshal is v as JSON, or nothing for nil or what can't be marshalled.
func marshal(v any) []byte {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

func text(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
