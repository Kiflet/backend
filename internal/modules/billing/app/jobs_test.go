package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/alerts"
	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/billing/store"
)

func (p *played) jobs() *Jobs {
	books := p.books()
	return NewJobs(books, NewLedger(books), p, p)
}

// over is a company whose period has ended.
func over() store.Tenant {
	a := paying()
	a.PeriodStart, a.PeriodEnd = new(now.AddDate(0, -1, 0)), new(now.Add(-time.Hour))
	return a
}

func TestRun(t *testing.T) {
	p := newPlayed(paying())
	if err := p.jobs().Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	same(t, "in order", strings.Join(p.ran, " "), "ExpirePayments VoidLapsedPlanInvoices ListAccountsToRenew "+
		"ListAccountsWithUnsettledTexts ListTrialsEnding ListOverdueDebts")
	same(t, "checkouts expire after", now.Sub(p.gave["ExpirePayments"][0][0].(time.Time)), domain.PromptLasts)
	eachFailing(t, func() *played { return newPlayed(paying()) }, func(p *played) error { return p.jobs().Run(t.Context()) },
		"ExpirePayments", "VoidLapsedPlanInvoices", "ListAccountsToRenew", "ListAccountsWithUnsettledTexts",
		"ListTrialsEnding", "ListOverdueDebts")
	books := p.books(&till{})
	p.fails["ListPaymentsToCheck"] = errDown
	if err := NewJobs(books, NewLedger(books), p, p).Run(t.Context()); !errors.Is(err, errDown) {
		t.Errorf("without the payments to ask about: %v", err)
	}
}

func TestRenew(t *testing.T) {
	p := newPlayed(over())
	p.finds["ListAccountsToRenew"] = []any{company}
	if err := p.jobs().Renew(t.Context()); err != nil || !p.committed {
		t.Fatal(err)
	}
	s := last[store.SaveSubscriptionParams](t, p, "SaveSubscription")
	if !s.PeriodStart.Equal(*over().PeriodEnd) || !s.PeriodEnd.After(now) {
		t.Errorf("the next period: %+v", s)
	}
	in := last[store.CreateInvoiceParams](t, p, "CreateInvoice")
	if in.Kind != domain.ForRenewal || !in.PeriodStart.Equal(*s.PeriodStart) || in.CreatedBy != nil {
		t.Errorf("its invoice: %+v", in)
	}
	same(t, "an unpaid upgrade lapses", p.did("VoidOpenPlanInvoices"), true)
	same(t, "recorded", p.actions(), "subscription_renewed")
	same(t, "emailed", p.subjects(), "Invoice INV-2026-00012 from Kiflet")
}

// Between looking and holding the company, someone else may have been there.
func TestRenewNotNeeded(t *testing.T) {
	for name, p := range map[string]*played{"renewed already": newPlayed(paying()), "an unpaid renewal": newPlayed(over())} {
		p.finds["ListAccountsToRenew"] = []any{company}
		p.finds["GetOpenRenewal"] = []any{owed(domain.ForRenewal)}
		if err := p.jobs().Renew(t.Context()); err != nil || p.did("SaveSubscription") || p.did("CreateInvoice") {
			t.Errorf("%s: %v, ran %v", name, err, p.ran)
		}
	}
}

// One company's trouble is its own: nothing of it is kept, and the job goes on.
func TestRenewFails(t *testing.T) {
	for _, name := range []string{
		"HoldAccount", "GetOpenRenewal", "VoidOpenPlanInvoices", "drivers", "SaveSubscription", "CreateInvoice", "the end",
	} {
		p := newPlayed(over())
		p.finds["ListAccountsToRenew"] = []any{uuid.New(), company}
		p.fails[name] = errDown
		if err := p.jobs().Renew(t.Context()); err != nil || p.committed || len(p.gave["HoldAccount"]) != 2 {
			t.Errorf("without %s: %v, held %d companies; want both tried", name, err, len(p.gave["HoldAccount"]))
		}
	}
	unknown := over()
	unknown.Plan = "legacy"
	p := newPlayed(unknown)
	p.finds["ListAccountsToRenew"] = []any{company}
	if err := p.jobs().Renew(t.Context()); err != nil || p.did("SaveSubscription") {
		t.Errorf("a plan that can't be paid for: %v", err)
	}
}

