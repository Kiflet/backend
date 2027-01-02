package domain

import (
	"fmt"
	"strconv"
	"time"

	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/pkg/payments"
)

// Email is what a company's admins are told.
type Email struct {
	Purpose    notify.EmailPurpose
	Subject    string
	Paragraphs []string
}

// Words write billing's emails.
type Words struct {
	// Product is what Kiflet calls itself, and Site its address.
	Product string
	Site    string
	// BankDetails are where to send a bank transfer; "" when transfers aren't accepted.
	BankDetails string
	// Zone is where the companies are.
	Zone *time.Location
}

func (w Words) billingPage() string { return w.Site + "/app/billing" }

func (w Words) invoicePage(i Invoice) string { return w.billingPage() + "/invoices/" + i.ID.String() }

func (w Words) date(t time.Time) string { return date(t, w.Zone) }

// notice is an email that is neither an invoice nor a receipt.
func notice(subject string, paragraphs ...string) Email {
	return Email{Purpose: notify.EmailBilling, Subject: subject, Paragraphs: paragraphs}
}

// Invoice sends an invoice. intro opens it.
func (w Words) Invoice(i Invoice, intro string) Email {
	var said []string
	if intro != "" {
		said = append(said, intro)
	}
	said = append(said, fmt.Sprintf("Invoice %s is for %s including VAT, due on %s. "+
		"Pay it by telebirr or CBE Birr, or see the bank transfer details, here:",
		i.Number, Money(i.Total), w.date(i.DueAt)), w.invoicePage(i))
	if w.BankDetails != "" {
		said = append(said, "To pay by bank transfer: "+w.BankDetails+". Quote "+i.Number+" as the reference.")
	}
	return Email{
		Purpose: notify.EmailInvoice, Subject: fmt.Sprintf("Invoice %s from %s", i.Number, w.Product), Paragraphs: said,
	}
}

// Receipt is an invoice that was paid.
type Receipt struct {
	Invoice Invoice
	At      time.Time
	// By is what people call how it was paid, and Reference the payment's; "" for an invoice
	// with nothing to pay.
	By        string
	Reference string
}

// Receipt says that an invoice was paid, and what that paid for. sub is the subscription as
// it is now.
func (w Words) Receipt(r Receipt, sub Subscription) Email {
	i, how := r.Invoice, ""
	if r.By != "" {
		how = fmt.Sprintf(", by %s (reference %s)", r.By, r.Reference)
	}
	said := []string{fmt.Sprintf("We received %s for invoice %s on %s%s. Thank you.",
		Money(i.Total), i.Number, w.date(r.At), how)}
	switch i.Kind {
	case ForPlan, ForRenewal:
		said = append(said, fmt.Sprintf("Your %s plan is paid for from %s to %s.",
			PlanName(sub.Plan), w.date(orZero(sub.PeriodStart)), w.date(orZero(sub.PeriodEnd))))
	case ForUpgrade:
		said = append(said, fmt.Sprintf("You're now on the %s plan, with up to %d drivers.",
			PlanName(sub.Plan), sub.Drivers))
	}
	said = append(said, "The invoice, marked paid, is here: "+w.invoicePage(i))
	return Email{Purpose: notify.EmailReceipt, Subject: "Receipt for invoice " + i.Number, Paragraphs: said}
}

// Downgraded says that someone chose a cheaper plan.
func (w Words) Downgraded(a Account, by string, o Outcome, cycle string) Email {
	on, from, to := w.date(orZero(a.PeriodEnd)), o.From.Plan.Name, o.To.Plan.Name
	return notice("Your plan changes on "+on,
		fmt.Sprintf("%s asked to move %s from the %s plan to the %s plan. The change happens on %s, when the "+
			"current period ends: the invoice for the next period will be for %s plus VAT.",
			by, a.Name, from, to, on, Money(PeriodPrice(o.To.Monthly, cycle))),
		"To cancel it, choose "+from+" again on the Billing page: "+w.billingPage())
}

