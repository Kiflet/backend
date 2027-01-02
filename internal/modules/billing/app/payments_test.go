package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/billing/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/database/databasetest"
	"github.com/kiflet/backend/internal/platform/live"
	"github.com/kiflet/backend/pkg/payments"
)

// till plays telebirr: a checkout, which can be asked how a payment went.
type till struct {
	charged payments.Charge
	asked   []string
	says    payments.Notification
	done    bool
	err     error
}

func (*till) Code() string        { return "telebirr" }
func (*till) Label() string       { return "telebirr" }
func (*till) Mock() bool          { return false }
func (*till) Flow() payments.Flow { return payments.FlowCheckout }

func (l *till) Start(_ context.Context, c payments.Charge) (payments.Checkout, error) {
	l.charged = c
	return payments.Checkout{ProviderRef: "TB1", RedirectURL: "https://telebirr.example/pay"}, l.err
}

func (l *till) Query(_ context.Context, reference string) (payments.Notification, bool, error) {
	l.asked = append(l.asked, reference)
	return l.says, l.done, l.err
}

// phoneOnly plays CBE Birr, which people pay from their phone.
type phoneOnly struct{}

func (phoneOnly) Code() string        { return "cbebirr" }
func (phoneOnly) Label() string       { return "CBE Birr" }
func (phoneOnly) Mock() bool          { return true }
func (phoneOnly) Flow() payments.Flow { return payments.FlowReference }

func (p *played) ledger(providers ...payments.Provider) *Ledger {
	return NewLedger(p.books(providers...))
}

// waiting is a payment that waits for its payer.
func waiting(i store.Invoice) store.Payment {
	return store.Payment{
		ID: uuid.New(), TenantID: i.TenantID, InvoiceID: i.ID, Provider: "telebirr", Reference: "PAY-ABC",
		AmountSantim: i.TotalSantim, Status: domain.PaymentPending, CreatedAt: now,
	}
}

// owing is a company with an invoice, and a payment that waits for it.
func owing(i store.Invoice) *played {
	p := newPlayed(paying())
	for _, q := range []string{"GetInvoice", "HoldInvoice", "GetInvoiceByNumber", "HoldInvoiceByNumber"} {
		p.Finds[q] = []any{i}
	}
	pay := waiting(i)
	p.Finds["HoldPaymentByReference"] = []any{pay}
	p.Finds["ListPaymentsByInvoice"] = []any{pay}
	p.Finds["GetPayment"] = []any{store.GetPaymentRow{Payment: pay, InvoiceNumber: i.Number}}
	return p
}

func TestGetInvoice(t *testing.T) {
	i := owed(domain.ForRenewal)
	p := owing(i)
	got, err := NewInvoices(p.books()).Get(t.Context(), almaz, i.ID)
	if err != nil || got.ID != i.ID || len(got.Payments) != 1 || got.Payments[0].Reference != "PAY-ABC" {
		t.Errorf("%+v, %v", got, err)
	}
	same(t, "asked for the company's", *databasetest.Last[store.GetInvoiceParams](t, p.Postgres, "GetInvoice").TenantID, company)
	if _, err = NewInvoices(p.books()).Get(t.Context(), hana, i.ID); !errors.Is(err, identity.ErrNotAllowed) {
		t.Errorf("a dispatcher: %v", err)
	}
	delete(p.Finds, "GetInvoice")
	_, err = NewInvoices(p.books()).Get(t.Context(), almaz, i.ID)
	refused(t, "one that there isn't", err, "Invoice not found.")
	eachFailing(t, func() *played { return owing(i) }, func(p *played) error {
		_, err := NewInvoices(p.books()).Get(t.Context(), almaz, i.ID)
		return err
	}, "GetInvoice", "ListPaymentsByInvoice")
}

