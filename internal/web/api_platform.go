package web

import (
	"cmp"
	"io/fs"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
	"github.com/kiflet/backend/migrations"
)

// The operations of the pages of Kiflet's operator (FR-049), for
// Kiflet/web (docs/migration.md, phase 4, wave 8). A question is read,
// answered and closed as the company does it (api_account.go).

func (s *Server) mountPlatformAPI(r chi.Router) {
	r.Route("/platform", func(r chi.Router) {
		r.Use(appOnly, s.requireSession, s.requireOwnPassword, s.requireAPIRole((*service.Principal).IsPlatformAdmin))
		r.Get("/companies", s.apiPlatformCompanies)
		r.Get("/companies/{id}", s.apiPlatformCompany)
		r.Post("/companies/{id}/trial", asStaff(s.replays.Once(s.apiExtendTrial)))
		r.Put("/companies/{id}/offer", s.apiSetOffer)
		r.Delete("/companies/{id}/offer", s.apiWithdrawOffer)
		r.Post("/companies/{id}/suspend", s.apiSetCompanyActive(false))
		r.Post("/companies/{id}/restore", s.apiSetCompanyActive(true))
		r.Post("/companies/{id}/delete", s.apiDeleteCompany)
		r.Get("/billing", s.apiPlatformBilling)
		r.Get("/invoices/{id}", s.apiPlatformInvoice)
		r.Post("/invoices/{id}/paid", asStaff(s.replays.Once(s.apiMarkPaid)))
		r.Post("/invoices/{id}/cancel", s.apiCancelInvoice)
		r.Post("/payments/{id}/refunded", asStaff(s.replays.Once(s.apiMarkRefunded)))
		r.Get("/tickets", s.apiPlatformTickets)
		r.Get("/audit", s.apiPlatformAudit)
		r.Get("/health", s.apiPlatformHealth)
	})
}

// companyRef names a company, or one that was deleted, which has no ID.
func companyRef(id uuid.UUID, name string) api.CompanyRef {
	ref := api.CompanyRef{Name: name}
	if id != uuid.Nil {
		u := uuidOf(id.String())
		ref.Id = &u
	}
	return ref
}

// ---------------------------------------------------------------------------
// Companies
// ---------------------------------------------------------------------------

func companyRow(t db.ListTenantsWithStatsRow, now time.Time) api.CompanyRow {
	out := api.CompanyRow{
		Id: t.ID, Name: t.Name, City: t.RegionCity, Phone: t.ContactPhone, Since: t.CreatedAt.UTC(), Active: t.IsActive,
		Plan: planCode(t.Plan), Standing: *standing(service.CompanyStanding(t, now), false), PeriodEnd: utc(t.PeriodEnd),
		Drivers: api.Allowance{Used: int(t.Drivers), Allowed: int(t.MaxDrivers)}, Staff: int(t.Staff),
		Shipments30Days: int(t.Shipments30d), LastShipmentAt: utcSet(t.LastShipmentAt),
	}
	if t.Plan != model.PlanTrial {
		cycle := officeCode(text.KindCycle, t.BillingCycle)
		out.Cycle = &cycle
	}
	if t.PendingPlan != nil {
		next := planCode(*t.PendingPlan)
		out.NextPlan = &next
	}
	if t.EnterprisePriceSantim != nil {
		out.Offer = &api.CompanyOffer{MonthlySantim: int(*t.EnterprisePriceSantim), Drivers: int(deref(t.EnterpriseMaxDrivers)), Texts: int(deref(t.EnterpriseSmsQuota))}
	}
	return out
}

func (s *Server) apiPlatformCompanies(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	all, err := s.svc.Tenants.All(r.Context(), p)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	all = slices.DeleteFunc(all, func(t db.ListTenantsWithStatsRow) bool { return t.ID == p.TenantID })
	page, perPage := askedPage(r)
	out := api.PlatformCompanies{Page: page, PerPage: perPage, Figures: api.PlatformFigures{Companies: len(all)}}
	for _, t := range all {
		out.Figures.Drivers += int(t.Drivers)
		out.Figures.Shipments30Days += int(t.Shipments30d)
	}
	if q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q"))); q != "" {
		all = slices.DeleteFunc(all, func(t db.ListTenantsWithStatsRow) bool {
			return !slices.ContainsFunc([]string{t.Name, t.RegionCity, deref(t.ContactPhone), deref(t.ContactEmail), deref(t.Tin)}, func(v string) bool {
				return strings.Contains(strings.ToLower(v), q)
			})
		})
	}
	out.Total = len(all)
	shown, now := apihttp.OnPage(all, page, perPage), time.Now()
	out.Companies = make([]api.CompanyRow, len(shown))
	for i, t := range shown {
		out.Companies[i] = companyRow(t, now)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) apiPlatformCompany(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	s.writeCompany(w, r, id, nil)
}