// Stopped is the answer to turning renewal off, and the email about it. sub is the
// subscription as it became, and cancelled the invoice that went with it; nil for none.
func (w Words) Stopped(a Account, by string, sub Subscription, cancelled *Invoice) (string, Email) {
	plan, ends := PlanName(a.Plan), w.date(orZero(sub.PeriodEnd))
	const readOnly = "the account is %sread-only: shipments on the road carry on and nothing is deleted, but booking " +
		"shipments and adding drivers wait until a plan is chosen again."
	if cancelled != nil {
		return fmt.Sprintf("Your %s plan has ended and invoice %s is cancelled. "+
				"The account is read-only until you choose a plan again.", plan, cancelled.Number),
			notice("Your plan won't renew",
				fmt.Sprintf("%s turned off renewal of %s's %s plan. Invoice %s, for the period from %s, is cancelled: "+
					"there is nothing to pay on it.", by, a.Name, plan, cancelled.Number, ends),
				"The plan ended on "+ends+", the end of the last period paid for, so "+fmt.Sprintf(readOnly, "now "),
				w.billingPage())
	}
	return fmt.Sprintf("Your %s plan won't renew. It runs until %s; after that the account is read-only "+
			"until you choose a plan again.", plan, ends),
		notice("Your plan won't renew",
			fmt.Sprintf("%s turned off renewal of %s's %s plan. It runs until %s and no invoice will be issued "+
				"for after that.", by, a.Name, plan, ends),
			"From "+ends+" "+fmt.Sprintf(readOnly, "")+
				" Until then, renewal can be turned back on on the Billing page.",
			w.billingPage())
}

// Resumed is the answer to turning renewal back on.
func (w Words) Resumed(a Account) string {
	return fmt.Sprintf("Your %s plan renews on %s as before.", PlanName(a.Plan), w.date(orZero(a.PeriodEnd)))
}

// Refund is money that the operator sent back.
type Refund struct {
	Payment Payment
	// Asked is what the invoice asks for.
	Asked int64
	// Reference is the refund's own.
	Reference string
}

// Note is what is kept with the payment.
func (w Words) Note(r Refund, now time.Time) string {
	return fmt.Sprintf("Refunded on %s, reference %s.", w.date(now), r.Reference)
}

// Refunded says that a payment was sent back, and why.
func (w Words) Refunded(r Refund) Email {
	p := r.Payment
	why := fmt.Sprintf("invoice %s had already been paid or cancelled when it arrived", p.InvoiceNumber)
	if p.Amount != r.Asked {
		why = fmt.Sprintf("it wasn't the %s invoice %s asks for", Money(r.Asked), p.InvoiceNumber)
	}
	return notice("Refund of "+Money(p.Amount),
		fmt.Sprintf("We've sent back the %s paid on %s (reference %s): %s. The refund's reference is %s.",
			Money(p.Amount), w.date(orZero(p.CompletedAt)), p.Reference, why, r.Reference))
}

// Cancelled says that the operator cancelled an invoice, and why if they said.
func (Words) Cancelled(i Invoice, reason string) Email {
	said := []string{fmt.Sprintf("Invoice %s for %s has been cancelled: there is nothing to pay on it.",
		i.Number, Money(i.Total))}
	if reason != "" {
		said = append(said, "Reason: "+reason)
	}
	return notice("Invoice "+i.Number+" cancelled", said...)
}

// TrialExtended says that the operator gave a company more days on its trial.
func (w Words) TrialExtended(ends time.Time) Email {
	return notice("Your free trial is extended",
		fmt.Sprintf("Your free trial of %s now ends on %s. Everything works as before until then.",
			w.Product, moment(ends, w.Zone)),
		"Plans and prices are on the Billing page: "+w.billingPage())
}

// EnterpriseTerms sends a company the terms that the operator offers it.
func (w Words) EnterpriseTerms(a Account) Email {
	enterprise, _ := PlanOf(Enterprise)
	t := a.paidTerms(enterprise)
	next := "To take them up, choose Enterprise on the Billing page: " + w.billingPage()
	if a.Plan == Enterprise {
		next = "The new limits apply now, and the new price from your next billing period."
	}
	return notice("Your Enterprise terms",
		fmt.Sprintf("We've set up Enterprise terms for %s: %s a month plus VAT, for up to %d drivers and %d texts "+
			"a month (%s a year if billed annually).",
			a.Name, Money(t.Monthly), t.Drivers, t.Texts, Money(PeriodPrice(t.Monthly, Annual))), next)
}

