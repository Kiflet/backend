package web

import (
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
	billing "github.com/kiflet/backend/internal/modules/billing/domain"
	billinghttp "github.com/kiflet/backend/internal/modules/billing/http"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/config"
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
		r.Get("/billing", asStaff(s.ops.GetPlatformBilling))
		r.Get("/invoices/{id}", asStaff(s.ops.GetPlatformInvoice))
		r.Post("/invoices/{id}/paid", asStaff(s.replays.Once(s.ops.MarkInvoicePaid)))
		r.Post("/invoices/{id}/cancel", asStaff(s.ops.CancelInvoice))
		r.Post("/payments/{id}/refunded", asStaff(s.replays.Once(s.ops.MarkPaymentRefunded)))
		r.Get("/tickets", s.apiPlatformTickets)
		r.Get("/audit", asStaff(s.ops.ListPlatformAudit))
		r.Get("/health", s.apiPlatformHealth)
	})
}

// companyRef names a company, or one that was deleted, which has no ID.
func companyRef(id uuid.UUID, name string) api.CompanyRef {
	ref := api.CompanyRef{Name: name}
	if id != uuid.Nil {
		ref.Id = &id
	}
	return ref
}

// ---------------------------------------------------------------------------
// Companies
// ---------------------------------------------------------------------------

func companyRow(t db.ListTenantsWithStatsRow, now time.Time) api.CompanyRow {
	out := api.CompanyRow{
		Id: t.ID, Name: t.Name, City: t.RegionCity, Phone: t.ContactPhone, Since: t.CreatedAt.UTC(), Active: t.IsActive,
		Plan: billinghttp.PlanJSON(t.Plan), Standing: billinghttp.StandingJSON(companyStanding(t, now), false), PeriodEnd: apihttp.UTC(t.PeriodEnd),
		Drivers: api.Allowance{Used: int(t.Drivers), Allowed: int(t.MaxDrivers)}, Staff: int(t.Staff),
		Shipments30Days: int(t.Shipments30d), LastShipmentAt: utcSet(t.LastShipmentAt),
	}
	if t.Plan != billing.Trial {
		cycle := officeCode(text.KindCycle, t.BillingCycle)
		out.Cycle = &cycle
	}
	if t.PendingPlan != nil {
		next := billinghttp.PlanJSON(*t.PendingPlan)
		out.NextPlan = &next
	}
	if t.EnterprisePriceSantim != nil {
		out.Offer = &api.CompanyOffer{MonthlySantim: int(*t.EnterprisePriceSantim), Drivers: int(deref(t.EnterpriseMaxDrivers)), Texts: int(deref(t.EnterpriseSmsQuota))}
	}
	return out
}

// companyStanding is where a company is with paying.
func companyStanding(t db.ListTenantsWithStatsRow, now time.Time) billing.Standing {
	paying := billing.Paying{Plan: t.Plan, TrialEnds: t.TrialEndsAt}
	if t.RenewalCancelledAt != nil {
		paying.Ends = t.PeriodEnd
	}
	if t.DebtNumber != "" {
		paying.Debt = &billing.Debt{Number: t.DebtNumber, DueAt: t.DebtDueAt}
	}
	return billing.StandingOf(paying, now)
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
	invoices, err := s.operator.InvoicesOf(ctx, actor(r), id)
	if err != nil {
		return nil, err
	}
	tickets, err := s.svc.Support.ForCompany(ctx, p, id)
	if err != nil {
		return nil, err
	}
	usage, err := s.usage.Of(ctx, id)
	if err != nil {
		return nil, err
	}
	c := companyRow(t, now)
	out := &api.PlatformCompany{
		Id: c.Id, Name: c.Name, City: c.City, Phone: c.Phone, Since: c.Since, Active: c.Active, Plan: c.Plan, Cycle: c.Cycle, Standing: c.Standing,
		PeriodEnd: c.PeriodEnd, NextPlan: c.NextPlan, Offer: c.Offer, Drivers: c.Drivers, Staff: c.Staff, Shipments30Days: c.Shipments30Days, LastShipmentAt: c.LastShipmentAt,
		Email: t.ContactEmail, Tin: t.Tin, Texts: api.Allowance{Used: int(usage.Texts), Allowed: int(usage.TextsAllowed)},
		Invoices: billinghttp.SummariesJSON(invoices, now), Tickets: make([]api.TicketSummary, len(tickets)), Actions: []string{},
	}
	for i, tk := range tickets {
		out.Tickets[i] = ticketSummary(tk)
	}
	if t.Plan == billing.Trial {
		out.Actions = append(out.Actions, "extend_trial")
	}
	out.Actions = append(out.Actions, "offer")
	if t.EnterprisePriceSantim != nil && t.Plan != billing.Enterprise {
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
	s.writeCompany(w, r, id, s.operator.ExtendTrial(r.Context(), actor(r), id, in.Days))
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
	terms, err := billing.NewOffer(int64(in.MonthlySantim), in.Drivers, in.Texts)
	if err == nil {
		err = s.operator.SetOffer(r.Context(), actor(r), id, terms)
	}
	s.writeCompany(w, r, id, err)
}

func (s *Server) apiWithdrawOffer(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	s.writeCompany(w, r, id, s.operator.WithdrawOffer(r.Context(), actor(r), id))
}

func (s *Server) apiSetCompanyActive(active bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := pathID(r, "id")
		if err != nil {
			s.apiNotFound(w, r)
			return
		}
		s.writeCompany(w, r, id, s.companies.SetActive(r.Context(), actor(r), id, active))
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
		out.LastBackupAt = apihttp.UTC(h.LastBackup)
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
		out.LastRunAt, out.TookMs, out.LastOkAt = utcSet(j.Run.StartedAt), &took, apihttp.UTC(j.Run.LastOkAt)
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
		{"payments", s.cfg.Payments.Provider, s.simulator != nil, sandbox && s.cfg.Payments.Provider != config.None},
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
