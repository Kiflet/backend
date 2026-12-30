//go:build integration

package integration

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/api"
)

const platformPath = "/api/v1/platform"

// TestPlatformCompaniesAPI (FR-049): Kiflet's operator finds a company,
// gives its trial more days, offers it Enterprise, suspends and restores
// it, and deletes it.
func TestPlatformCompaniesAPI(t *testing.T) {
	e := newEnv(t)
	op, office, other := e.operator(), e.company("Zegie Freight"), e.company("Lalibela Movers")
	path := platformPath + "/companies/" + office.tenant()

	var list api.PlatformCompanies
	op.call(http.StatusOK, "GET", platformPath+"/companies?per_page=1", nil, &list)
	if list.Total < 2 || len(list.Companies) != 1 || list.Figures.Companies != list.Total {
		t.Errorf("a page of the companies: %+v", list)
	}
	op.call(http.StatusOK, "GET", platformPath+"/companies?q="+strings.ToUpper(office.email), nil, &list)
	if list.Total != 1 || list.Companies[0].Name != "Zegie Freight" || list.Companies[0].Standing.State != "trialing" || !list.Companies[0].Active || list.Companies[0].Cycle != nil {
		t.Errorf("searching: %+v", list.Companies)
	}
	op.call(http.StatusOK, "GET", platformPath+"/companies?q=Platform+Operations", nil, &list)
	if slices.ContainsFunc(list.Companies, func(c api.CompanyRow) bool { return c.Id.String() == op.tenant() }) {
		t.Error("the operator's own account is listed")
	}
	op.refused("the operator's own account", http.StatusNotFound, "not_found", "GET", platformPath+"/companies/"+op.tenant(), nil, nil)

	// Nor does it have any of a company's own pages.
	for _, own := range []string{shipmentsPath + "/board", "/api/v1/drivers/roster", "/api/v1/settings", billingPath} {
		op.refused("the operator at "+own, http.StatusForbidden, "forbidden", "GET", own, nil, nil)
	}

	var c api.PlatformCompany
	op.call(http.StatusOK, "GET", path, nil, &c)
	if c.Plan.Code != "trial" || c.Offer != nil || !slices.Equal(c.Actions, []string{"extend_trial", "offer", "suspend", "delete"}) {
		t.Errorf("the company: %+v", c)
	}
	ends := *c.Standing.TrialEndsAt

	// Pressed twice, a trial is extended once.
	key := newKey()
	for range 2 {
		if status, _ := op.api("POST", path+"/trial", key, map[string]any{"days": 7}, &c); status != http.StatusOK || !c.Standing.TrialEndsAt.Equal(ends.AddDate(0, 0, 7)) {
			t.Errorf("a week more: %d, ends %v, was %v", status, c.Standing.TrialEndsAt, ends)
		}
	}
	op.refused("too many days", http.StatusBadRequest, "validation_error", "POST", path+"/trial", nil, map[string]any{"days": 91})

	for field, body := range map[string]map[string]any{
		"monthly_santim": {"monthly_santim": 3000050, "drivers": 60, "texts": 5000},
		"drivers":        {"monthly_santim": 3000000, "drivers": 0, "texts": 5000},
		"texts":          {"monthly_santim": 3000000, "drivers": 60, "texts": -1},
	} {
		if f := op.refused("a wrong "+field, http.StatusBadRequest, "validation_error", "PUT", path+"/offer", nil, body); f.Error.Fields[field] == "" {
			t.Errorf("a wrong %s: %+v", field, f.Error.Fields)
		}
	}
	op.call(http.StatusOK, "PUT", path+"/offer", map[string]any{"monthly_santim": 3000000, "drivers": 60, "texts": 5000}, &c)
	if c.Offer == nil || *c.Offer != (api.CompanyOffer{MonthlySantim: 3000000, Drivers: 60, Texts: 5000}) || !slices.Contains(c.Actions, "withdraw_offer") {
		t.Errorf("an offer: %+v", c.Offer)
	}
	if p := offer(t, office.billing(), "enterprise"); p.MonthlySantim == nil || *p.MonthlySantim != 3000000 {
		t.Errorf("the offer on the company's page: %+v", p)
	}
	c = api.PlatformCompany{}
	op.call(http.StatusOK, "DELETE", path+"/offer", nil, &c)
	if c.Offer != nil {
		t.Errorf("withdrawn: %+v", c.Offer)
	}

	op.call(http.StatusOK, "POST", path+"/suspend", nil, &c)
	if c.Active || !slices.Contains(c.Actions, "restore") {
		t.Errorf("suspended: %+v", c)
	}
	if status, _ := office.api("GET", "/api/v1/me", nil, nil, nil); status != http.StatusForbidden {
		t.Errorf("someone of a suspended company: %d, want 403", status)
	}
	op.call(http.StatusOK, "POST", path+"/restore", nil, &c)
	if !c.Active {
		t.Error("not restored")
	}
	gone := platformPath + "/companies/00000000-0000-4000-8000-000000000000"
	op.refused("suspending nobody", http.StatusNotFound, "not_found", "POST", gone+"/suspend", nil, nil)
	op.refused("no such company", http.StatusNotFound, "not_found", "GET", gone, nil, nil)

	if f := op.refused("the wrong name", http.StatusBadRequest, "validation_error", "POST", path+"/delete", nil, map[string]any{"confirm": "zegie freight"}); f.Error.Fields["confirm"] == "" {
		t.Errorf("the wrong name: %+v", f.Error)
	}
	op.call(http.StatusOK, "POST", path+"/delete", map[string]any{"confirm": "Zegie Freight"}, nil)
	op.refused("a deleted company", http.StatusNotFound, "not_found", "GET", path, nil, nil)

	for _, p := range []string{"/companies", "/companies/" + other.tenant(), "/billing", "/tickets", "/audit", "/health"} {
		other.refused("a company's admin", http.StatusForbidden, "forbidden", "GET", platformPath+p, nil, nil)
	}
	other.refused("deleting another's company", http.StatusForbidden, "forbidden", "POST", platformPath+"/companies/"+other.tenant()+"/delete", nil, map[string]any{"confirm": "Lalibela Movers"})
	e.browser().refused("signed out", http.StatusUnauthorized, "unauthorized", "GET", platformPath+"/companies", nil, nil)
}

