package web

import (
	"context"
	"encoding/base64"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
)

// The operations of a person's own account, of the questions a company
// asks Kiflet, and of its audit log, for Kiflet/web (docs/migration.md,
// phase 4, wave 3).

func (s *Server) mountAccountAPI(r chi.Router, signIn func(http.Handler) http.Handler) {
	r.Group(func(r chi.Router) {
		r.Use(appOnly, s.requireSession)
		// What someone with a password they were given may do is choose
		// their own.
		r.With(signIn).Post("/me/password", s.apiChangePassword)

		r.Group(func(r chi.Router) {
			r.Use(s.requireOwnPassword)
			r.Patch("/me", s.apiUpdateMe)
			r.Post("/me/verify-email", s.apiResendVerification)
			r.Get("/me/sessions", s.apiSessions)
			r.Post("/me/sessions/{id}/revoke", s.apiRevokeSession)
			r.Post("/me/sessions/revoke-others", s.apiRevokeOtherSessions)

			// Kiflet's operator answers any company's question; the rest is
			// for the company's own people.
			r.Get("/tickets/{id}", s.apiTicket)
			r.Post("/tickets/{id}/reply", asStaff(s.idempotent(s.apiTicketReply)))
			r.Post("/tickets/{id}/close", s.apiTicketClose)

			r.Group(func(r chi.Router) {
				r.Use(s.requireCompany)
				r.Get("/me/alert-emails", s.apiAlertEmails)
				r.Put("/me/alert-emails", s.apiSetAlertEmails)
				r.Get("/support", s.apiSupport)
				r.Get("/tickets", s.apiTickets)
				r.Post("/tickets", asStaff(s.idempotent(s.apiOpenTicket)))
				r.Get("/audit", s.apiAudit)
			})
		})
	})
}

// asStaff lets a signed-in person's request use the API's conventions
// (idempotent), which go by who is acting.
func asStaff(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		next(w, r.WithContext(context.WithValue(r.Context(), apiActorKey{}, actor(r))))
	}
}