// writeCompany answers with a company as the operator manages it, or with
// what went wrong changing it.
func (s *Server) writeCompany(w http.ResponseWriter, r *http.Request, id uuid.UUID, err error) {
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out, err := s.platformCompany(r, id)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) platformCompany(r *http.Request, id uuid.UUID) (*api.PlatformCompany, error) {
	ctx, p, now := r.Context(), principal(r), time.Now()
	t, err := s.svc.Tenants.Company(ctx, p, id)
	if err != nil {
		return nil, err
	}
	invoices, err := s.svc.Billing.CompanyInvoices(ctx, p, id)
	if err != nil {
		return nil, err
	}
	tickets, err := s.svc.Support.ForCompany(ctx, p, id)
	if err != nil {
		return nil, err
	}
	usage, err := s.svc.Tenants.Usage(ctx, id)
	if err != nil {
		return nil, err
	}
	c := companyRow(t, now)
	out := &api.PlatformCompany{
		Id: c.Id, Name: c.Name, City: c.City, Phone: c.Phone, Since: c.Since, Active: c.Active, Plan: c.Plan, Cycle: c.Cycle, Standing: c.Standing,
		PeriodEnd: c.PeriodEnd, NextPlan: c.NextPlan, Offer: c.Offer, Drivers: c.Drivers, Staff: c.Staff, Shipments30Days: c.Shipments30Days, LastShipmentAt: c.LastShipmentAt,
		Email: t.ContactEmail, Tin: t.Tin, Texts: api.Allowance{Used: int(usage.SMSThisMonth), Allowed: int(usage.SMSIncluded)},
		Invoices: make([]api.InvoiceSummary, len(invoices)), Tickets: make([]api.TicketSummary, len(tickets)), Actions: []string{},
	}
	for i, inv := range invoices {
		out.Invoices[i] = invoiceSummary(inv, now)
	}
	for i, tk := range tickets {
		out.Tickets[i] = ticketSummary(tk)
	}
	if t.Plan == model.PlanTrial {
		out.Actions = append(out.Actions, "extend_trial")
	}
	out.Actions = append(out.Actions, "offer")
	if t.EnterprisePriceSantim != nil && t.Plan != model.PlanEnterprise {
		out.Actions = append(out.Actions, "withdraw_offer")
	}
	if t.IsActive {
		out.Actions = append(out.Actions, "suspend")
	} else {
		out.Actions = append(out.Actions, "restore")
	}
	out.Actions = append(out.Actions, "delete")
	return out, nil
}

func (s *Server) apiExtendTrial(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	var in api.TrialExtension
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	s.writeCompany(w, r, id, s.svc.Billing.ExtendTrial(r.Context(), principal(r), id, in.Days, clientInfo(r)))
}

func (s *Server) apiSetOffer(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	var in api.CompanyOffer
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	// The service takes whole birr, and none as withdrawing the offer.
	if in.MonthlySantim <= 0 || in.MonthlySantim%100 != 0 {
		s.apiError(w, r, &service.Error{Kind: service.KindInvalid, Field: "monthly_santim", Message: "Enter a monthly price in whole birr."})
		return
	}
	err = s.svc.Billing.SetEnterpriseOffer(r.Context(), principal(r), id, int64(in.MonthlySantim/100), in.Drivers, in.Texts, clientInfo(r))
	s.writeCompany(w, r, id, renameFields(err, map[string]string{"price": "monthly_santim", "max_drivers": "drivers", "sms_quota": "texts"}))
}

func (s *Server) apiWithdrawOffer(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	s.writeCompany(w, r, id, s.svc.Billing.SetEnterpriseOffer(r.Context(), principal(r), id, 0, 0, 0, clientInfo(r)))
}

func (s *Server) apiSetCompanyActive(active bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := pathID(r, "id")
		if err != nil {
			s.apiNotFound(w, r)
			return
		}
		s.writeCompany(w, r, id, s.svc.Tenants.SetActive(r.Context(), principal(r), id, active, clientInfo(r)))
	}
}

