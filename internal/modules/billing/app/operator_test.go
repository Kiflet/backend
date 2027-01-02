package app

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/billing/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/database/databasetest"
)

func (p *played) operator() *Operator { return NewOperator(p.books()) }

// seen is a company with an invoice, which the operator looks at.
func seen(i store.Invoice) *played {
	p := owing(i)
	p.Finds["FindInvoice"] = []any{store.FindInvoiceRow{Invoice: i, Company: "Abay Freight"}}
	return p
}

func TestOnlyTheOperator(t *testing.T) {
	p := newPlayed(paying())
	o, ctx, id := p.operator(), t.Context(), uuid.New()
	for name, do := range map[string]func() error{
		"read an invoice":    func() error { _, err := o.Invoice(ctx, almaz, id); return err },
		"list invoices":      func() error { _, err := o.InvoicesOf(ctx, almaz, company); return err },
		"record a transfer":  func() error { return o.MarkPaid(ctx, almaz, id, "FT1", "") },
		"record a refund":    func() error { return o.MarkRefunded(ctx, almaz, id, "FT1") },
		"cancel an invoice":  func() error { return o.CancelInvoice(ctx, almaz, id, "") },
		"extend a trial":     func() error { return o.ExtendTrial(ctx, almaz, company, 7) },
		"offer Enterprise":   func() error { return o.SetOffer(ctx, almaz, company, domain.Offer{}) },
		"withdraw an offer":  func() error { return o.WithdrawOffer(ctx, almaz, company) },
		"see the money":      func() error { _, err := o.Money(ctx, almaz); return err },
		"list the companies": func() error { _, err := o.Companies(ctx, almaz, ""); return err },
		"see a company":      func() error { _, err := o.Company(ctx, almaz, company); return err },
	} {
		if err := do(); !errors.Is(err, identity.ErrNotAllowed) || len(p.Ran) > 0 {
			t.Errorf("a company's admin may %s: %v", name, err)
		}
	}
}

func TestOperatorReads(t *testing.T) {
	i := owed(domain.ForRenewal)
	p := seen(i)
	got, err := p.operator().Invoice(t.Context(), kebede, i.ID)
	if err != nil || got.ID != i.ID || got.CompanyName != "Abay Freight" || len(got.Payments) != 1 {
		t.Errorf("an invoice: %+v, %v", got, err)
	}
	_, err = newPlayed(paying()).operator().Invoice(t.Context(), kebede, i.ID)
	refused(t, "one that there isn't", err, "Invoice not found.")
	p.Finds["ListInvoices"] = []any{i, i}
	list, err := p.operator().InvoicesOf(t.Context(), kebede, company)
	if err != nil || len(list) != 2 || *databasetest.Last[store.ListInvoicesParams](t, p.Postgres, "ListInvoices").TenantID != company {
		t.Errorf("a company's: %+v, %v", list, err)
	}
}

func TestMarkPaid(t *testing.T) {
	i := owed(domain.ForRenewal)
	p := seen(i)
	if err := p.operator().MarkPaid(t.Context(), kebede, i.ID, " ft 123 ", " by the branch "); err != nil {
		t.Fatal(err)
	}
	made := databasetest.Last[store.CreatePaymentParams](t, p.Postgres, "CreatePayment")
	if made.Reference != "BANK-FT123" || made.Provider != domain.Bank || made.AmountSantim != i.TotalSantim ||
		*made.Note != "by the branch" || *made.RecordedBy != kebede.UserID || made.Status != domain.PaymentPaid {
		t.Errorf("the transfer: %+v", made)
	}
	same(t, "the invoice is paid", p.Kept("MarkInvoicePaid"), true)
	same(t, "the receipt", p.subjects(), "Receipt for invoice INV-2026-00007")
	same(t, "recorded", p.actions(), "invoice_marked_paid invoice_paid")
	if p.recorded[0].TenantID != kebede.TenantID || p.recorded[1].TenantID != company || p.recorded[1].UserID != kebede.UserID {
		t.Errorf("recorded %+v; want it in the platform's log, then in the company's", p.recorded)
	}
}

func TestMarkPaidRefused(t *testing.T) {
	i := owed(domain.ForRenewal)
	mark := func(p *played, reference string) error {
		return p.operator().MarkPaid(t.Context(), kebede, i.ID, reference, "")
	}
	gone, paid := i, i
	gone.TenantID, paid.Status = nil, domain.InvoicePaid
	refused(t, "no reference", mark(seen(i), " "), "Enter the bank's reference for the transfer.")
	refused(t, "no invoice", mark(newPlayed(paying()), "FT1"), "Invoice not found.")
	refused(t, "a company that is gone", mark(seen(gone), "FT1"), "This invoice's company has been deleted.")
	refused(t, "paid already", mark(seen(paid), "FT1"), "Invoice INV-2026-00007 is already paid.")
	p := seen(i)
	p.Fails["CreatePayment"] = &pgconn.PgError{Code: "23505", ConstraintName: "payments_reference_key"}
	refused(t, "recorded already", mark(p, "FT1"), "A transfer with this reference is already recorded.")
	eachFailing(t, func() *played { return seen(i) }, func(p *played) error { return mark(p, "FT1") },
		"FindInvoice", "HoldAccount", "HoldInvoice", "CreatePayment", "MarkInvoicePaid", "the end")
}

