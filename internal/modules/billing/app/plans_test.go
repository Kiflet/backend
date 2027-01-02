package app

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/billing/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database/databasetest"
	"github.com/kiflet/backend/internal/platform/live"
)

func (p *played) plans() *Plans { return NewPlans(p.books(), p) }

func TestChooseAFirstPlan(t *testing.T) {
	p := newPlayed(trying())
	p.Finds["ListContacts"] = append(p.Finds["ListContacts"], store.ListContactsRow{Email: "other@abay.et"})
	got, err := p.plans().Choose(t.Context(), almaz, domain.Choice{Plan: domain.Business, Cycle: domain.Monthly})
	if err != nil || !p.Committed || got.Message != "" {
		t.Fatalf("%+v, %v", got, err)
	}
	in := databasetest.Last[store.CreateInvoiceParams](t, p.Postgres, "CreateInvoice")
	if in.Number != "INV-2026-00012" || in.Kind != domain.ForPlan || in.SubtotalSantim != 900_000 ||
		in.VatSantim != 135_000 || in.TotalSantim != 1_035_000 || in.CustomerName != "Abay Freight" ||
		*in.CustomerCity != "Addis Ababa" || *in.CreatedBy != almaz.UserID || in.PeriodStart != nil || *in.TenantID != company {
		t.Errorf("the invoice: %+v", in)
	}
	same(t, "the invoice to pay", got.Invoice.Number, in.Number)
	same(t, "an earlier choice's is cancelled", p.Did("VoidOpenPlanInvoices"), true)
	same(t, "nothing changes until it is paid", p.Did("SaveSubscription"), false)
	same(t, "emailed", p.subjects(), "Invoice INV-2026-00012 from Kiflet")
	same(t, "to the one who confirmed their address", p.emailed[0].To, "almaz@abay.et")
	same(t, "recorded", p.actions(), "plan_chosen")
	if v := p.recorded[0].NewValue.(map[string]any); v["change"] != domain.Subscribe || v["plan"] != domain.Business {
		t.Errorf("what was recorded: %v", v)
	}
}

// While nobody has confirmed their address, every admin is told.
func TestEmailUnconfirmed(t *testing.T) {
	p := newPlayed(trying())
	p.Finds["ListContacts"] = []any{store.ListContactsRow{Email: "a@abay.et"}, store.ListContactsRow{Email: "b@abay.et"}}
	if _, err := p.plans().Choose(t.Context(), almaz, domain.Choice{Plan: domain.Starter, Cycle: domain.Annual}); err != nil {
		t.Fatal(err)
	}
	same(t, "emails", len(p.emailed), 2)
}

func TestChooseTheSameAgain(t *testing.T) {
	p := newPlayed(trying())
	waits := owed(domain.ForPlan)
	p.Finds["GetOpenPlanInvoice"] = []any{waits}
	got, err := p.plans().Choose(t.Context(), almaz, domain.Choice{Plan: domain.Business, Cycle: domain.Monthly})
	if err != nil || got.Invoice == nil || got.Invoice.ID != waits.ID {
		t.Fatalf("%+v, %v, want the invoice that waits", got, err)
	}
	same(t, "nothing is issued", p.Did("CreateInvoice"), false)
	same(t, "or cancelled", p.Did("VoidOpenPlanInvoices"), false)
	same(t, "or recorded", p.actions(), "")
}

func TestDowngrade(t *testing.T) {
	p := newPlayed(paying())
	got, err := p.plans().Choose(t.Context(), almaz, domain.Choice{Plan: domain.Starter, Cycle: domain.Annual})
	if err != nil || got.Invoice != nil || got.Message == "" {
		t.Fatalf("%+v, %v", got, err)
	}
	s := databasetest.Last[store.SaveSubscriptionParams](t, p.Postgres, "SaveSubscription")
	if s.Plan != domain.Business || *s.PendingPlan != domain.Starter || *s.PendingCycle != domain.Annual || s.ID != company {
		t.Errorf("saved: %+v", s)
	}
	same(t, "emailed", p.subjects(), "Your plan changes on 31 Dec 2026")
}

// A subscription that runs moves at once when there is nothing to pay.
func TestUpgradeAtTheEnd(t *testing.T) {
	a := paying()
	a.Plan, a.MaxDrivers, a.PeriodEnd = domain.Starter, 10, &now
	p := newPlayed(a)
	got, err := p.plans().Choose(t.Context(), almaz, domain.Choice{Plan: domain.Business, Cycle: domain.Monthly})
	if err != nil || got.Invoice != nil || got.Message != "You're now on the Business plan." {
		t.Fatalf("%+v, %v", got, err)
	}
	same(t, "drivers", databasetest.Last[store.SaveSubscriptionParams](t, p.Postgres, "SaveSubscription").MaxDrivers, 50)
}