func TestBillTexts(t *testing.T) {
	behind := paying()
	behind.SmsBilledMonth = new(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	behind.SubscribedAt = new(now.AddDate(0, -3, 0))
	start := func() *played {
		p := newPlayed(behind)
		p.finds["ListAccountsWithUnsettledTexts"] = []any{company}
		p.finds["CountTextsSent"] = []any{int64(3120)}
		return p
	}
	p := start()
	if err := p.jobs().BillTexts(t.Context()); err != nil {
		t.Fatal(err)
	}
	in := last[store.CreateInvoiceParams](t, p, "CreateInvoice")
	if in.Kind != domain.ForTexts || in.SubtotalSantim != 6000 || in.Usage == nil || in.Usage.Month != "2026-11" {
		t.Errorf("120 texts more than the plan's: %+v", in)
	}
	same(t, "settled to", last[store.SettleTextsParams](t, p, "SettleTexts").SmsBilledMonth.Format(time.DateOnly), "2026-12-01")

	p = start()
	p.finds["CountTextsSent"] = []any{int64(3000)}
	if err := p.jobs().BillTexts(t.Context()); err != nil || p.did("CreateInvoice") || !p.kept("SettleTexts") {
		t.Errorf("within the allowance: %v", err)
	}
	p = newPlayed(paying())
	p.finds["ListAccountsWithUnsettledTexts"] = []any{company}
	if err := p.jobs().BillTexts(t.Context()); err != nil || p.did("SettleTexts") {
		t.Errorf("settled meanwhile: %v", err)
	}
	for _, name := range []string{"CountTextsSent", "CreateInvoice", "SettleTexts"} {
		p := start()
		p.fails[name] = errDown
		if err := p.jobs().BillTexts(t.Context()); err != nil || p.committed {
			t.Errorf("without %s: %v, kept %v", name, err, p.committed)
		}
	}
}

func TestRemind(t *testing.T) {
	start := func() *played {
		p := newPlayed(trying())
		soon, late := trying(), owed(domain.ForRenewal)
		soon.TrialEndsAt, late.DueAt = new(now.AddDate(0, 0, 3)), now.AddDate(0, 0, -1)
		p.finds["ListTrialsEnding"], p.finds["ListOverdueDebts"] = []any{soon}, []any{late}
		return p
	}
	p := start()
	if err := p.jobs().Remind(t.Context()); err != nil {
		t.Fatal(err)
	}
	same(t, "emailed", p.subjects(), "Your free trial ends on 14 Dec 2026; Invoice INV-2026-00007 is overdue")
	same(t, "what was told of", last[store.AddNoticeParams](t, p, "AddNotice"),
		store.AddNoticeParams{TenantID: company, Kind: "overdue", Episode: "INV-2026-00007"})

	p = start()
	p.changes["AddNotice"] = 0
	if err := p.jobs().Remind(t.Context()); err != nil || len(p.emailed) != 0 {
		t.Errorf("told already: %v, %s", err, p.subjects())
	}
	for _, name := range []string{"AddNotice", "ListContacts"} {
		p := start()
		p.fails[name] = errDown
		if err := p.jobs().Remind(t.Context()); err != nil || p.committed || len(p.gave["AddNotice"]) != 2 {
			t.Errorf("without %s: %v, kept %v; want both tried", name, err, p.committed)
		}
	}
}

func TestCheckUsage(t *testing.T) {
	p := newPlayed(paying())
	if err := p.jobs().CheckUsage(t.Context()); err != nil || p.committed {
		t.Errorf("with no one near: %v", err)
	}
	near := func() *played {
		p := newPlayed(paying())
		p.finds["ListAccountsNearLimits"] = []any{store.ListAccountsNearLimitsRow{
			ID: company, Plan: domain.Business, MaxDrivers: 50, SmsMonthQuota: 3000, ActiveDrivers: 45, TextsSent: 2500,
		}}
		return p
	}
	p = near()
	if err := p.jobs().CheckUsage(t.Context()); err != nil || !p.committed || len(p.raised) != 2 {
		t.Fatalf("%v, raised %+v", err, p.raised)
	}
	if p.raised[0].Type != alerts.DriverLimitNear || p.raised[1].Type != alerts.SMSQuotaNear || p.raised[0].TenantID != company {
		t.Errorf("raised %+v", p.raised)
	}
	eachFailing(t, near, func(p *played) error { return p.jobs().CheckUsage(t.Context()) }, "ListAccountsNearLimits", "alerts")
}
