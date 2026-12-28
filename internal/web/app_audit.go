package web

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

type auditRow struct {
	At      time.Time
	Who     string
	Action  string
	Entity  string
	Link    string
	Changes []auditChange
	IP      string
}

func (s *Server) userNames(ctx context.Context, tenantID pgtype.UUID) map[pgtype.UUID]string {
	out := s.driverNames(ctx, tenantID)
	if staff, err := s.svc.Users.Staff(ctx, tenantID); err == nil {
		for _, u := range staff {
			out[u.ID] = u.FullName
		}
	}
	return out
}

func (s *Server) auditLog(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	page = max(page, 1)
	const per = 50
	logs, err := s.svc.Audit.List(r.Context(), p.TenantID, page, per+1)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	more := len(logs) > per
	if more {
		logs = logs[:per]
	}
	names := s.userNames(r.Context(), p.TenantID)
	drivers := s.driverNames(r.Context(), p.TenantID)
	rows := make([]auditRow, 0, len(logs))
	for _, l := range logs {
		row := auditRow{At: l.At, Who: names[l.UserID], Action: auditLabel(l.Action), Entity: l.EntityType, IP: l.IP}
		if row.Who == "" {
			row.Who = "System"
		}
		if l.EntityID.Valid {
			switch l.EntityType {
			case "user":
				if n, ok := names[l.EntityID]; ok {
					row.Entity = n
				}
				if _, isDriver := drivers[l.EntityID]; isDriver {
					row.Link = "/app/drivers/" + l.EntityID.String()
				}
			case "vehicle":
				row.Link = "/app/vehicles/" + l.EntityID.String()
				row.Entity = "vehicle"
			case "shipment":
				row.Link = "/app/shipments/" + l.EntityID.String()
			}
		}
		row.Changes = auditDiff(l.OldValue, l.NewValue)
		rows = append(rows, row)
	}
	v := s.view(w, r, "Audit log", "settings", map[string]any{"Rows": rows, "Page": page, "More": more})
	s.render(w, r, http.StatusOK, "app/audit", v)
}