func TestPay(t *testing.T) {
	i := owed(domain.ForRenewal)
	payer := Payer{Actor: almaz, Company: "Abay Freight", EmailConfirmed: true}
	p, telebirr := owing(i), &till{}
	got, err := NewInvoices(p.books(telebirr)).Pay(t.Context(), payer, i.ID, "telebirr")
	if err != nil || got.Page != "https://telebirr.example/pay" || got.Payment == uuid.Nil {
		t.Fatalf("%+v, %v", got, err)
	}
	made := databasetest.Last[store.CreatePaymentParams](t, p.Postgres, "CreatePayment")
	if made.Status != domain.PaymentPending || made.AmountSantim != i.TotalSantim || !strings.HasPrefix(made.Reference, "PAY-") {
		t.Errorf("the payment: %+v", made)
	}
	c := telebirr.charged
	if c.Reference != made.Reference || c.Amount != i.TotalSantim || c.Description != "Kiflet invoice INV-2026-00007 for Abay Freight" {
		t.Errorf("the charge: %+v", c)
	}
	same(t, "the provider's name for it", *databasetest.Last[store.SetProviderRefParams](t, p.Postgres, "SetProviderRef").ProviderRef, "TB1")
	same(t, "recorded", p.actions(), "payment_started")

	// The payer goes on even when that can't be kept.
	p = owing(i)
	p.Fails["SetProviderRef"] = errDown
	if _, err = NewInvoices(p.books(telebirr)).Pay(t.Context(), payer, i.ID, "telebirr"); err != nil {
		t.Errorf("without the provider's name for it: %v", err)
	}
}

func TestPayRefused(t *testing.T) {
	i := owed(domain.ForRenewal)
	payer := Payer{Actor: almaz, Company: "Abay Freight", EmailConfirmed: true}
	pay := func(p *played, by Payer, provider string, telebirr *till) error {
		_, err := NewInvoices(p.books(telebirr, phoneOnly{})).Pay(t.Context(), by, i.ID, provider)
		return err
	}
	if err := pay(owing(i), Payer{Actor: hana, EmailConfirmed: true}, "telebirr", &till{}); !errors.Is(err, identity.ErrNotAllowed) {
		t.Errorf("a dispatcher: %v", err)
	}
	refused(t, "an address not confirmed", pay(owing(i), Payer{Actor: almaz}, "telebirr", &till{}),
		"Confirm your email address before paying: receipts and invoices are sent there. Open the link we emailed you, "+
			"or send it again from Your account.")
	refused(t, "a provider that there isn't", pay(owing(i), payer, "cash", &till{}), "Choose how to pay.")
	refused(t, "one paid from a phone", pay(owing(i), payer, "cbebirr", &till{}),
		"Pay with CBE Birr from your phone, quoting the invoice's reference.")
	paid := i
	paid.Status = domain.InvoicePaid
	refused(t, "a paid invoice", pay(owing(paid), payer, "telebirr", &till{}), "Invoice INV-2026-00007 is already paid.")
	none := newPlayed(paying())
	refused(t, "an invoice that there isn't", pay(none, payer, "telebirr", &till{}), "Invoice not found.")

	const unreachable = "telebirr could not be reached. Try again in a moment, or pay by bank transfer."
	p := owing(i)
	refused(t, "a provider that is down", pay(p, payer, "telebirr", &till{err: errDown}), unreachable)
	same(t, "the try has failed", databasetest.Last[store.FinishPaymentParams](t, p.Postgres, "FinishPayment").Status, domain.PaymentFailed)
	p = owing(i)
	p.Fails["FinishPayment"] = errDown
	refused(t, "with the database down too", pay(p, payer, "telebirr", &till{err: errDown}), unreachable)
	eachFailing(t, func() *played { return owing(i) }, func(p *played) error {
		return pay(p, payer, "telebirr", &till{})
	}, "HoldInvoice", "CreatePayment", "the end")
}

// report is what telebirr says of the payment that waits.
func report(status string, amount int64) payments.Notification {
	return payments.Notification{Reference: "PAY-ABC", ProviderRef: "TB1", Status: status, Amount: amount}
}

