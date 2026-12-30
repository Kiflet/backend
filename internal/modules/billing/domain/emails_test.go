package domain

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/pkg/payments"
)

var (
	words = Words{
		Product: "Kiflet", Site: "https://kiflet.et", BankDetails: "Commercial Bank of Ethiopia, account 1000", Zone: addis,
	}
	id = uuid.MustParse("0191d5a0-0000-7000-8000-000000000001")
)

const page = "https://kiflet.et/app/billing"

// says checks an email's words.
func says(t *testing.T, name string, got Email, purpose notify.EmailPurpose, subject string, paragraphs ...string) {
	t.Helper()
	if got.Purpose != purpose || got.Subject != subject || !slices.Equal(got.Paragraphs, paragraphs) {
		t.Errorf("%s: %s, %q\n%q\nwant %s, %q\n%q", name, got.Purpose, got.Subject, got.Paragraphs, purpose, subject, paragraphs)
	}
}

func TestInvoiceEmail(t *testing.T) {
	i := Invoice{ID: id, Number: "INV-2026-00012", Total: 1_035_000, DueAt: now}
	const asks = "Invoice INV-2026-00012 is for ETB 10,350.00 including VAT, due on 11 Dec 2026. " +
		"Pay it by telebirr or CBE Birr, or see the bank transfer details, here:"
	at := page + "/invoices/" + id.String()
	says(t, "an invoice", words.Invoice(i, "Your plan renews."), notify.EmailInvoice, "Invoice INV-2026-00012 from Kiflet",
		"Your plan renews.", asks, at,
		"To pay by bank transfer: Commercial Bank of Ethiopia, account 1000. Quote INV-2026-00012 as the reference.")
	noBank := words
	noBank.BankDetails = ""
	says(t, "without transfers", noBank.Invoice(i, ""), notify.EmailInvoice, "Invoice INV-2026-00012 from Kiflet", asks, at)
}

func TestReceiptEmail(t *testing.T) {
	r := Receipt{
		Invoice: Invoice{ID: id, Number: "INV-1", Total: 287_500, Kind: ForRenewal}, At: now,
		By: "telebirr", Reference: "PAY-ABC",
	}
	const thanks = "We received ETB 2,875.00 for invoice INV-1 on 11 Dec 2026, by telebirr (reference PAY-ABC). Thank you."
	at := "The invoice, marked paid, is here: " + page + "/invoices/" + id.String()
	sub := paying().Subscription
	says(t, "a renewal", words.Receipt(r, sub), notify.EmailReceipt, "Receipt for invoice INV-1", thanks,
		"Your Business plan is paid for from 1 Dec 2026 to 31 Dec 2026.", at)
	r.Invoice.Kind = ForUpgrade
	says(t, "an upgrade", words.Receipt(r, sub), notify.EmailReceipt, "Receipt for invoice INV-1", thanks,
		"You're now on the Business plan, with up to 50 drivers.", at)
	r.Invoice.Kind, r.By = ForTexts, ""
	says(t, "texts", words.Receipt(r, Subscription{}), notify.EmailReceipt, "Receipt for invoice INV-1",
		"We received ETB 2,875.00 for invoice INV-1 on 11 Dec 2026. Thank you.", at)
}

func TestDowngradedEmail(t *testing.T) {
	a := paying()
	says(t, "a downgrade", words.Downgraded(a, "Selam", choose(t, at(a), Starter, Annual), Annual), notify.EmailBilling,
		"Your plan changes on 31 Dec 2026",
		"Selam asked to move Abay Freight from the Business plan to the Starter plan. The change happens on 31 Dec 2026, "+
			"when the current period ends: the invoice for the next period will be for ETB 25,000.00 plus VAT.",
		"To cancel it, choose Business again on the Billing page: "+page)
}