func (s *Server) apiDeleteCompany(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	var in api.CompanyDeletion
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	_, err = s.svc.Data.DeleteCompany(r.Context(), principal(r), id, in.Confirm, clientInfo(r))
	s.done(w, r, err)
}

// ---------------------------------------------------------------------------
// The money
// ---------------------------------------------------------------------------

func (s *Server) platformPayment(p db.ListRecentPaymentsRow) api.PlatformPayment {
	return api.PlatformPayment{
		Id: p.ID, Company: companyRef(database.OrZero(p.TenantID), p.TenantName), Invoice: api.PaymentInvoice{Id: p.InvoiceID, Number: p.InvoiceNumber},
		Provider: s.providerCode(p.Provider), Status: officeCode(text.KindPayment, p.Status), AmountSantim: int(p.AmountSantim),
		At: cmp.Or(database.OrZero(p.CompletedAt), p.CreatedAt).UTC(), Reference: p.Reference, PayerPhone: p.PayerPhone, Note: p.Note, RefundDue: p.RefundDue,
	}
}

func (s *Server) apiPlatformBilling(w http.ResponseWriter, r *http.Request) {
	b, err := s.svc.Billing.Platform(r.Context(), principal(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.PlatformBilling{
		RecurringSantim: int(b.MRR), Paying: b.Paying, CollectedSantim: int(b.Collected), UnpaidSantim: int(b.OpenTotal), Overdue: b.Overdue,
		Refunds: make([]api.PlatformPayment, len(b.Refunds)), Unpaid: make([]api.PlatformInvoiceRow, len(b.Open)), Payments: make([]api.PlatformPayment, len(b.Payments)),
	}
	for i, p := range b.Refunds {
		out.Refunds[i] = s.platformPayment(db.ListRecentPaymentsRow(p))
	}
	for i, p := range b.Payments {
		out.Payments[i] = s.platformPayment(p)
	}
	now := time.Now()
	for i, inv := range b.Open {
		out.Unpaid[i] = api.PlatformInvoiceRow{
			Company: companyRef(database.OrZero(inv.TenantID), inv.TenantName), Plan: planCode(inv.Plan),
			Invoice: invoiceSummary(db.Invoice{ID: inv.ID, Number: inv.Number, Kind: inv.Kind, Status: inv.Status, IssuedAt: inv.IssuedAt, DueAt: inv.DueAt, PaidAt: inv.PaidAt, TotalSantim: inv.TotalSantim}, now),
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) apiPlatformInvoice(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	s.writePlatformInvoice(w, r, id, nil)
}

func (s *Server) writePlatformInvoice(w http.ResponseWriter, r *http.Request, id uuid.UUID, err error) {
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	d, err := s.svc.Billing.PlatformInvoice(r.Context(), principal(r), id)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.PlatformInvoice{Company: companyRef(database.OrZero(d.Invoice.TenantID), d.TenantName), Invoice: s.invoiceJSON(d), Actions: []string{}}
	if d.Invoice.Status == "open" {
		out.Actions = append(out.Actions, "mark_paid", "cancel")
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) apiMarkPaid(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	var in api.TransferReceived
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	s.writePlatformInvoice(w, r, id, s.svc.Billing.MarkPaid(r.Context(), principal(r), id, in.Reference, deref(in.Note), clientInfo(r)))
}

func (s *Server) apiCancelInvoice(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	var in api.InvoiceCancellation
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	s.writePlatformInvoice(w, r, id, s.svc.Billing.VoidInvoice(r.Context(), principal(r), id, deref(in.Reason), clientInfo(r)))
}

func (s *Server) apiMarkRefunded(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	var in api.RefundSent
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	s.done(w, r, s.svc.Billing.MarkRefunded(r.Context(), principal(r), id, in.Reference, clientInfo(r)))
}

// ---------------------------------------------------------------------------
// Questions, the audit log and the system's health
// ---------------------------------------------------------------------------

func (s *Server) apiPlatformTickets(w http.ResponseWriter, r *http.Request) {
	tab, err := askedTab(r, service.TicketTabs)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	p := principal(r)
	counts, err := s.svc.Support.InboxCounts(r.Context(), p)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	page, perPage := askedPage(r)
	list, err := s.svc.Support.Inbox(r.Context(), p, tab, page, perPage)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.PlatformTickets{Tabs: apihttp.Tabs(text.KindTicketTab, service.TicketTabs, counts), Page: page, PerPage: perPage, Total: counts[tab], Tickets: make([]api.PlatformTicket, len(list))}
	for i, t := range list {
		out.Tickets[i] = api.PlatformTicket{Company: companyRef(t.TenantID, t.TenantName), Ticket: ticketSummary(db.ListCompanyTicketsRow{
			ID: t.ID, Number: t.Number, Subject: t.Subject, Status: t.Status, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, OpenedByName: t.OpenedByName, Messages: t.Messages,
		})}
	}
	writeJSON(w, http.StatusOK, out)
}

// askedAudit reads the filters of the operator's audit log.
func (s *Server) askedAudit(r *http.Request) (audit.Filter, error) {
	q := r.URL.Query()
	bad := func(field, message string) (audit.Filter, error) {
		return audit.Filter{}, &service.Error{Kind: service.KindInvalid, Field: field, Message: message}
	}
	f := audit.Filter{Action: q.Get("action"), IP: strings.TrimSpace(q.Get("ip"))}
	if v := q.Get("company"); v != "" {
		id, err := parseID(v)
		if err != nil {
			return bad("company", "Choose one of the companies.")
		}
		f.TenantID = id
	}
	for name, to := range map[string]*time.Time{"from": &f.Since, "to": &f.Until} {
		if v := q.Get(name); v != "" {
			t := s.parseDate(v, name == "to")
			if t == nil {
				return bad(name, "Write the day as 2026-11-20.")
			}
			*to = *t
		}
	}
	after, ok := parseAuditCursor(q.Get("after"))
	if !ok {
		return bad("after", "That isn't a place in the audit log. Leave it out to start from the newest.")
	}
	f.After = after
	return f, nil
}

func (s *Server) apiPlatformAudit(w http.ResponseWriter, r *http.Request) {
	f, err := s.askedAudit(r)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	ctx, p := r.Context(), principal(r)
	logs, err := s.svc.Audit.Platform(ctx, p, f, 1, auditPage+1)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.PlatformAuditPage{Actions: make([]api.CodeLabel, 0, len(auditActions))}
	if len(logs) > auditPage {
		logs = logs[:auditPage]
		last := logs[auditPage-1]
		next := auditCursor(audit.Place{At: last.At, ID: last.ID})
		out.Next = &next
	}
	tenants, err := s.svc.Tenants.All(ctx, p)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	companies := make(map[uuid.UUID]string, len(tenants))
	for _, t := range tenants {
		companies[t.ID] = t.Name
	}
	var ids []uuid.UUID
	for _, l := range logs {
		ids = append(ids, l.UserID)
		if l.EntityType == "user" {
			ids = append(ids, l.EntityID)
		}
	}
	people, err := s.svc.Users.Names(ctx, p, slices.DeleteFunc(ids, func(id uuid.UUID) bool { return id == uuid.Nil }))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out.Entries = make([]api.PlatformAuditEntry, len(logs))
	for i, l := range logs {
		out.Entries[i] = platformAuditJSON(l, companies, people)
	}
	for code, label := range auditActions {
		out.Actions = append(out.Actions, api.CodeLabel{Code: code, Label: label})
	}
	slices.SortFunc(out.Actions, func(a, b api.CodeLabel) int { return strings.Compare(a.Label, b.Label) })
	writeJSON(w, http.StatusOK, out)
}

func platformAuditJSON(l audit.Record, companies, people map[uuid.UUID]string) api.PlatformAuditEntry {
	out := api.PlatformAuditEntry{Entry: auditEntry(l)}
	if name, ok := companies[l.TenantID]; ok {
		c := companyRef(l.TenantID, name)
		out.Company = &c
	}
	if name, ok := people[l.UserID]; ok {
		out.Entry.Who = &name
	}
	if l.EntityID == uuid.Nil {
		return out
	}
	out.Entry.Subject = &api.AuditSubject{Type: l.EntityType, Id: l.EntityID}
	name, named := people[l.EntityID]
	switch l.EntityType {
	case "user":
		out.Entry.Subject.Type = "person"
	case "tenant":
		out.Entry.Subject.Type = "company"
		if name, named = companies[l.EntityID]; !named {
			name = auditName(l.NewValue) // of one that was deleted
			named = name != ""
		}
	}
	if named {
		out.Entry.Subject.Name = &name
	}
	return out
}

func (s *Server) apiPlatformHealth(w http.ResponseWriter, r *http.Request) {
	h, err := s.svc.Health.Check(r.Context(), principal(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.PlatformHealth{
		Version: s.version, StartedAt: s.started.UTC(), TicketsWaiting: int(h.WaitingTickets),
		Database: api.HealthDatabase{
			ReplyMs: math.Round(float64(h.DBLatency.Microseconds())/10) / 100, SizeBytes: int(h.DBSize), ConnectionsOpen: int(h.PoolTotal), ConnectionsUsed: int(h.PoolInUse),
			SchemaVersion: int(h.Migration), SchemaNeeded: int(latestMigration()),
		},
		Events: api.HealthEvents{Waiting: int(h.Events.Waiting), OldestSeconds: int(h.Events.OldestSeconds)},
		Jobs:   make([]api.HealthJob, len(h.Jobs)), Messages: make([]api.HealthMessages, len(h.Outbox)), Services: s.healthServices(), Storage: s.healthStorage(),
	}
	if h.LastBackup != nil {
		out.LastBackupAt = utc(h.LastBackup)
	}
	if s.hub != nil {
		out.LiveConnections = s.hub.ClientCount()
	}
	for i, j := range h.Jobs {
		out.Jobs[i] = healthJob(j)
	}
	for i, m := range h.Outbox {
		out.Messages[i] = api.HealthMessages{Channel: officeCode(text.KindService, m.Channel), Status: officeCode(text.KindSMSState, m.Status), Count: int(m.Messages), OldestAt: m.Oldest.UTC()}
	}
	writeJSON(w, http.StatusOK, out)
}

func healthJob(j service.JobHealth) api.HealthJob {
	out := api.HealthJob{Job: api.CodeLabel{Code: j.Name, Label: j.Label}, State: officeCode(text.KindJobState, j.State()), EverySeconds: int(j.Every.Seconds())}
	if j.Run != nil {
		took := int(j.Run.DurationMs)
		out.LastRunAt, out.TookMs, out.LastOkAt = utcSet(j.Run.StartedAt), &took, utc(j.Run.LastOkAt)
		out.Runs, out.Failures, out.Error = int(j.Run.Runs), int(j.Run.Failures), j.Run.Error
	}
	return out
}

func (s *Server) healthServices() []api.HealthService {
	sandbox := s.cfg.SandboxURL != ""
	out := []api.HealthService{}
	for _, v := range []struct {
		code, provider string
		mock, sandbox  bool
	}{
		{"sms", s.cfg.SMS.Provider, s.mockSMS, sandbox},
		{"email", s.cfg.Mail.Provider, s.mockMail, false},
		{"payments", s.cfg.Payments.Provider, s.mockPay, sandbox && s.cfg.Payments.Provider != config.None},
	} {
		state := service.ServiceLive
		switch {
		case v.mock:
			state = service.ServiceSimulated
		case v.sandbox:
			state = service.ServiceSandbox
		}
		out = append(out, api.HealthService{Service: officeCode(text.KindService, v.code), Provider: v.provider, State: officeCode(text.KindServiceState, state)})
	}
	return out
}

func (s *Server) healthStorage() api.HealthStorage {
	if s.cfg.Storage.Type != "local" {
		return api.HealthStorage{Place: "s3", Bucket: textOrNil(s.cfg.Storage.S3.Bucket)}
	}
	out := api.HealthStorage{Place: "local"}
	if free, total, low, ok := s.diskRoom(); ok {
		f, t := int(free), int(total)
		out.FreeBytes, out.TotalBytes, out.Low = &f, &t, low
	}
	return out
}

// diskRoom is what is left where this server keeps files, and whether that
// is little.
func (s *Server) diskRoom() (free, total uint64, low, ok bool) {
	free, total, err := diskSpace(s.cfg.Storage.Path)
	return free, total, free < total/10 || free < 1<<30, err == nil
}

// latestMigration is the newest schema migration this build carries.
func latestMigration() int64 {
	entries, _ := fs.ReadDir(migrations.FS, ".")
	var latest int64
	for _, e := range entries {
		v, err := strconv.ParseInt(strings.SplitN(e.Name(), "_", 2)[0], 10, 64)
		if err == nil && v > latest {
			latest = v
		}
	}
	return latest
}
