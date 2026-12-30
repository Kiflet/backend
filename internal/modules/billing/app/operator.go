package app

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/billing/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/payments"
)

// Operator is what the platform's operator does about the companies' money (FR-049): bank
// transfers, refunds, invoices cancelled, trials extended and Enterprise terms.
type Operator struct{ books *Books }

// NewOperator makes Operator.
func NewOperator(books *Books) *Operator { return &Operator{books} }

// Invoice is any company's invoice.
func (o *Operator) Invoice(ctx context.Context, by identity.Actor, id uuid.UUID) (Detail, error) {
	if !by.IsPlatformAdmin() {
		return Detail{}, identity.ErrNotAllowed
	}
	i, err := findInvoice(ctx, o.books.DB, id)
	if err != nil {
		return Detail{}, err
	}
	return detail(ctx, o.books.DB, i)
}

func findInvoice(ctx context.Context, conn database.Conn, id uuid.UUID) (domain.Invoice, error) {
	row, err := store.New(conn).FindInvoice(ctx, id)
	if err := found(err, errNoInvoice, "an invoice"); err != nil {
		return domain.Invoice{}, err
	}
	i := invoiceOf(row.Invoice)
	i.CompanyName = row.Company
	return i, nil
}

// InvoicesOf are one company's latest invoices, newest first.
func (o *Operator) InvoicesOf(ctx context.Context, by identity.Actor, company uuid.UUID) ([]domain.Invoice, error) {
	const most = 24
	if !by.IsPlatformAdmin() {
		return nil, identity.ErrNotAllowed
	}
	rows, err := store.New(o.books.DB).ListInvoices(ctx, store.ListInvoicesParams{TenantID: &company, Limit: most})
	return invoicesOf(rows), wrap(err, "a company's invoices")
}

// MarkPaid records a bank transfer that the operator has seen arrive, and settles the
// invoice that it paid.
func (o *Operator) MarkPaid(ctx context.Context, by identity.Actor, invoice uuid.UUID, reference, note string) error {
	if !by.IsPlatformAdmin() {
		return identity.ErrNotAllowed
	}
	reference, err := domain.TransferReference(reference, "Enter the bank's reference for the transfer.")
	if err != nil {
		return err
	}
	return o.books.DB.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		seen, err := findInvoice(ctx, tx, invoice)
		if err != nil {
			return err
		}
		if seen.Company == nil {
			return apperror.Conflict("This invoice's company has been deleted.")
		}
		a, err := hold(ctx, tx, *seen.Company)
		if err != nil {
			return err
		}
		q, now := store.New(tx), o.books.Now()
		held, err := q.HoldInvoice(ctx, store.HoldInvoiceParams{ID: invoice, TenantID: &a.ID})
		if err != nil {
			return wrap(err, "hold an invoice")
		}
		i := invoiceOf(held)
		if err := i.Payable(); err != nil {
			return err
		}
		made, err := q.CreatePayment(ctx, store.CreatePaymentParams{
			TenantID: &a.ID, InvoiceID: i.ID, Provider: domain.Bank, Reference: domain.TransferPrefix + reference,
			AmountSantim: i.Total, Status: domain.PaymentPaid, Note: database.OrNull(strings.TrimSpace(note)),
			RecordedBy: database.OrNull(by.UserID), CompletedAt: &now,
		})
		if referenceTaken(err) {
			return apperror.Invalid("reference", "A transfer with this reference is already recorded.")
		}
		if err != nil {
			return wrap(err, "record a transfer")
		}
		o.record(ctx, tx, by, audit.Entry{
			Action: "invoice_marked_paid", EntityType: onInvoice, EntityID: i.ID,
			NewValue: map[string]any{"invoice": i.Number, "company": a.Name, "reference": made.Reference},
		})
		// In the company's own log, the invoice was paid.
		settled := by
		settled.TenantID = a.ID
		return o.books.settle(ctx, tx, settlement{
			Account: a, Invoice: i, Payment: paymentOf(made), At: now, By: settled,
		})
	})
}

func (o *Operator) record(ctx context.Context, tx *database.Tx, by identity.Actor, e audit.Entry) {
	o.books.Audit.Write(ctx, tx, e.By(by))
}