func TestStoppedAndResumed(t *testing.T) {
	a := paying()
	said, email := words.Stopped(a, "Selam", a.Subscription, nil)
	same(t, "the answer", said, "Your Business plan won't renew. It runs until 31 Dec 2026; after that the account is "+
		"read-only until you choose a plan again.")
	says(t, "a plan that runs on", email, notify.EmailBilling, "Your plan won't renew",
		"Selam turned off renewal of Abay Freight's Business plan. It runs until 31 Dec 2026 and no invoice will be issued "+
			"for after that.",
		"From 31 Dec 2026 the account is read-only: shipments on the road carry on and nothing is deleted, but booking "+
			"shipments and adding drivers wait until a plan is chosen again. Until then, renewal can be turned back on on "+
			"the Billing page.",
		page)

	sub := a.Subscription
	sub.PeriodEnd = a.PeriodStart
	said, email = words.Stopped(a, "Selam", sub, &Invoice{Number: "INV-1"})
	same(t, "the answer when it ends", said, "Your Business plan has ended and invoice INV-1 is cancelled. "+
		"The account is read-only until you choose a plan again.")
	says(t, "a plan that ends", email, notify.EmailBilling, "Your plan won't renew",
		"Selam turned off renewal of Abay Freight's Business plan. Invoice INV-1, for the period from 1 Dec 2026, is "+
			"cancelled: there is nothing to pay on it.",
		"The plan ended on 1 Dec 2026, the end of the last period paid for, so the account is now read-only: shipments on "+
			"the road carry on and nothing is deleted, but booking shipments and adding drivers wait until a plan is chosen "+
			"again.",
		page)
	same(t, "resumed", words.Resumed(a), "Your Business plan renews on 31 Dec 2026 as before.")
}

func TestOperatorEmails(t *testing.T) {
	r := Refund{
		Payment: Payment{Amount: 287_500, InvoiceNumber: "INV-1", Reference: "PAY-ABC", CompletedAt: &now},
		Asked:   287_500, Reference: "FT1",
	}
	same(t, "what is kept", words.Note(r, now), "Refunded on 11 Dec 2026, reference FT1.")
	says(t, "money that came twice", words.Refunded(r), notify.EmailBilling, "Refund of ETB 2,875.00",
		"We've sent back the ETB 2,875.00 paid on 11 Dec 2026 (reference PAY-ABC): invoice INV-1 had already been paid or "+
			"cancelled when it arrived. The refund's reference is FT1.")
	r.Asked = 100
	says(t, "the wrong amount", words.Refunded(r), notify.EmailBilling, "Refund of ETB 2,875.00",
		"We've sent back the ETB 2,875.00 paid on 11 Dec 2026 (reference PAY-ABC): it wasn't the ETB 1.00 invoice INV-1 "+
			"asks for. The refund's reference is FT1.")

	i := Invoice{Number: "INV-1", Total: 287_500}
	const cancelled = "Invoice INV-1 for ETB 2,875.00 has been cancelled: there is nothing to pay on it."
	says(t, "a cancelled invoice", words.Cancelled(i, ""), notify.EmailBilling, "Invoice INV-1 cancelled", cancelled)
	says(t, "with the reason", words.Cancelled(i, "A mistake"), notify.EmailBilling, "Invoice INV-1 cancelled",
		cancelled, "Reason: A mistake")

	says(t, "a longer trial", words.TrialExtended(now), notify.EmailBilling, "Your free trial is extended",
		"Your free trial of Kiflet now ends on 11 Dec 2026 at 09:30. Everything works as before until then.",
		"Plans and prices are on the Billing page: "+page)

	a := paying()
	a.Offer = &Offer{Monthly: 5_000_000, Drivers: new(int32(200)), Texts: new(int32(4000))}
	const terms = "We've set up Enterprise terms for Abay Freight: ETB 50,000.00 a month plus VAT, for up to 200 drivers " +
		"and 4000 texts a month (ETB 500,000.00 a year if billed annually)."
	says(t, "an offer", words.EnterpriseTerms(a), notify.EmailBilling, "Your Enterprise terms", terms,
		"To take them up, choose Enterprise on the Billing page: "+page)
	a.Plan = Enterprise
	says(t, "new terms", words.EnterpriseTerms(a), notify.EmailBilling, "Your Enterprise terms", terms,
		"The new limits apply now, and the new price from your next billing period.")
}