// TestPlatformBillingAPI (FR-044, FR-049): the operator records a bank
// transfer and a refund, and cancels an invoice.
func TestPlatformBillingAPI(t *testing.T) {
	e := newEnv(t)
	op, office := e.operator(), e.company("Transfer Haulage")
	office.confirmEmail()
	var change api.BillingChange
	office.call(http.StatusOK, "POST", billingPath+"/plan", map[string]any{"plan": "starter", "cycle": "monthly"}, &change)
	path := platformPath + "/invoices/" + change.Invoice.Id.String()
	// A checkout left open, which will be paid too late.
	var started api.PaymentStarted
	office.call(http.StatusCreated, "POST", "/api/v1/invoices/"+change.Invoice.Id.String()+"/pay", map[string]any{"provider": "telebirr"}, &started)

	var money api.PlatformBilling
	op.call(http.StatusOK, "GET", platformPath+"/billing", nil, &money)
	mine := func(id string) bool {
		return slices.ContainsFunc(money.Unpaid, func(r api.PlatformInvoiceRow) bool {
			return r.Invoice.Id.String() == id && r.Company.Name == "Transfer Haulage"
		})
	}
	if !mine(change.Invoice.Id.String()) || money.UnpaidSantim < change.Invoice.TotalSantim {
		t.Errorf("what is unpaid: %+v", money)
	}

	var inv api.PlatformInvoice
	op.call(http.StatusOK, "GET", path, nil, &inv)
	if inv.Invoice.Pay != nil || inv.Company.Name != "Transfer Haulage" || !slices.Equal(inv.Actions, []string{"mark_paid", "cancel"}) {
		t.Errorf("the invoice: %+v", inv)
	}
	op.refused("without the bank's reference", http.StatusBadRequest, "validation_error", "POST", path+"/paid", nil, map[string]any{"reference": " "})
	key, body := newKey(), map[string]any{"reference": "ft" + phoneNumber(), "note": "Seen on the statement"}
	for range 2 { // the second is a replay
		if status, _ := op.api("POST", path+"/paid", key, body, &inv); status != http.StatusOK || inv.Invoice.Status.Code != "paid" || len(inv.Actions) != 0 || !slices.ContainsFunc(inv.Invoice.Payments, func(p api.InvoicePayment) bool { return p.Provider.Label == "Bank transfer" }) {
			t.Errorf("a transfer: %d, %+v", status, inv)
		}
	}
	op.refused("a paid invoice", http.StatusConflict, "conflict", "POST", path+"/cancel", nil, map[string]any{})
	if bill := office.billing(); bill.Plan.Code != "starter" {
		t.Errorf("the plan it paid for: %+v", bill.Plan)
	}

	// The checkout is paid after all: that money goes back.
	e.answer(strings.TrimPrefix(started.CheckoutUrl, e.srv.URL), "approve")
	op.call(http.StatusOK, "GET", platformPath+"/billing", nil, &money)
	i := slices.IndexFunc(money.Refunds, func(p api.PlatformPayment) bool { return p.Id == started.PaymentId })
	if i < 0 || money.Refunds[i].Note == nil || !money.Refunds[i].RefundDue {
		t.Fatalf("the refunds to send: %+v", money.Refunds)
	}
	refund := platformPath + "/payments/" + started.PaymentId.String() + "/refunded"
	op.refused("without its reference", http.StatusBadRequest, "validation_error", "POST", refund, nil, map[string]any{"reference": ""})
	op.call(http.StatusOK, "POST", refund, map[string]any{"reference": "RF1"}, nil)
	op.refused("refunding it twice", http.StatusConflict, "conflict", "POST", refund, nil, map[string]any{"reference": "RF2"})

	office.call(http.StatusOK, "POST", billingPath+"/plan", map[string]any{"plan": "business", "cycle": "monthly"}, &change)
	path = platformPath + "/invoices/" + change.Invoice.Id.String()
	op.call(http.StatusOK, "POST", path+"/cancel", map[string]any{"reason": "Agreed by phone"}, &inv)
	if inv.Invoice.Status.Label != "Cancelled" || inv.Invoice.CancelledAt == nil || len(inv.Actions) != 0 {
		t.Errorf("cancelled: %+v", inv)
	}
	e.received("email", office.email, "Agreed by phone")
}