// Reminder is an email sent once for each trial or debt that it is about.
type Reminder struct {
	// Kind is what it reminds of, and Episode which one: the end of the trial, so that an
	// extended one is told of again, or the invoice.
	Kind    string
	Episode string
	Email   Email
}

// What a company is reminded of. The names are stored.
const (
	trialEndsIn3Days = "trial_3d"
	trialEndsIn1Day  = "trial_1d"
	trialHasEnded    = "trial_ended"
	debtOverdue      = "overdue"
	debtReadOnly     = "read_only"
)

// TrialReminder is how long before a trial ends the company is first told.
const TrialReminder = 3 * 24 * time.Hour

// TrialEnds reminds a company that its trial ends soon, or has ended.
func (w Words) TrialEnds(a Account, now time.Time) Reminder {
	ends, starter := orZero(a.TrialEnds), Plans[1]
	r := Reminder{Kind: trialEndsIn3Days, Episode: strconv.FormatInt(ends.Unix(), 10)}
	if !now.Before(ends) {
		r.Kind = trialHasEnded
		r.Email = notice("Your free trial has ended",
			fmt.Sprintf("Your free trial of %s ended on %s, so %s's account is read-only: shipments already on the "+
				"road carry on and nothing is deleted, but booking new shipments and adding drivers wait until you "+
				"choose a plan.", w.Product, moment(ends, w.Zone), a.Name),
			"Plans start at "+Money(starter.Monthly)+" a month plus VAT: "+w.billingPage())
		return r
	}
	subject := "Your free trial ends on " + w.date(ends)
	if ends.Sub(now) <= 24*time.Hour {
		r.Kind, subject = trialEndsIn1Day, "Your free trial ends tomorrow"
		if ends.In(w.Zone).YearDay() == now.In(w.Zone).YearDay() {
			subject = "Your free trial ends today"
		}
	}
	r.Email = notice(subject,
		fmt.Sprintf("Your free trial of %s ends on %s. To keep booking shipments after that, choose a plan: "+
			"from %s a month plus VAT.", w.Product, moment(ends, w.Zone), Money(starter.Monthly)),
		w.billingPage())
	return r
}

// Owes reminds a company of a debt past its due date: that it will make the company
// read-only, or has.
func (w Words) Owes(i Invoice, now time.Time) Reminder {
	pay := "Pay it here: " + w.invoicePage(i)
	if now.Before(i.readOnlyAt()) {
		return Reminder{Kind: debtOverdue, Episode: i.Number, Email: notice("Invoice "+i.Number+" is overdue",
			fmt.Sprintf("Invoice %s for %s was due on %s and is still unpaid. If it is not paid by %s, your account "+
				"becomes read-only: shipments on the road carry on, but booking new ones waits until it is paid.",
				i.Number, Money(i.Total), w.date(i.DueAt), moment(i.readOnlyAt(), w.Zone)), pay)}
	}
	return Reminder{Kind: debtReadOnly, Episode: i.Number, Email: notice("Your account is read-only",
		fmt.Sprintf("Invoice %s for %s is still unpaid, so your account is now read-only: shipments already on the "+
			"road carry on and nothing is deleted, but booking new shipments and adding drivers wait until it is paid.",
			i.Number, Money(i.Total)), pay)}
}

// Description is what a provider shows the payer of an invoice.
func (w Words) Description(number string) string { return w.Product + " invoice " + number }

// Charge is a try at paying an invoice at a provider's checkout, whose own address is the
// provider's code.
func (w Words) Charge(p Payment, company string) payments.Charge {
	return payments.Charge{
		Reference: p.Reference, Amount: p.Amount, Description: w.Description(p.InvoiceNumber) + " for " + company,
		NotifyURL: w.Site + "/api/callbacks/payments/" + p.Provider + "/notify",
		ReturnURL: w.billingPage() + "/payments/" + p.ID.String(),
		Timeout:   PromptLasts,
	}
}
