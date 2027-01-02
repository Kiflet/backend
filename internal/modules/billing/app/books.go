package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/billing/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/live"
	"github.com/kiflet/backend/pkg/payments"
)

// Books issue the invoices, mark them paid, make the changes that they paid for, and tell the
// companies, each within the transaction of whoever calls.
type Books struct{ BooksDeps }

// BooksDeps are what Books need of the rest of the app.
type BooksDeps struct {
	DB         db
	Audit      auditLog
	Emails     emails
	Dashboards dashboards
	Providers  Providers
	Words      domain.Words
	Now        func() time.Time
	Log        *slog.Logger
}

// NewBooks makes Books.
func NewBooks(d BooksDeps) *Books { return &Books{d} }

// today is now where the companies are, by which the rules count days.
func (b *Books) today() time.Time { return b.Now().In(b.Words.Zone) }

// email tells a company's admins: those who have confirmed their address or, while none has,
// every one with an address.
func (b *Books) email(ctx context.Context, tx *database.Tx, company uuid.UUID, e domain.Email) error {
	contacts, err := store.New(tx).ListContacts(ctx, company)
	if err != nil {
		return wrap(err, "whom to email about billing")
	}
	var confirmed []store.ListContactsRow
	for _, c := range contacts {
		if c.Verified {
			confirmed = append(confirmed, c)
		}
	}
	if len(confirmed) > 0 {
		contacts = confirmed
	}
	for _, c := range contacts {
		b.Emails.Queue(ctx, tx, notify.Email{
			TenantID: company, To: c.Email, Name: c.FullName,
			Purpose: e.Purpose, Subject: e.Subject, Paragraphs: e.Paragraphs,
		})
	}
	return nil
}

// issue numbers an invoice, stores it and emails it to the company. One for nothing is paid
// at once. by is who asked for it; no one for what fell due.
func (b *Books) issue(
	ctx context.Context, tx *database.Tx, a domain.Account, d domain.Draft, by uuid.UUID,
) (domain.Invoice, error) {
	q, now := store.New(tx), b.today()
	n, err := q.NextInvoiceNumber(ctx, int32(now.Year()))
	if err != nil {
		return domain.Invoice{}, wrap(err, "number an invoice")
	}
	subtotal, vat, total := d.Totals()
	in := store.CreateInvoiceParams{
		TenantID: &a.ID, Number: domain.InvoiceNumber(now.Year(), n), Kind: d.Kind, Plan: d.Plan, BillingCycle: d.Cycle,
		Lines: d.Lines, Usage: d.Texts, SubtotalSantim: subtotal, VatSantim: vat, TotalSantim: total,
		IssuedAt: now, DueAt: d.Due, CustomerName: a.Name, CustomerTin: a.TIN, CustomerCity: &a.City,
		CreatedBy: database.OrNull(by),
	}
	if d.Period != nil {
		in.PeriodStart, in.PeriodEnd = &d.Period.Start, &d.Period.End
	}
	row, err := q.CreateInvoice(ctx, in)
	if err != nil {
		return domain.Invoice{}, wrap(err, "issue an invoice")
	}
	i := invoiceOf(row)
	if i.Total == 0 {
		return i, b.settle(ctx, tx, settlement{Account: a, Invoice: i, At: now, By: identity.SystemActor(a.ID)})
	}
	return i, b.email(ctx, tx, a.ID, b.Words.Invoice(i, d.Intro))
}

// settlement is an open invoice that was paid.
type settlement struct {
	Account domain.Account
	Invoice domain.Invoice
	// Payment is what paid it; none for an invoice with nothing to pay.
	Payment domain.Payment
	At      time.Time
	By      identity.Actor
}