func (s *Server) apiUpdateMe(w http.ResponseWriter, r *http.Request) {
	var in api.MyDetails
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	p := principal(r)
	u, err := s.svc.Users.UpdateStaff(r.Context(), p, p.UserID, func(person *service.PersonInput) {
		for to, v := range map[*string]*string{&person.FullName: in.FullName, &person.Phone: in.Phone, &person.Email: in.Email} {
			if v != nil {
				*to = *v
			}
		}
	}, clientInfo(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	now := *p
	now.Name, now.Phone, now.Email, now.EmailVerified = u.FullName, deref(u.Phone), deref(u.Email), u.EmailVerifiedAt.Valid
	s.apiMe(w, withPrincipal(r, &now))
}

func (s *Server) apiChangePassword(w http.ResponseWriter, r *http.Request) {
	var in api.PasswordChange
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	s.done(w, r, s.svc.Auth.ChangePassword(r.Context(), principal(r), deref(in.CurrentPassword), in.NewPassword, clientInfo(r)))
}

// done answers an action that returns nothing.
func (s *Server) done(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) apiResendVerification(w http.ResponseWriter, r *http.Request) {
	s.done(w, r, s.svc.Auth.ResendVerification(r.Context(), principal(r)))
}

func (s *Server) apiAlertEmails(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	u, err := s.svc.Users.Get(r.Context(), p.TenantID, p.UserID)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	s.writeAlertEmails(w, u.AlertEmails)
}

func (s *Server) writeAlertEmails(w http.ResponseWriter, chosen []string) {
	out := api.AlertEmails{Alerts: make([]api.AlertEmail, len(service.AlertTypes))}
	for i, t := range service.AlertTypes {
		out.Alerts[i] = api.AlertEmail{Code: t, Label: service.AlertLabel(t), Emailed: slices.Contains(chosen, t)}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) apiSetAlertEmails(w http.ResponseWriter, r *http.Request) {
	var in api.AlertEmailChoice
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	if err := s.svc.Alerts.SetAlertEmails(r.Context(), principal(r), in.Codes); err != nil {
		s.apiError(w, r, err)
		return
	}
	s.writeAlertEmails(w, in.Codes)
}

func (s *Server) apiSessions(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	list, err := s.svc.Auth.Sessions(r.Context(), p)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.Sessions{Sessions: make([]api.BrowserSession, len(list))}
	for i, l := range list {
		out.Sessions[i] = api.BrowserSession{
			Id: l.ID.Bytes, Current: l.ID == p.SessionID, Device: device(l.UserAgent), Ip: l.IP,
			StartedAt: l.CreatedAt.UTC(), LastActiveAt: utcSet(l.LastSeen),
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) apiRevokeSession(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	p := principal(r)
	if id == p.SessionID {
		s.apiSignOut(w, r)
		return
	}
	s.done(w, r, s.svc.Auth.RevokeSession(r.Context(), p, id))
}

func (s *Server) apiRevokeOtherSessions(w http.ResponseWriter, r *http.Request) {
	s.done(w, r, s.svc.Auth.RevokeOtherSessions(r.Context(), principal(r)))
}

// apiNotFound answers for a path whose ID isn't one.
func (s *Server) apiNotFound(w http.ResponseWriter, r *http.Request) {
	writeJSONError(w, r, http.StatusNotFound, "not_found", "Not found.")
}

// ---------------------------------------------------------------------------
// Questions to Kiflet
// ---------------------------------------------------------------------------

func ticketStatus(status string) api.CodeLabel {
	return api.CodeLabel{Code: status, Label: text.Label(text.English, text.Office, text.KindTicket, status)}
}

func ticketSummary(t db.ListCompanyTicketsRow) api.TicketSummary {
	return api.TicketSummary{
		Id: t.ID.Bytes, Number: t.Number, Subject: t.Subject, Status: ticketStatus(t.Status), OpenedBy: t.OpenedByName,
		Messages: int(t.Messages), CreatedAt: t.CreatedAt.Time.UTC(), UpdatedAt: t.UpdatedAt.Time.UTC(),
	}
}

// apiSupport says how to reach Kiflet, and what the help pages name.
func (s *Server) apiSupport(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, api.Support{
		Phone: s.cfg.SupportPhone, Telegram: s.cfg.SupportTelegram, Email: s.cfg.SupportEmail, Hours: s.cfg.SupportHours,
		DriverAppUrl: s.cfg.PublicURL + "/driver", SmsNumber: s.cfg.SMSNumber,
	})
}

func (s *Server) apiTickets(w http.ResponseWriter, r *http.Request) {
	list, err := s.svc.Support.List(r.Context(), principal(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.Tickets{Tickets: make([]api.TicketSummary, len(list))}
	for i, t := range list {
		out.Tickets[i] = ticketSummary(t)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) writeTicket(w http.ResponseWriter, r *http.Request, status int, id pgtype.UUID) {
	t, err := s.svc.Support.Get(r.Context(), principal(r), id)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.Ticket{
		Id: t.ID.Bytes, Number: t.Number, Subject: t.Subject, Status: ticketStatus(t.Status), Company: t.Company,
		OpenedBy: t.OpenedBy, CreatedAt: t.CreatedAt.Time.UTC(), Messages: make([]api.TicketMessage, len(t.Messages)),
		Actions: []string{"reply"},
	}
	if t.Status != service.TicketClosed {
		out.Actions = append(out.Actions, "close")
	}
	for i, m := range t.Messages {
		out.Messages[i] = api.TicketMessage{Author: m.AuthorName, FromKiflet: m.FromPlatform, Body: m.Body, At: m.CreatedAt.Time.UTC()}
	}
	writeJSON(w, status, out)
}

func (s *Server) apiOpenTicket(w http.ResponseWriter, r *http.Request) {
	var in api.NewTicket
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	id, err := s.svc.Support.Open(r.Context(), principal(r), in.Subject, in.Body)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	s.writeTicket(w, r, http.StatusCreated, id)
}

func (s *Server) apiTicket(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	s.writeTicket(w, r, http.StatusOK, id)
}

func (s *Server) apiTicketReply(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	var in api.TicketReply
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	if err := s.svc.Support.Reply(r.Context(), principal(r), id, in.Body); err != nil {
		s.apiError(w, r, err)
		return
	}
	s.writeTicket(w, r, http.StatusOK, id)
}

func (s *Server) apiTicketClose(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	if err := s.svc.Support.Close(r.Context(), principal(r), id); err != nil {
		s.apiError(w, r, err)
		return
	}
	s.writeTicket(w, r, http.StatusOK, id)
}

// ---------------------------------------------------------------------------
// The audit log
// ---------------------------------------------------------------------------

// auditPage is how many actions one answer has.
const auditPage = 50

func (s *Server) apiAudit(w http.ResponseWriter, r *http.Request) {
	after, ok := parseAuditCursor(r.URL.Query().Get("after"))
	if !ok {
		s.apiError(w, r, &service.Error{Kind: service.KindInvalid, Field: "after", Message: "That isn't a place in the audit log. Leave it out to start from the newest."})
		return
	}
	logs, people, err := s.svc.Audit.Feed(r.Context(), principal(r), after, auditPage+1)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	var out api.AuditPage
	if len(logs) > auditPage {
		logs = logs[:auditPage]
		last := logs[auditPage-1]
		next := auditCursor(audit.Place{At: last.At, ID: last.ID})
		out.Next = &next
	}
	out.Entries = make([]api.AuditEntry, len(logs))
	for i, l := range logs {
		e := auditEntry(l)
		if who, ok := people[l.UserID]; ok {
			e.Who = &who.Name
		}
		if l.EntityID.Valid {
			e.Subject = &api.AuditSubject{Type: l.EntityType, Id: l.EntityID.Bytes}
			if l.EntityType == "user" {
				e.Subject.Type = "staff"
				if who, ok := people[l.EntityID]; ok {
					e.Subject.Name = &who.Name
					if who.Role == model.RoleDriver {
						e.Subject.Type = "driver"
					}
				}
			}
		}
		out.Entries[i] = e
	}
	writeJSON(w, http.StatusOK, out)
}

// auditEntry is an action recorded, but for the names of who did it and what
// it was done to.
func auditEntry(l audit.Record) api.AuditEntry {
	e := api.AuditEntry{
		Id: l.ID.Bytes, At: l.At.UTC(), Action: api.CodeLabel{Code: l.Action, Label: auditLabel(l.Action)}, Ip: l.IP,
		Changes: []api.AuditChange{},
	}
	for _, c := range auditDiff(l.OldValue, l.NewValue) {
		change := api.AuditChange{Field: c.Field, To: c.To}
		if c.From != "" {
			change.From = &c.From
		}
		e.Changes = append(e.Changes, change)
	}
	return e
}

// auditCursor is a place in the log as the API sends it: opaque to the
// caller, who sends it back for the next page.
func auditCursor(p audit.Place) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(p.At.UnixMicro(), 10) + "." + p.ID.String()))
}

// parseAuditCursor reads one; the empty string is the newest.
func parseAuditCursor(c string) (audit.Place, bool) {
	if c == "" {
		return audit.Place{}, true
	}
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return audit.Place{}, false
	}
	at, id, _ := strings.Cut(string(raw), ".")
	micros, err := strconv.ParseInt(at, 10, 64)
	if err != nil {
		return audit.Place{}, false
	}
	u, err := uuid.Parse(id)
	if err != nil {
		return audit.Place{}, false
	}
	return audit.Place{At: time.UnixMicro(micros), ID: pgtype.UUID{Bytes: u, Valid: true}}, true
}