func TestChooseRefused(t *testing.T) {
	first := domain.Choice{Plan: domain.Business, Cycle: domain.Monthly}
	p := newPlayed(trying())
	if _, err := p.plans().Choose(t.Context(), hana, first); !errors.Is(err, identity.ErrNotAllowed) || len(p.Ran) > 0 {
		t.Errorf("a dispatcher: %v", err)
	}
	if _, err := p.plans().Choose(t.Context(), almaz, domain.Choice{Plan: "gold", Cycle: domain.Monthly}); err == nil || p.Committed {
		t.Errorf("a plan that there isn't: %v", err)
	}
	delete(p.Finds, "HoldAccount")
	if _, err := p.plans().Choose(t.Context(), almaz, first); !errors.Is(err, tenancy.ErrNoCompany) {
		t.Errorf("a company that there isn't: %v", err)
	}
	do := func(p *played) error {
		_, err := p.plans().Choose(t.Context(), almaz, first)
		return err
	}
	eachFailing(t, func() *played { return newPlayed(trying()) }, do, "HoldAccount", "drivers", "GetOldestDebt",
		"GetOpenPlanInvoice", "VoidOpenPlanInvoices", "NextInvoiceNumber", "CreateInvoice", "ListContacts", "the end")
	down := func(p *played) error {
		_, err := p.plans().Choose(t.Context(), almaz, domain.Choice{Plan: domain.Starter, Cycle: domain.Monthly})
		return err
	}
	eachFailing(t, func() *played { return newPlayed(paying()) }, down, "SaveSubscription", "ListContacts")
}

func TestChoosePlanAtSignUp(t *testing.T) {
	p := newPlayed(trying())
	admin := &identity.Principal{UserID: almaz.UserID, TenantID: company, Role: "admin", Name: "Almaz"}
	id, err := p.plans().ChoosePlan(t.Context(), admin, domain.Starter, domain.Monthly, identity.ClientInfo{IP: "10.0.0.9"})
	if err != nil || id == uuid.Nil || p.recorded[0].IP != "10.0.0.9" {
		t.Errorf("%s, %v, recorded %+v", id, err, p.recorded)
	}
	if id, err = p.plans().ChoosePlan(t.Context(), admin, "gold", domain.Monthly, identity.ClientInfo{}); err == nil || id != uuid.Nil {
		t.Errorf("a plan that there isn't: %s, %v", id, err)
	}
}

func TestOverview(t *testing.T) {
	p := newPlayed(paying())
	p.drivers = 5
	paid, renewal, usage := owed(domain.ForRenewal), owed(domain.ForRenewal), owed(domain.ForTexts)
	paid.Status = domain.InvoicePaid
	p.Finds["ListInvoices"] = []any{usage, renewal, paid}
	p.Finds["GetOldestDebt"] = []any{store.GetOldestDebtRow{Number: renewal.Number, DueAt: now.AddDate(0, 0, -1)}}
	o, err := p.plans().Overview(t.Context(), almaz)
	if err != nil {
		t.Fatal(err)
	}
	if o.Standing.State != domain.PastDue || !o.Running || o.Ending || o.Current().Plan.Code != domain.Business || len(o.Offers) != 3 {
		t.Errorf("%+v", o)
	}
	due := o.ToPay()
	if len(o.Invoices) != 3 || len(due) != 2 || due[0].ID != renewal.ID || due[1].ID != usage.ID {
		t.Errorf("to pay: %+v, want the oldest first", due)
	}

	a := paying()
	a.RenewalCancelledAt = &now
	if o, err = newPlayed(a).plans().Overview(t.Context(), almaz); err != nil || !o.Ending || !o.Running {
		t.Errorf("with renewal off: %+v, %v", o, err)
	}
	if o, err = newPlayed(trying()).plans().Overview(t.Context(), almaz); err != nil || o.Current() != nil || o.Running {
		t.Errorf("on a trial: %+v, %v", o, err)
	}
	if _, err = p.plans().Overview(t.Context(), hana); !errors.Is(err, identity.ErrNotAllowed) {
		t.Errorf("a dispatcher: %v", err)
	}
	eachFailing(t, func() *played { return newPlayed(paying()) }, func(p *played) error {
		_, err := p.plans().Overview(t.Context(), almaz)
		return err
	}, "GetAccount", "drivers", "GetOldestDebt", "GetOpenPlanInvoice", "ListInvoices")
}