// TestPlatformTicketsAPI (FR-049): the operator answers a company's
// question from the inbox.
func TestPlatformTicketsAPI(t *testing.T) {
	e := newEnv(t)
	op, office := e.operator(), e.company("Asking Transport")
	var asked api.Ticket
	office.call(http.StatusCreated, "POST", "/api/v1/tickets", map[string]any{"subject": "Paying by transfer", "body": "Which account?"}, &asked)

	var inbox api.PlatformTickets
	find := func(tab string) *api.PlatformTicket {
		t.Helper()
		op.call(http.StatusOK, "GET", platformPath+"/tickets?per_page=100&tab="+tab, nil, &inbox)
		for i := range inbox.Tickets {
			if inbox.Tickets[i].Ticket.Id == asked.Id {
				return &inbox.Tickets[i]
			}
		}
		return nil
	}
	if tk := find("open"); tk == nil || tk.Company.Name != "Asking Transport" || tk.Ticket.Messages != 1 || inbox.Total != countOf(inbox.Tabs, "open") || inbox.Total < 1 {
		t.Errorf("waiting for an answer: %+v", inbox)
	}
	op.call(http.StatusOK, "POST", "/api/v1/tickets/"+asked.Id.String()+"/reply", map[string]any{"body": "The one on your invoice."}, nil)
	if find("open") != nil || find("answered") == nil || find("all") == nil {
		t.Error("an answered question is in the wrong tabs")
	}
	e.received("email", office.email, "The one on your invoice.")
	// Once the one who asked has gone, the company's admins hear of it.
	exec(t, `UPDATE support_tickets SET opened_by = NULL WHERE id = $1`, asked.Id)
	op.call(http.StatusOK, "POST", "/api/v1/tickets/"+asked.Id.String()+"/reply", map[string]any{"body": "Did it arrive?"}, nil)
	e.received("email", office.email, "Did it arrive?")
	op.refused("a tab there isn't", http.StatusBadRequest, "validation_error", "GET", platformPath+"/tickets?tab=lost", nil, nil)
}