func TestSettle(t *testing.T) {
	i := owed(domain.ForUpgrade)
	p := owing(i)
	n := report(payments.StatusPaid, i.TotalSantim)
	if err := p.ledger(&till{}).Settle(t.Context(), "telebirr", n); err != nil {
		t.Fatal(err)
	}
	done := databasetest.Last[store.FinishPaymentParams](t, p.Postgres, "FinishPayment")
	var kept payments.Notification
	if err := json.Unmarshal(done.Raw, &kept); err != nil || kept != n || done.Status != domain.PaymentPaid || *done.ProviderRef != "TB1" {
		t.Errorf("the payment: %+v, %v", done, err)
	}
	same(t, "the invoice is paid", databasetest.Last[store.MarkInvoicePaidParams](t, p.Postgres, "MarkInvoicePaid").ID, i.ID)
	same(t, "the change is made", p.Did("SaveSubscription"), true)
	same(t, "recorded", p.actions(), "invoice_paid")
	same(t, "the receipt", p.subjects(), "Receipt for invoice INV-2026-00007")
	if !strings.Contains(p.emailed[0].Paragraphs[0], "by telebirr (reference PAY-ABC)") {
		t.Errorf("the receipt says %q", p.emailed[0].Paragraphs[0])
	}
	if len(p.told) != 2 || p.told[0].Kind != live.Payment || p.told[1].Kind != live.Invoice {
		t.Errorf("the dashboards were told %+v", p.told)
	}
	// The company is held before its invoice, so that two payments can't wait for each other.
	held := strings.Join(p.Ran, " ")
	if strings.Index(held, "HoldAccount") > strings.Index(held, "HoldInvoice") {
		t.Errorf("held in another order: %s", held)
	}
}

func TestSettleOtherwise(t *testing.T) {
	i := owed(domain.ForRenewal)
	settle := func(p *played, provider string, n payments.Notification) error {
		return p.ledger(&till{}).Settle(t.Context(), provider, n)
	}
	p := owing(i)
	if err := settle(p, "telebirr", report(payments.StatusFailed, 0)); err != nil || p.Did("MarkInvoicePaid") {
		t.Errorf("one that failed: %v", err)
	}
	same(t, "it failed", databasetest.Last[store.FinishPaymentParams](t, p.Postgres, "FinishPayment").Status, domain.PaymentFailed)
	same(t, "the dashboards", len(p.told), 1)

	p = owing(i)
	refused(t, "another amount", settle(p, "telebirr", report(payments.StatusPaid, 1)), "The amount does not match the payment.")
	same(t, "nothing is kept", p.Committed, false)
	refused(t, "another provider", settle(owing(i), "cbebirr", report(payments.StatusPaid, 1)),
		"This payment was not made with this provider.")
	refused(t, "a payment that there isn't", settle(newPlayed(paying()), "telebirr", report(payments.StatusPaid, 1)),
		"Unknown payment reference.")

	// A report that comes again changes nothing.
	p = owing(i)
	ended := waiting(i)
	ended.Status = domain.PaymentPaid
	p.Finds["HoldPaymentByReference"] = []any{ended}
	if err := settle(p, "telebirr", report(payments.StatusPaid, i.TotalSantim)); err != nil || p.Did("FinishPayment") || len(p.told) > 0 {
		t.Errorf("a repeat: %v", err)
	}
	eachFailing(t, func() *played { return owing(i) }, func(p *played) error {
		return settle(p, "telebirr", report(payments.StatusPaid, i.TotalSantim))
	}, "HoldPaymentByReference", "FinishPayment", "HoldAccount", "HoldInvoice", "MarkInvoicePaid", "ListContacts", "the end")
	upgrade := owed(domain.ForUpgrade)
	eachFailing(t, func() *played { return owing(upgrade) }, func(p *played) error {
		return settle(p, "telebirr", report(payments.StatusPaid, upgrade.TotalSantim))
	}, "SaveSubscription")
}

// Money that isn't owed any more is kept and sent back.
func TestMoneyToSendBack(t *testing.T) {
	void := owed(domain.ForPlan)
	void.Status = domain.InvoiceVoid
	p := owing(void)
	if err := p.ledger(&till{}).Settle(t.Context(), "telebirr", report(payments.StatusPaid, void.TotalSantim)); err != nil {
		t.Fatal(err)
	}
	same(t, "why", *databasetest.Last[store.FlagRefundDueParams](t, p.Postgres, "FlagRefundDue").Note,
		"Invoice INV-2026-00007 was cancelled before this payment arrived, so it will be refunded.")
	same(t, "recorded", p.actions(), "payment_refund_due")
	same(t, "about the invoice", p.recorded[0].EntityID, void.ID)

	gone := owed(domain.ForPlan)
	gone.TenantID = nil
	p = owing(gone)
	if err := p.ledger(&till{}).Settle(t.Context(), "telebirr", report(payments.StatusPaid, gone.TotalSantim)); err != nil {
		t.Fatal(err)
	}
	same(t, "why", *databasetest.Last[store.FlagRefundDueParams](t, p.Postgres, "FlagRefundDue").Note, domain.CompanyGone)
	same(t, "about the payment", p.recorded[0].EntityType, onPayment)
	eachFailing(t, func() *played { return owing(void) }, func(p *played) error {
		return p.ledger(&till{}).Settle(t.Context(), "telebirr", report(payments.StatusPaid, void.TotalSantim))
	}, "FlagRefundDue")
}