func TestTrialReminders(t *testing.T) {
	a := trying()
	for _, c := range []struct {
		name    string
		ends    time.Time
		kind    string
		subject string
	}{
		{"in three days", now.AddDate(0, 0, 3), "trial_3d", "Your free trial ends on 14 Dec 2026"},
		{"tomorrow", now.Add(24 * time.Hour), "trial_1d", "Your free trial ends tomorrow"},
		{"today", now.Add(2 * time.Hour), "trial_1d", "Your free trial ends today"},
		{"now", now, "trial_ended", "Your free trial has ended"},
	} {
		a.TrialEnds = &c.ends
		// The job's clock is in UTC.
		r := words.TrialEnds(a, now.UTC())
		if r.Kind != c.kind || r.Email.Subject != c.subject || len(r.Episode) != len("1796970600") {
			t.Errorf("a trial that ends %s: %s, %q, %s", c.name, r.Kind, r.Email.Subject, r.Episode)
		}
	}
	says(t, "one that has ended", words.TrialEnds(a, now).Email, notify.EmailBilling, "Your free trial has ended",
		"Your free trial of Kiflet ended on 11 Dec 2026 at 09:30, so Awash Movers's account is read-only: shipments "+
			"already on the road carry on and nothing is deleted, but booking new shipments and adding drivers wait until "+
			"you choose a plan.",
		"Plans start at ETB 2,500.00 a month plus VAT: "+page)
	a.TrialEnds = new(now.AddDate(0, 0, 3))
	says(t, "one that ends soon", words.TrialEnds(a, now).Email, notify.EmailBilling, "Your free trial ends on 14 Dec 2026",
		"Your free trial of Kiflet ends on 14 Dec 2026 at 09:30. To keep booking shipments after that, choose a plan: "+
			"from ETB 2,500.00 a month plus VAT.", page)
}

func TestDebtReminders(t *testing.T) {
	i := Invoice{ID: id, Number: "INV-1", Total: 287_500, DueAt: now.AddDate(0, 0, -1)}
	at := "Pay it here: " + page + "/invoices/" + id.String()
	r := words.Owes(i, now)
	same(t, "its kind", r.Kind+" "+r.Episode, "overdue INV-1")
	says(t, "a debt", r.Email, notify.EmailBilling, "Invoice INV-1 is overdue",
		"Invoice INV-1 for ETB 2,875.00 was due on 10 Dec 2026 and is still unpaid. If it is not paid by "+
			"17 Dec 2026 at 09:30, your account becomes read-only: shipments on the road carry on, but booking new ones "+
			"waits until it is paid.", at)
	i.DueAt = now.AddDate(0, 0, -GraceDays)
	r = words.Owes(i, now)
	same(t, "its kind", r.Kind+" "+r.Episode, "read_only INV-1")
	says(t, "one long unpaid", r.Email, notify.EmailBilling, "Your account is read-only",
		"Invoice INV-1 for ETB 2,875.00 is still unpaid, so your account is now read-only: shipments already on the road "+
			"carry on and nothing is deleted, but booking new shipments and adding drivers wait until it is paid.", at)
}

func TestCharge(t *testing.T) {
	got := words.Charge(Payment{ID: id, Provider: "telebirr", Reference: "PAY-ABC", Amount: 287_500, InvoiceNumber: "INV-1"},
		"Abay Freight")
	same(t, "what the provider is asked", got, payments.Charge{
		Reference: "PAY-ABC", Amount: 287_500, Description: "Kiflet invoice INV-1 for Abay Freight",
		NotifyURL: "https://kiflet.et/api/callbacks/payments/telebirr/notify",
		ReturnURL: page + "/payments/" + id.String(), Timeout: 30 * time.Minute,
	})
}