// MarkRefunded records that the operator sent back money that wasn't owed.
func (o *Operator) MarkRefunded(ctx context.Context, by identity.Actor, payment uuid.UUID, reference string) error {
	if !by.IsPlatformAdmin() {
		return identity.ErrNotAllowed
	}
	reference, err := domain.TransferReference(reference, "Enter the reference of the refund transfer.")
	if err != nil {
		return err
	}
	return o.books.DB.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		q := store.New(tx)
		row, err := q.HoldPayment(ctx, payment)
		if err := found(err, errNoPayment, "hold a payment"); err != nil {
			return err
		}
		p := paymentFor(row.Payment, row.InvoiceNumber, "")
		if !p.RefundDue {
			return apperror.Conflict("This payment isn't waiting for a refund.")
		}
		refund := domain.Refund{Payment: p, Asked: row.InvoiceTotal, Reference: reference}
		err = q.MarkPaymentRefunded(ctx, store.MarkPaymentRefundedParams{
			ID: p.ID, RefundReference: &reference, Note: new(o.books.Words.Note(refund, o.books.Now())),
		})
		if err != nil {
			return wrap(err, "record a refund")
		}
		o.record(ctx, tx, by, audit.Entry{
			Action: "payment_refunded", EntityType: onInvoice, EntityID: p.InvoiceID, NewValue: map[string]any{
				"invoice": p.InvoiceNumber, "payment": p.Reference, "refund": reference,
				"amount": payments.FormatETB(p.Amount),
			},
		})
		if p.Company == nil { // no one is left to tell
			return nil
		}
		return o.books.email(ctx, tx, *p.Company, o.books.Words.Refunded(refund))
	})
}

// CancelInvoice cancels an unpaid invoice: a mistake, or a period given for free.
func (o *Operator) CancelInvoice(ctx context.Context, by identity.Actor, invoice uuid.UUID, reason string) error {
	if !by.IsPlatformAdmin() {
		return identity.ErrNotAllowed
	}
	reason = strings.TrimSpace(reason)
	return o.books.DB.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		i, err := findInvoice(ctx, tx, invoice)
		if err != nil {
			return err
		}
		cancelled, err := store.New(tx).VoidInvoice(ctx, store.VoidInvoiceParams{ID: i.ID, TenantID: i.Company})
		if err != nil {
			return wrap(err, "cancel an invoice")
		}
		if cancelled == 0 {
			return apperror.Conflict("Only an unpaid invoice can be cancelled.")
		}
		o.record(ctx, tx, by, audit.Entry{
			Action: "invoice_voided", EntityType: onInvoice, EntityID: i.ID,
			NewValue: map[string]any{"invoice": i.Number, "company": i.CompanyName, "reason": reason},
		})
		if i.Company == nil {
			return nil
		}
		return o.books.email(ctx, tx, *i.Company, o.books.Words.Cancelled(i, reason))
	})
}

// ExtendTrial gives a company on its free trial more days.
func (o *Operator) ExtendTrial(ctx context.Context, by identity.Actor, company uuid.UUID, days int) error {
	if !by.IsPlatformAdmin() {
		return identity.ErrNotAllowed
	}
	if err := domain.MoreDays(days); err != nil {
		return err
	}
	return o.books.DB.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		a, err := hold(ctx, tx, company)
		if err != nil {
			return err
		}
		ends, err := a.ExtendTrial(days, o.books.Now())
		if err != nil {
			return err
		}
		err = store.New(tx).SetTrialEnd(ctx, store.SetTrialEndParams{ID: a.ID, TrialEndsAt: &ends})
		if err != nil {
			return wrap(err, "extend a trial")
		}
		o.record(ctx, tx, by, audit.Entry{
			Action: "trial_extended", EntityType: audit.OnCompany, EntityID: a.ID,
			OldValue: map[string]any{"trial_ends": a.TrialEnds},
			NewValue: map[string]any{"trial_ends": ends, "company": a.Name},
		})
		return o.books.email(ctx, tx, a.ID, o.books.Words.TrialExtended(ends))
	})
}

// SetOffer sets the Enterprise price and limits for a company, which it can then choose on
// its billing page.
func (o *Operator) SetOffer(ctx context.Context, by identity.Actor, company uuid.UUID, terms domain.Offer) error {
	return o.offer(ctx, by, company, func(ctx context.Context, tx *database.Tx, a domain.Account) error {
		err := store.New(tx).SetOffer(ctx, store.SetOfferParams{
			ID: a.ID, PriceSantim: &terms.Monthly, MaxDrivers: terms.Drivers, SmsQuota: terms.Texts,
		})
		if err != nil {
			return wrap(err, "set Enterprise terms")
		}
		a, sub := a.Offered(terms)
		if sub != nil {
			if err := save(ctx, tx, a.ID, *sub); err != nil {
				return err
			}
		}
		o.record(ctx, tx, by, audit.Entry{
			Action: "enterprise_offer_set", EntityType: audit.OnCompany, EntityID: a.ID, NewValue: map[string]any{
				"company": a.Name, "monthly": payments.FormatETB(terms.Monthly),
				"max_drivers": terms.Drivers, "sms_quota": terms.Texts,
			},
		})
		return o.books.email(ctx, tx, a.ID, o.books.Words.EnterpriseTerms(a))
	})
}