func TestMarkRefunded(t *testing.T) {
	i := owed(domain.ForRenewal)
	start := func(change func(*store.Payment)) *played {
		pay := waiting(i)
		pay.Status, pay.RefundDue, pay.CompletedAt = domain.PaymentPaid, true, &now
		change(&pay)
		p := newPlayed(paying())
		p.Finds["HoldPayment"] = []any{store.HoldPaymentRow{Payment: pay, InvoiceNumber: i.Number, InvoiceTotal: i.TotalSantim}}
		return p
	}
	asIs := func(*store.Payment) {}
	refund := func(p *played) error { return p.operator().MarkRefunded(t.Context(), kebede, uuid.New(), "ft 9") }
	p := start(asIs)
	if err := refund(p); err != nil {
		t.Fatal(err)
	}
	in := databasetest.Last[store.MarkPaymentRefundedParams](t, p.Postgres, "MarkPaymentRefunded")
	if *in.RefundReference != "FT9" || *in.Note != "Refunded on 11 Dec 2026, reference FT9." {
		t.Errorf("the refund: %+v", in)
	}
	same(t, "emailed", p.subjects(), "Refund of ETB 10,350.00")
	same(t, "recorded", p.actions(), "payment_refunded")

	p = start(func(pay *store.Payment) { pay.TenantID = nil })
	if err := refund(p); err != nil || len(p.emailed) > 0 || !p.Kept("MarkPaymentRefunded") {
		t.Errorf("a company that is gone: %v", err)
	}
	refused(t, "no reference", p.operator().MarkRefunded(t.Context(), kebede, uuid.New(), ""),
		"Enter the reference of the refund transfer.")
	refused(t, "no payment", refund(newPlayed(paying())), "Payment not found.")
	refused(t, "nothing to refund", refund(start(func(pay *store.Payment) { pay.RefundDue = false })),
		"This payment isn't waiting for a refund.")
	eachFailing(t, func() *played { return start(asIs) }, refund, "HoldPayment", "MarkPaymentRefunded", "ListContacts")
}

func TestCancelInvoice(t *testing.T) {
	i := owed(domain.ForRenewal)
	cancel := func(p *played) error { return p.operator().CancelInvoice(t.Context(), kebede, i.ID, " A mistake ") }
	p := seen(i)
	if err := cancel(p); err != nil || !p.Kept("VoidInvoice") {
		t.Fatal(err)
	}
	same(t, "emailed", p.subjects(), "Invoice INV-2026-00007 cancelled")
	same(t, "the reason", p.emailed[0].Paragraphs[1], "Reason: A mistake")
	same(t, "recorded", p.actions(), "invoice_voided")

	p = seen(i)
	p.Changes["VoidInvoice"] = 0
	refused(t, "one that isn't open", cancel(p), "Only an unpaid invoice can be cancelled.")
	refused(t, "one that there isn't", cancel(newPlayed(paying())), "Invoice not found.")
	gone := i
	gone.TenantID = nil
	p = seen(gone)
	if err := cancel(p); err != nil || len(p.emailed) > 0 {
		t.Errorf("a company that is gone: %v", err)
	}
	eachFailing(t, func() *played { return seen(i) }, cancel, "FindInvoice", "VoidInvoice", "ListContacts")
}

func TestExtendTrial(t *testing.T) {
	extend := func(p *played) error { return p.operator().ExtendTrial(t.Context(), kebede, company, 7) }
	p := newPlayed(trying())
	if err := extend(p); err != nil || !p.Committed {
		t.Fatal(err)
	}
	same(t, "it ends", databasetest.Last[store.SetTrialEndParams](t, p.Postgres, "SetTrialEnd").TrialEndsAt.Equal(now.AddDate(0, 0, 12)), true)
	same(t, "emailed", p.subjects(), "Your free trial is extended")
	same(t, "recorded", p.actions(), "trial_extended")
	refused(t, "one that pays", extend(newPlayed(paying())), "Abay Freight is not on a free trial.")
	p = newPlayed(trying())
	refused(t, "too many days", p.operator().ExtendTrial(t.Context(), kebede, company, 91), "Extend by 1 to 90 days.")
	same(t, "without looking the company up", len(p.Ran), 0)
	eachFailing(t, func() *played { return newPlayed(trying()) }, extend, "HoldAccount", "SetTrialEnd", "ListContacts")
}