func TestStopRenewal(t *testing.T) {
	p := newPlayed(paying())
	said, err := p.plans().StopRenewal(t.Context(), almaz)
	if err != nil || said == "" || !p.Committed {
		t.Fatalf("%q, %v", said, err)
	}
	s := databasetest.Last[store.SaveSubscriptionParams](t, p.Postgres, "SaveSubscription")
	if s.RenewalCancelledAt == nil || !s.PeriodEnd.Equal(*paying().PeriodEnd) {
		t.Errorf("saved: %+v", s)
	}
	same(t, "nothing is cancelled", p.Did("VoidInvoice"), false)
	same(t, "emailed", p.subjects(), "Your plan won't renew")
	same(t, "recorded", p.actions(), "renewal_cancelled")

	// With the renewal unpaid, its invoice goes too, and the plan has ended.
	p = newPlayed(paying())
	unpaid := owed(domain.ForRenewal)
	p.Finds["GetOpenRenewal"] = []any{unpaid}
	if _, err = p.plans().StopRenewal(t.Context(), almaz); err != nil {
		t.Fatal(err)
	}
	same(t, "its invoice is cancelled", databasetest.Last[store.VoidInvoiceParams](t, p.Postgres, "VoidInvoice").ID, unpaid.ID)
	if v := p.recorded[0].NewValue.(map[string]any); v["invoice_voided"] != unpaid.Number || !v["ends"].(time.Time).Equal(*unpaid.PeriodStart) {
		t.Errorf("recorded: %v", v)
	}
}

func TestResumeRenewal(t *testing.T) {
	a := paying()
	a.RenewalCancelledAt = &now
	p := newPlayed(a)
	said, err := p.plans().ResumeRenewal(t.Context(), almaz)
	if err != nil || said != "Your Business plan renews on 31 Dec 2026 as before." || p.actions() != "renewal_resumed" {
		t.Errorf("%q, %v, %s", said, err, p.actions())
	}
	same(t, "saved", databasetest.Last[store.SaveSubscriptionParams](t, p.Postgres, "SaveSubscription").RenewalCancelledAt, nil)
}

func TestRenewalRefused(t *testing.T) {
	stop := func(p *played) error { _, err := p.plans().StopRenewal(t.Context(), almaz); return err }
	resume := func(p *played) error { _, err := p.plans().ResumeRenewal(t.Context(), almaz); return err }
	refused(t, "stopping a trial's", stop(newPlayed(trying())), "There's no subscription renewing to cancel.")
	refused(t, "resuming what renews", resume(newPlayed(paying())), "Your plan already renews.")
	p := newPlayed(paying())
	if _, err := p.plans().StopRenewal(t.Context(), hana); !errors.Is(err, identity.ErrNotAllowed) {
		t.Errorf("a dispatcher stops it: %v", err)
	}
	if _, err := p.plans().ResumeRenewal(t.Context(), hana); !errors.Is(err, identity.ErrNotAllowed) {
		t.Errorf("a dispatcher resumes it: %v", err)
	}
	unpaid := func() *played {
		p := newPlayed(paying())
		p.Finds["GetOpenRenewal"] = []any{owed(domain.ForRenewal)}
		return p
	}
	eachFailing(t, unpaid, stop, "HoldAccount", "GetOpenRenewal", "VoidInvoice", "SaveSubscription", "ListContacts")
	eachFailing(t, func() *played {
		a := paying()
		a.RenewalCancelledAt = &now
		return newPlayed(a)
	}, resume, "HoldAccount", "SaveSubscription")
}

// An invoice for nothing is settled at once.
func TestIssueForNothing(t *testing.T) {
	a := trying()
	a.EnterprisePriceSantim = new(int64(0))
	p := newPlayed(a)
	got, err := p.plans().Choose(t.Context(), almaz, domain.Choice{Plan: domain.Enterprise, Cycle: domain.Monthly})
	if err != nil || got.Invoice == nil {
		t.Fatalf("%+v, %v", got, err)
	}
	same(t, "the plan starts", databasetest.Last[store.SaveSubscriptionParams](t, p.Postgres, "SaveSubscription").Plan, domain.Enterprise)
	same(t, "it is paid", p.Kept("MarkInvoicePaid"), true)
	same(t, "nobody is emailed", p.subjects(), "")
	same(t, "recorded", p.actions(), "invoice_paid plan_chosen")
	same(t, "as the platform's doing", p.recorded[0].UserID, uuid.Nil)
	if len(p.told) != 1 || p.told[0].Kind != live.Invoice || !slices.Equal(p.told[0].Roles, identity.CompanyRoles) {
		t.Errorf("the dashboards were told %+v", p.told)
	}
}
