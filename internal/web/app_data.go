package web

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/modules/audit"
)

// ---------------------------------------------------------------------------
// A company's data: its export, and removing a person's details (FR-041)
// ---------------------------------------------------------------------------

// exportData sends everything the company holds as one ZIP: a CSV for each
// kind of record, and its deliveries' signatures and photos (AC-041.5).
func (s *Server) exportData(w http.ResponseWriter, r *http.Request) {
	ex, err := s.svc.Data.Export(r.Context(), principal(r), clientInfo(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.sendExport(w, r, ex)
}

// personAnonymise removes what identifies a person who has left the company.
func (s *Server) personAnonymise(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.notFound(w, r)
		return
	}
	p := principal(r)
	u, err := s.svc.Users.Get(r.Context(), p.TenantID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	was, err := s.svc.Data.AnonymisePerson(r.Context(), p, id, clientInfo(r))
	s.actionResult(w, r, personPath(u), err, was+"'s name, phone, email and sign-in were removed. Their history stays.")
}

// ---------------------------------------------------------------------------
// Platform: deleting a company, the audit log and system health
// ---------------------------------------------------------------------------

func (s *Server) platformTenantDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.notFound(w, r)
		return
	}
	name, err := s.svc.Data.DeleteCompany(r.Context(), principal(r), id, r.PostFormValue("confirm"), clientInfo(r))
	if err != nil {
		s.actionResult(w, r, "/app/platform", err, "")
		return
	}
	// The company's page, where the form was, is gone.
	s.setFlash(w, "success", name+" and everything it held were deleted. Its invoices are kept.")
	http.Redirect(w, r, "/app/platform", http.StatusSeeOther)
}

type platformAuditRow struct {
	auditRow
	Company     string
	CompanyLink string
}

type auditAction struct{ Code, Label string }

// platformAudit lets the platform admin search every company's audit log
// (AC-042.7).
func (s *Server) platformAudit(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	page = max(page, 1)
	const per = 50
	f := audit.Filter{Action: q.Get("action"), IP: strings.TrimSpace(q.Get("ip"))}
	if id, err := parseID(q.Get("company")); err == nil {
		f.TenantID = id
	}
	loc := s.cfg.Timezone
	if t, err := time.ParseInLocation("2006-01-02", q.Get("from"), loc); err == nil {
		f.Since = t
	}
	if t, err := time.ParseInLocation("2006-01-02", q.Get("to"), loc); err == nil {
		f.Until = t.AddDate(0, 0, 1)
	}
	logs, err := s.svc.Audit.Platform(r.Context(), p, f, page, per+1)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	tenants, err := s.svc.Tenants.All(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	companies := map[pgtype.UUID]string{}
	for _, t := range tenants {
		companies[t.ID] = t.Name
	}
	more := len(logs) > per
	if more {
		logs = logs[:per]
	}
	ids := make([]pgtype.UUID, 0, len(logs))
	for _, l := range logs {
		if l.UserID.Valid {
			ids = append(ids, l.UserID)
		}
	}
	people, err := s.svc.Users.Names(r.Context(), p, ids)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rows := make([]platformAuditRow, 0, len(logs))
	for _, l := range logs {
		rows = append(rows, platformAuditEntry(l, companies, people))
	}
	actions := make([]auditAction, 0, len(auditActions))
	for code, label := range auditActions {
		actions = append(actions, auditAction{code, label})
	}
	slices.SortFunc(actions, func(a, b auditAction) int { return strings.Compare(a.Label, b.Label) })
	pageURL := func(n int) string {
		v := url.Values{}
		for k, vals := range q {
			if k != "page" && len(vals) > 0 && vals[0] != "" {
				v.Set(k, vals[0])
			}
		}
		if n > 1 {
			v.Set("page", strconv.Itoa(n))
		}
		if len(v) == 0 {
			return "/app/platform/audit"
		}
		return "/app/platform/audit?" + v.Encode()
	}
	data := map[string]any{"Rows": rows, "Page": page, "More": more, "Tenants": tenants, "Actions": actions}
	if page > 1 {
		data["Prev"] = pageURL(page - 1)
	}
	if more {
		data["Next"] = pageURL(page + 1)
	}
	v := s.view(w, r, "Audit log", "platform-audit", data)
	s.render(w, r, http.StatusOK, "app/platform_audit", v)
}

func platformAuditEntry(l audit.Record, companies, people map[pgtype.UUID]string) platformAuditRow {
	row := platformAuditRow{
		auditRow: auditRow{At: l.At, Who: people[l.UserID], Action: auditActions[l.Action], IP: l.IP},
		Company:  companies[l.TenantID],
	}
	if _, ok := companies[l.TenantID]; ok {
		row.CompanyLink = tenantPath(l.TenantID)
	}
	if row.Who == "" {
		row.Who = "System"
	}
	if row.Action == "" {
		row.Action = strings.ReplaceAll(l.Action, "_", " ")
	}
	if l.EntityType == "tenant" && l.EntityID != l.TenantID {
		// The platform acting on a company: name the company, or the one
		// that was deleted.
		if n, ok := companies[l.EntityID]; ok {
			row.Entity, row.Link = n, tenantPath(l.EntityID)
		} else if n := auditName(l.NewValue); n != "" {
			row.Entity = n
		}
	}
	row.Changes = auditDiff(l.OldValue, l.NewValue)
	return row
}

type provider struct {
	What, Name string
	// Mock is a stand-in in this server; Sandbox a real adapter talking to
	// the provider sandbox.
	Mock, Sandbox bool
}

// platformHealth shows how the system is running (AC-049.6).
func (s *Server) platformHealth(w http.ResponseWriter, r *http.Request) {
	h, err := s.svc.Health.Check(r.Context(), principal(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	sandbox := s.cfg.SandboxURL != ""
	data := map[string]any{
		"Health": h, "Latest": latestMigration(), "Version": s.version, "Uptime": time.Since(s.started),
		"Storage": s.cfg.StorageType,
		"Providers": []provider{
			{"Text messages", s.cfg.SMSProvider, s.mockSMS, !s.mockSMS && sandbox},
			{"Email", s.cfg.MailProvider, s.mockMail, false},
			{"Payments", s.cfg.PaymentProvider, s.mockPay, !s.mockPay && sandbox && s.cfg.PaymentProvider != "none"},
		},
	}
	if s.hub != nil {
		data["Sockets"] = s.hub.ClientCount()
	}
	if s.cfg.StorageType == "local" {
		if free, total, low, ok := s.diskRoom(); ok {
			data["DiskFree"], data["DiskTotal"], data["DiskLow"] = free, total, low
		}
	} else {
		data["Bucket"] = s.cfg.S3Bucket
	}
	v := s.view(w, r, "System health", "platform-health", data)
	s.render(w, r, http.StatusOK, "app/platform_health", v)
}