// WithdrawOffer takes the Enterprise terms back from a company that hasn't taken them up.
func (o *Operator) WithdrawOffer(ctx context.Context, by identity.Actor, company uuid.UUID) error {
	return o.offer(ctx, by, company, func(ctx context.Context, tx *database.Tx, a domain.Account) error {
		if a.Plan == domain.Enterprise {
			return apperror.Conflict(a.Name + " is on Enterprise: change its terms rather than withdrawing them.")
		}
		q := store.New(tx)
		open, err := openInvoice(q.GetOpenPlanInvoice(ctx, &a.ID))
		if err != nil {
			return err
		}
		if open != nil && open.Plan == domain.Enterprise {
			if err := q.VoidOpenPlanInvoices(ctx, &a.ID); err != nil {
				return wrap(err, "cancel an invoice for Enterprise")
			}
		}
		if err := q.SetOffer(ctx, store.SetOfferParams{ID: a.ID}); err != nil {
			return wrap(err, "withdraw Enterprise terms")
		}
		o.record(ctx, tx, by, audit.Entry{
			Action: "enterprise_offer_withdrawn", EntityType: audit.OnCompany, EntityID: a.ID,
			NewValue: map[string]any{"company": a.Name},
		})
		return nil
	})
}

// offer changes what a company is offered, while it is held.
func (o *Operator) offer(
	ctx context.Context, by identity.Actor, company uuid.UUID,
	change func(ctx context.Context, tx *database.Tx, a domain.Account) error,
) error {
	if !by.IsPlatformAdmin() {
		return identity.ErrNotAllowed
	}
	if company == by.TenantID {
		return apperror.Invalid("", "The platform's own account doesn't pay.")
	}
	return o.books.DB.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		a, err := hold(ctx, tx, company)
		if err != nil {
			return err
		}
		return change(ctx, tx, a)
	})
}

// Money is what the companies pay and owe.
type Money struct {
	// Recurring is what the companies that pay bring in each month, excluding VAT, and Paying
	// how many they are.
	Recurring int64
	Paying    int
	// Collected is what arrived this calendar month, including VAT.
	Collected int64
	// Unpaid are the open invoices, newest first, Owed what they ask for and Overdue how many
	// are past their due date.
	Unpaid  []domain.Invoice
	Owed    int64
	Overdue int
	// Payments are the latest, and Refunds the ones to be sent back.
	Payments []domain.Payment
	Refunds  []domain.Payment
}

// Money is what the operator's page of it shows.
func (o *Operator) Money(ctx context.Context, by identity.Actor) (Money, error) {
	const mostUnpaid, mostPayments = 200, 50
	if !by.IsPlatformAdmin() {
		return Money{}, identity.ErrNotAllowed
	}
	q, now := store.New(o.books.DB), o.books.today()
	var out Money
	paying, err := q.ListPaying(ctx)
	if err != nil {
		return Money{}, wrap(err, "the companies that pay")
	}
	out.Paying = len(paying)
	for _, a := range paying {
		out.Recurring += domain.Recurring(a.Plan, a.BillingCycle, a.EnterprisePriceSantim)
	}
	if out.Collected, err = q.SumPaidSince(ctx, new(domain.MonthStart(now))); err != nil {
		return Money{}, wrap(err, "what was collected this month")
	}
	unpaid, err := q.ListOpenInvoices(ctx, mostUnpaid)
	if err != nil {
		return Money{}, wrap(err, "the unpaid invoices")
	}
	for _, r := range unpaid {
		i := invoiceOf(r.Invoice)
		i.CompanyName = r.Company
		out.Unpaid, out.Owed = append(out.Unpaid, i), out.Owed+i.Total
		if i.State(now) == domain.InvoiceOverdue {
			out.Overdue++
		}
	}
	latest, err := q.ListRecentPayments(ctx, mostPayments)
	if err != nil {
		return Money{}, wrap(err, "the latest payments")
	}
	for _, r := range latest {
		out.Payments = append(out.Payments, paymentFor(r.Payment, r.InvoiceNumber, r.Company))
	}
	refunds, err := q.ListRefundsDue(ctx)
	if err != nil {
		return Money{}, wrap(err, "the refunds that are due")
	}
	for _, r := range refunds {
		out.Refunds = append(out.Refunds, paymentFor(r.Payment, r.InvoiceNumber, r.Company))
	}
	return out, nil
}