func TestSetOffer(t *testing.T) {
	terms := domain.Offer{Monthly: 5_000_000, Drivers: new(int32(200)), Texts: new(int32(4000))}
	offer := func(p *played) error { return p.operator().SetOffer(t.Context(), kebede, company, terms) }
	p := newPlayed(paying())
	if err := offer(p); err != nil || p.Did("SaveSubscription") {
		t.Fatalf("%v; want nothing to change until it takes them up", err)
	}
	if in := databasetest.Last[store.SetOfferParams](t, p.Postgres, "SetOffer"); *in.PriceSantim != 5_000_000 || *in.MaxDrivers != 200 || *in.SmsQuota != 4000 {
		t.Errorf("the offer: %+v", in)
	}
	same(t, "emailed", p.subjects(), "Your Enterprise terms")
	same(t, "recorded", p.actions(), "enterprise_offer_set")

	on := paying()
	on.Plan = domain.Enterprise
	p = newPlayed(on)
	if err := offer(p); err != nil {
		t.Fatal(err)
	}
	same(t, "one that has them gets the new limits", databasetest.Last[store.SaveSubscriptionParams](t, p.Postgres, "SaveSubscription").MaxDrivers, 200)
	eachFailing(t, func() *played { return newPlayed(on) }, offer, "HoldAccount", "SetOffer", "SaveSubscription", "ListContacts")
	refused(t, "the platform itself", p.operator().SetOffer(t.Context(), kebede, kebede.TenantID, terms),
		"The platform's own account doesn't pay.")
}

func TestWithdrawOffer(t *testing.T) {
	withdraw := func(p *played) error { return p.operator().WithdrawOffer(t.Context(), kebede, company) }
	chose := func(plan string) *played {
		p, i := newPlayed(paying()), owed(domain.ForUpgrade)
		i.Plan = plan
		p.Finds["GetOpenPlanInvoice"] = []any{i}
		return p
	}
	p := chose(domain.Enterprise)
	if err := withdraw(p); err != nil || !p.Kept("VoidOpenPlanInvoices") {
		t.Errorf("%v; want its invoice cancelled", err)
	}
	same(t, "the terms", databasetest.Last[store.SetOfferParams](t, p.Postgres, "SetOffer").PriceSantim, nil)
	same(t, "recorded", p.actions(), "enterprise_offer_withdrawn")
	p = chose(domain.Business)
	if err := withdraw(p); err != nil || p.Did("VoidOpenPlanInvoices") {
		t.Errorf("%v; want another plan's invoice kept", err)
	}
	on := paying()
	on.Plan = domain.Enterprise
	refused(t, "one that is on it", withdraw(newPlayed(on)),
		"Abay Freight is on Enterprise: change its terms rather than withdrawing them.")
	eachFailing(t, func() *played { return chose(domain.Enterprise) }, withdraw, "GetOpenPlanInvoice", "VoidOpenPlanInvoices", "SetOffer")
}

func TestMoney(t *testing.T) {
	late, fresh := owed(domain.ForRenewal), owed(domain.ForPlan)
	late.DueAt = now.AddDate(0, 0, -1)
	pay := waiting(late)
	start := func() *played {
		p := newPlayed(paying())
		p.Finds["ListPaying"] = []any{
			store.ListPayingRow{Plan: domain.Business, BillingCycle: domain.Monthly},
			store.ListPayingRow{Plan: domain.Enterprise, BillingCycle: domain.Monthly, EnterprisePriceSantim: new(int64(5_000_000))},
		}
		p.Finds["SumPaidSince"] = []any{int64(700)}
		p.Finds["ListOpenInvoices"] = []any{
			store.ListOpenInvoicesRow{Invoice: late, Company: "Abay Freight"}, store.ListOpenInvoicesRow{Invoice: fresh, Company: "Awash"},
		}
		p.Finds["ListRecentPayments"] = []any{store.ListRecentPaymentsRow{Payment: pay, InvoiceNumber: "INV-1", Company: "Abay Freight"}}
		p.Finds["ListRefundsDue"] = []any{store.ListRefundsDueRow{Payment: pay, InvoiceNumber: "INV-1", Company: "Abay Freight"}}
		return p
	}
	p := start()
	got, err := p.operator().Money(t.Context(), kebede)
	if err != nil {
		t.Fatal(err)
	}
	if got.Paying != 2 || got.Recurring != 5_900_000 || got.Collected != 700 || got.Owed != 2*late.TotalSantim || got.Overdue != 1 ||
		len(got.Unpaid) != 2 || got.Unpaid[1].CompanyName != "Awash" || len(got.Payments) != 1 || len(got.Refunds) != 1 ||
		got.Refunds[0].CompanyName != "Abay Freight" {
		t.Errorf("%+v", got)
	}
	eachFailing(t, start, func(p *played) error { _, err := p.operator().Money(t.Context(), kebede); return err },
		"ListPaying", "SumPaidSince", "ListOpenInvoices", "ListRecentPayments", "ListRefundsDue")
}