// TestPlatformAuditAPI (FR-042, FR-049): the operator searches every
// company's audit log, a page at a time.
func TestPlatformAuditAPI(t *testing.T) {
	e := newEnv(t)
	op, office := e.operator(), e.company("Watched Freight")
	tenant := office.tenant()
	read := func(query string) (out api.PlatformAuditPage) {
		t.Helper()
		op.call(http.StatusOK, "GET", platformPath+"/audit?company="+tenant+query, nil, &out)
		return out
	}
	op.call(http.StatusOK, "POST", platformPath+"/companies/"+tenant+"/suspend", nil, nil)
	p := read("&action=tenant_suspended")
	if len(p.Entries) != 1 || p.Entries[0].Company == nil || p.Entries[0].Company.Name != "Platform Operations" || p.Entries[0].Entry.Who == nil ||
		p.Entries[0].Entry.Subject == nil || p.Entries[0].Entry.Subject.Type != "company" || orEmpty(p.Entries[0].Entry.Subject.Name) != "Watched Freight" || len(p.Actions) < 20 {
		t.Fatalf("what the operator did to it: %+v", p.Entries)
	}

	e.browser().refused("a wrong password", http.StatusUnauthorized, "unauthorized", "POST", "/api/v1/session", nil, fields{"identifier": office.email, "password": "not-the-password"})
	if p := read("&action=login_failed&ip=127.0.0.1"); len(p.Entries) != 1 || p.Entries[0].Entry.Action.Label != "Failed sign-in" {
		t.Errorf("a failed sign-in: %+v", p.Entries)
	}
	// More than a page of the company's own, some at the same moment.
	exec(t, `INSERT INTO audit_logs (tenant_id, action, entity_type, ip_address, created_at)
		SELECT $1, 'login_failed', 'user', '10.1.2.3', NOW() - (n / 3) * INTERVAL '1 minute' FROM generate_series(1, 70) n`, tenant)
	first := read("&ip=10.1.2.3")
	if len(first.Entries) != 50 || first.Next == nil || first.Entries[0].Company == nil || first.Entries[0].Company.Name != "Watched Freight" {
		t.Fatalf("the first page: %d entries, next %v", len(first.Entries), first.Next)
	}
	second := read("&ip=10.1.2.3&after=" + *first.Next)
	seen := map[string]bool{}
	for _, x := range append(first.Entries, second.Entries...) {
		seen[x.Entry.Id.String()] = true
	}
	if len(second.Entries) != 20 || second.Next != nil || len(seen) != 70 {
		t.Errorf("the second page: %d entries, %d in all, next %v", len(second.Entries), len(seen), second.Next)
	}

	tomorrow := time.Now().In(time.FixedZone("EAT", 3*3600)).AddDate(0, 0, 1).Format("2006-01-02")
	if p := read("&from=" + tomorrow); len(p.Entries) != 0 {
		t.Errorf("from tomorrow: %+v", p.Entries)
	}
	if p := read("&to=" + tomorrow); len(p.Entries) == 0 {
		t.Error("nothing until tomorrow")
	}
	for _, bad := range []string{"from=today", "to=2026-13-01", "company=5", "after=x"} {
		op.refused(bad, http.StatusBadRequest, "validation_error", "GET", platformPath+"/audit?"+bad, nil, nil)
	}
}

// TestPlatformHealthAPI (FR-049): the operator sees how the jobs and the
// services are doing.
func TestPlatformHealthAPI(t *testing.T) {
	e := newEnv(t)
	op := e.operator()
	started := time.Now()
	ctx, stop := context.WithCancel(everyone)
	defer stop()
	go e.svc.Jobs.Run(ctx)
	waitFor(t, "every job to run", func() bool {
		return scalar[int64](t, `SELECT COUNT(*) FROM job_runs WHERE started_at >= $1 AND name = 'retention'`, started) > 0
	})
	stop()
	var h api.PlatformHealth
	op.call(http.StatusOK, "GET", platformPath+"/health", nil, &h)
	if h.Database.SchemaVersion != h.Database.SchemaNeeded || h.Database.SizeBytes == 0 || len(h.Jobs) < 10 || h.Storage.Place != "local" || h.Storage.FreeBytes == nil {
		t.Errorf("health: %+v", h)
	}
	for _, j := range h.Jobs {
		if j.State.Code != "ok" || j.LastRunAt == nil || j.Runs == 0 {
			t.Errorf("%s: %+v", j.Job.Label, j)
		}
	}
	if len(h.Services) != 3 || h.Services[0].State.Label != "Simulated" {
		t.Errorf("the services: %+v", h.Services)
	}
}

// TestPlansAPI (FR-043): the landing page reads the plans without a session.
func TestPlansAPI(t *testing.T) {
	e := newEnv(t)
	var out api.Plans
	e.browser().call(http.StatusOK, "GET", "/api/v1/plans", nil, &out)
	if out.TrialDays == 0 || out.VatPercent != 15 || len(out.Plans) != 3 {
		t.Fatalf("the plans: %+v", out)
	}
	if out.SupportEmail == "" {
		t.Error("nowhere to ask for the plan that is agreed with Kiflet")
	}
	if p := out.Plans[1]; p.Code != "business" || !p.SelfServe || *p.MonthlySantim != 900000 || *p.AnnualSantim != 9000000 {
		t.Errorf("business: %+v", p)
	}
	if p := out.Plans[2]; p.Code != "enterprise" || p.SelfServe || p.MonthlySantim != nil {
		t.Errorf("enterprise: %+v", p)
	}
}