// settle marks an invoice as paid and makes the change that it paid for.
func (b *Books) settle(ctx context.Context, tx *database.Tx, s settlement) error {
	i, company := s.Invoice, s.Account.ID
	sub, period := s.Account.Paid(i, s.At.In(b.Words.Zone))
	if sub != nil {
		if err := save(ctx, tx, company, *sub); err != nil {
			return err
		}
	}
	paid := store.MarkInvoicePaidParams{ID: i.ID, TenantID: &company, PaidAt: &s.At}
	if period != nil {
		paid.PeriodStart, paid.PeriodEnd = &period.Start, &period.End
	}
	if err := store.New(tx).MarkInvoicePaid(ctx, paid); err != nil {
		return wrap(err, "mark an invoice paid")
	}
	b.Audit.Write(ctx, tx, audit.Entry{
		Action: "invoice_paid", EntityType: onInvoice, EntityID: i.ID, NewValue: map[string]any{
			"invoice": i.Number, "amount": payments.FormatETB(i.Total),
			"provider": s.Payment.Provider, "reference": s.Payment.Reference,
		},
	}.By(s.By))
	tx.AfterCommit(func() {
		b.Dashboards.Send(ctx, company, live.Update{
			Kind: live.Invoice, Roles: identity.CompanyRoles,
			Data: map[string]any{"id": i.ID.String(), "status": domain.InvoicePaid},
		})
	})
	if i.Total == 0 {
		return nil
	}
	receipt := domain.Receipt{Invoice: i, At: s.At, Reference: s.Payment.Reference}
	if s.Payment.Provider != "" {
		receipt.By = b.Providers.inWords(s.Payment.Provider)
	}
	return b.email(ctx, tx, company, b.Words.Receipt(receipt, database.OrZero(sub)))
}

// apply uses money that arrived to settle the invoice that it is for. When that isn't open
// any more, or its company is gone, the money has to be sent back.
func (b *Books) apply(ctx context.Context, tx *database.Tx, p domain.Payment, at time.Time) error {
	if p.Company == nil { // deleted while the money was on its way
		return b.sendBack(ctx, tx, p, nil, domain.CompanyGone)
	}
	// A provider names a payment, not a company: from here on it is its company's work.
	ctx = database.ForCompany(ctx, *p.Company)
	a, err := hold(ctx, tx, *p.Company)
	if err != nil {
		return err
	}
	row, err := store.New(tx).HoldInvoice(ctx, store.HoldInvoiceParams{ID: p.InvoiceID, TenantID: p.Company})
	if err != nil {
		return wrap(err, "hold the invoice of a payment")
	}
	i := invoiceOf(row)
	if i.Status != domain.InvoiceOpen {
		return b.sendBack(ctx, tx, p, &i, domain.NotOwed(i))
	}
	return b.settle(ctx, tx, settlement{
		Account: a, Invoice: i, Payment: p, At: at, By: identity.SystemActor(a.ID),
	})
}

// sendBack notes that money has to be sent back, and why. i is the invoice that it was for;
// nil when its company is gone.
func (b *Books) sendBack(
	ctx context.Context, tx *database.Tx, p domain.Payment, i *domain.Invoice, why string,
) error {
	err := store.New(tx).FlagRefundDue(ctx, store.FlagRefundDueParams{ID: p.ID, Note: &why})
	if err != nil {
		return wrap(err, "note a refund that is due")
	}
	said := map[string]any{"reference": p.Reference, "amount": payments.FormatETB(p.Amount)}
	e := audit.Entry{Action: "payment_refund_due", EntityType: onPayment, EntityID: p.ID, NewValue: said}
	if i != nil {
		said["invoice"] = i.Number
		e.EntityType, e.EntityID = onInvoice, i.ID
	}
	b.Log.WarnContext(ctx, "a payment needs a refund",
		slog.String("reference", p.Reference), slog.String("reason", why))
	b.Audit.Write(ctx, tx, e.By(identity.SystemActor(database.OrZero(p.Company))))
	return nil
}

// tellPayment tells the dashboards of those who pay how a payment stands.
func (b *Books) tellPayment(ctx context.Context, p domain.Payment) {
	b.Dashboards.Send(ctx, database.OrZero(p.Company), live.Update{
		Kind: live.Payment, Roles: identity.CompanyRoles,
		Data: map[string]any{"id": p.ID.String(), "status": p.Status},
	})
}