func TestBill(t *testing.T) {
	i := owed(domain.ForRenewal)
	got, err := owing(i).ledger().Bill(t.Context(), "cbebirr", "202600007")
	want := payments.Bill{
		InvoiceNumber: i.Number, Amount: i.TotalSantim, Customer: "Abay Freight", Description: "Kiflet invoice INV-2026-00007",
	}
	if err != nil || got != want {
		t.Errorf("%+v, %v, want %+v", got, err, want)
	}
	paid, void, gone := i, i, i
	paid.Status, void.Status, gone.TenantID = domain.InvoicePaid, domain.InvoiceVoid, nil
	for _, c := range []struct {
		name, reference string
		in              *played
		want            error
	}{
		{"paid", "202600007", owing(paid), payments.ErrBillPaid},
		{"cancelled", "202600007", owing(void), payments.ErrBillClosed},
		{"a company that is gone", "202600007", owing(gone), payments.ErrBillClosed},
		{"no reference", "hello", owing(i), payments.ErrUnknownBill},
		{"no such invoice", "202600099", newPlayed(paying()), payments.ErrUnknownBill},
	} {
		if _, err := c.in.ledger().Bill(t.Context(), "cbebirr", c.reference); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
}

// fromPhone is money that CBE Birr took for the invoice.
func fromPhone(amount int64) payments.BillPayment {
	return payments.BillPayment{
		Reference: "202600007", TransID: "CB1", Amount: amount, Payer: "251911223344", PaidAt: now.Add(-time.Minute),
		Raw: []byte(`{}`),
	}
}

// quoted is a company with an invoice that someone pays from their phone.
func quoted(i store.Invoice) *played {
	p := owing(i)
	delete(p.Finds, "HoldPaymentByReference")
	return p
}

func TestBillPaid(t *testing.T) {
	i := owed(domain.ForRenewal)
	p := quoted(i)
	if err := p.ledger(phoneOnly{}).BillPaid(t.Context(), "cbebirr", fromPhone(i.TotalSantim)); err != nil {
		t.Fatal(err)
	}
	made := databasetest.Last[store.CreatePaymentParams](t, p.Postgres, "CreatePayment")
	if made.Reference != "CBEBIRR-CB1" || *made.ProviderRef != "CB1" || *made.PayerPhone != "0911223344" ||
		made.Status != domain.PaymentPaid || !made.CompletedAt.Equal(now.Add(-time.Minute)) {
		t.Errorf("the payment: %+v", made)
	}
	same(t, "the invoice is paid when the money moved",
		databasetest.Last[store.MarkInvoicePaidParams](t, p.Postgres, "MarkInvoicePaid").PaidAt.Equal(now.Add(-time.Minute)), true)
	same(t, "the receipt", p.subjects(), "Receipt for invoice INV-2026-00007")

	// A payer whose number can't be read, at a time that hasn't come, still paid.
	odd := fromPhone(i.TotalSantim)
	odd.Payer, odd.PaidAt = "someone", now.Add(time.Hour)
	p = quoted(i)
	if err := p.ledger(phoneOnly{}).BillPaid(t.Context(), "cbebirr", odd); err != nil {
		t.Fatal(err)
	}
	made = databasetest.Last[store.CreatePaymentParams](t, p.Postgres, "CreatePayment")
	if made.PayerPhone != nil || !made.CompletedAt.Equal(now) {
		t.Errorf("an odd report: %+v", made)
	}
}

func TestBillPaidOtherwise(t *testing.T) {
	i := owed(domain.ForRenewal)
	pay := func(p *played, paid payments.BillPayment) error {
		return p.ledger(phoneOnly{}).BillPaid(t.Context(), "cbebirr", paid)
	}
	p := quoted(i)
	if err := pay(p, fromPhone(100)); err != nil || p.Did("MarkInvoicePaid") {
		t.Errorf("another amount: %v", err)
	}
	same(t, "it goes back", *databasetest.Last[store.FlagRefundDueParams](t, p.Postgres, "FlagRefundDue").Note,
		"ETB 1.00 was paid, but invoice INV-2026-00007 asks for ETB 10,350.00, so it will be refunded.")

	p = owing(i) // the payment is there already
	if err := pay(p, fromPhone(i.TotalSantim)); err != nil || p.Did("CreatePayment") {
		t.Errorf("a repeat: %v", err)
	}
	p = quoted(i)
	p.Fails["CreatePayment"] = &pgconn.PgError{Code: "23505", ConstraintName: "payments_reference_key"}
	if err := pay(p, fromPhone(i.TotalSantim)); err != nil || p.Committed {
		t.Errorf("a repeat at the same moment: %v", err)
	}

	gone := i
	gone.TenantID = nil
	p = quoted(gone)
	if err := pay(p, fromPhone(i.TotalSantim)); err != nil || p.Did("HoldAccount") {
		t.Errorf("a company that is gone: %v", err)
	}
	same(t, "it goes back", *databasetest.Last[store.FlagRefundDueParams](t, p.Postgres, "FlagRefundDue").Note, domain.CompanyGone)

	const id = "The transaction needs an ID of at most 64 characters."
	unnamed, long, unread := fromPhone(1), fromPhone(1), fromPhone(1)
	unnamed.TransID, long.TransID, unread.Reference = "", strings.Repeat("x", 65), "hello"
	refused(t, "without an ID", pay(quoted(i), unnamed), id)
	refused(t, "with a long one", pay(quoted(i), long), id)
	if err := pay(quoted(i), unread); !errors.Is(err, payments.ErrUnknownBill) {
		t.Errorf("no reference: %v", err)
	}
	if err := pay(newPlayed(paying()), fromPhone(1)); !errors.Is(err, payments.ErrUnknownBill) {
		t.Errorf("no such invoice: %v", err)
	}
	eachFailing(t, func() *played { return quoted(i) }, func(p *played) error { return pay(p, fromPhone(i.TotalSantim)) },
		"GetInvoiceByNumber", "HoldAccount", "HoldInvoiceByNumber", "HoldPaymentByReference", "CreatePayment")
}

func TestPayment(t *testing.T) {
	i := owed(domain.ForRenewal)
	p := owing(i)
	id := p.Finds["GetPayment"][0].(store.GetPaymentRow).Payment.ID
	p.Finds["ClaimPaymentCheck"] = []any{store.ClaimPaymentCheckRow{Provider: "telebirr", Reference: "PAY-ABC"}}
	telebirr := &till{says: report(payments.StatusPaid, i.TotalSantim), done: true}
	got, err := p.ledger(telebirr).Payment(t.Context(), almaz, id)
	if err != nil || got.ID != id || got.InvoiceNumber != i.Number {
		t.Fatalf("%+v, %v", got, err)
	}
	same(t, "telebirr was asked", strings.Join(telebirr.asked, " "), "PAY-ABC")
	same(t, "and its answer used", p.Kept("MarkInvoicePaid"), true)
	claim := databasetest.Last[store.ClaimPaymentCheckParams](t, p.Postgres, "ClaimPaymentCheck")
	same(t, "at most every", claim.Now.Sub(*claim.CheckedBefore), 10*time.Second)

	// Whatever comes of asking, the payment is shown.
	for name, c := range map[string]struct {
		telebirr *till
		claim    []any
		fails    error
	}{
		"while it waits":     {&till{}, p.Finds["ClaimPaymentCheck"], nil},
		"telebirr is down":   {&till{err: errDown}, p.Finds["ClaimPaymentCheck"], nil},
		"asked a moment ago": {&till{}, nil, nil},
		"the claim fails":    {&till{}, nil, errDown},
	} {
		p := owing(i)
		p.Finds["ClaimPaymentCheck"], p.Fails["ClaimPaymentCheck"] = c.claim, c.fails
		if got, err := p.ledger(c.telebirr).Payment(t.Context(), almaz, id); err != nil || got.Status != domain.PaymentPending {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	for _, code := range []string{"gone", "cbebirr"} { // can't be asked
		p := owing(i)
		p.Finds["ClaimPaymentCheck"] = []any{store.ClaimPaymentCheckRow{Provider: code}}
		if _, err := p.ledger(phoneOnly{}).Payment(t.Context(), almaz, id); err != nil {
			t.Errorf("%s: %v", code, err)
		}
	}
	if _, err = p.ledger().Payment(t.Context(), hana, id); !errors.Is(err, identity.ErrNotAllowed) {
		t.Errorf("a dispatcher: %v", err)
	}
	_, err = newPlayed(paying()).ledger().Payment(t.Context(), almaz, id)
	refused(t, "one that there isn't", err, "Payment not found.")
}

func TestAskAll(t *testing.T) {
	i := owed(domain.ForRenewal)
	start := func() *played {
		p := owing(i)
		p.Finds["ListPaymentsToCheck"] = []any{
			store.ListPaymentsToCheckRow{ID: uuid.New(), Reference: "PAY-1"}, store.ListPaymentsToCheckRow{ID: uuid.New(), Reference: "PAY-2"},
		}
		p.Finds["ClaimPaymentCheck"] = []any{store.ClaimPaymentCheckRow{Provider: "telebirr", Reference: "PAY-ABC"}}
		return p
	}
	p, telebirr := start(), &till{err: errDown}
	if err := p.ledger(telebirr, phoneOnly{}).AskAll(t.Context()); err != nil || len(telebirr.asked) != 2 {
		t.Errorf("%v, asked %v; want one that fails not to stop the next", err, telebirr.asked)
	}
	in := databasetest.Last[store.ListPaymentsToCheckParams](t, p.Postgres, "ListPaymentsToCheck")
	if len(in.Providers) != 1 || in.Providers[0] != "telebirr" || !in.StartedBefore.Equal(now.Add(-domain.AskAfter)) {
		t.Errorf("looked for %+v", in)
	}
	p = start()
	if err := p.ledger(phoneOnly{}).AskAll(t.Context()); err != nil || len(p.Ran) > 0 {
		t.Errorf("with no one to ask: %v, %v", err, p.Ran)
	}
	stopped, stop := context.WithCancel(t.Context())
	stop()
	telebirr = &till{}
	if err := start().ledger(telebirr).AskAll(stopped); err != nil || len(telebirr.asked) != 0 {
		t.Errorf("once stopped: %v, asked %v", err, telebirr.asked)
	}
	eachFailing(t, start, func(p *played) error { return p.ledger(&till{}).AskAll(t.Context()) }, "ListPaymentsToCheck")
}

func TestPrompt(t *testing.T) {
	pay := waiting(owed(domain.ForRenewal))
	pay.Provider = "cbebirr"
	p := newPlayed(paying())
	p.Finds["GetPaymentByReference"] = []any{store.GetPaymentByReferenceRow{Payment: pay, InvoiceNumber: "INV-1", Company: "Abay Freight"}}
	got, by, err := p.ledger(&till{}, phoneOnly{}).Prompt(t.Context(), "PAY-ABC")
	if err != nil || by.Code() != "cbebirr" || got.InvoiceNumber != "INV-1" || got.CompanyName != "Abay Freight" {
		t.Errorf("%+v, %v, %v", got, by, err)
	}
	const missing = "There is no payment with this reference."
	pay.Provider = "telebirr" // takes money, and has a page of its own
	p.Finds["GetPaymentByReference"] = []any{store.GetPaymentByReferenceRow{Payment: pay}}
	_, _, err = p.ledger(&till{}).Prompt(t.Context(), "PAY-ABC")
	refused(t, "a real provider's", err, missing)
	_, _, err = newPlayed(paying()).ledger().Prompt(t.Context(), "PAY-ABC")
	refused(t, "one that there isn't", err, missing)
}

func TestProviders(t *testing.T) {
	all := Providers{&till{}, phoneOnly{}}
	for code, want := range map[string]string{
		"telebirr": "telebirr", "cbebirr": "CBE Birr", domain.Bank: "Bank transfer", "gone": "gone",
	} {
		same(t, code, all.Label(code), want)
	}
	same(t, "a transfer in a sentence", all.inWords(domain.Bank), "bank transfer")
	same(t, "one that pretends", all.Mock(), true)
	same(t, "none that does", Providers{&till{}}.Mock(), false)
}
