package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/billing/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/phone"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/payments"
)

// Ledger is what the providers look up and record (payments.Ledger): how the payments that
// Kiflet started went, what an invoice's reference owes, and the money that they took
// against one.
type Ledger struct{ books *Books }

// NewLedger makes Ledger.
func NewLedger(books *Books) *Ledger { return &Ledger{books} }

// Settle applies a provider's report on a payment that Kiflet started. Reports repeat and
// arrive late, so one that has ended stays as it is, except that money which arrives after
// the checkout expired still counts.
func (l *Ledger) Settle(ctx context.Context, provider string, n payments.Notification) error {
	raw, err := json.Marshal(n)
	if err != nil {
		return wrap(err, "keep a provider's report")
	}
	return l.books.DB.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		q := store.New(tx)
		row, err := q.HoldPaymentByReference(ctx, n.Reference)
		if err := found(err, apperror.NotFound("Unknown payment reference."), "hold a payment"); err != nil {
			return err
		}
		p := paymentOf(row)
		if p.Provider != provider {
			return apperror.Invalid("reference", "This payment was not made with this provider.")
		}
		if !p.Waits() {
			return nil
		}
		p.Status = domain.PaymentFailed
		if n.Status == payments.StatusPaid {
			if n.Amount != p.Amount {
				l.books.Log.WarnContext(ctx, "a payment was reported with another amount",
					slog.String("reference", p.Reference), slog.Int64("expected", p.Amount),
					slog.Int64("reported", n.Amount))
				return apperror.Invalid("amount", "The amount does not match the payment.")
			}
			p.Status = domain.PaymentPaid
		}
		err = q.FinishPayment(ctx, store.FinishPaymentParams{
			ID: p.ID, Status: p.Status, ProviderRef: database.OrNull(n.ProviderRef), Raw: raw,
		})
		if err != nil {
			return wrap(err, "record how a payment went")
		}
		tx.AfterCommit(func() { l.books.tellPayment(ctx, p) })
		if p.Status == domain.PaymentFailed {
			return nil
		}
		return l.books.apply(ctx, tx, p, l.books.Now())
	})
}

// Bill says what an invoice quoted by its reference owes, for a provider whose payers pay
// from their phone.
func (l *Ledger) Bill(ctx context.Context, _, reference string) (payments.Bill, error) {
	number := domain.NumberOf(reference)
	if number == "" {
		return payments.Bill{}, payments.ErrUnknownBill
	}
	row, err := store.New(l.books.DB).GetInvoiceByNumber(ctx, number)
	if err := found(err, payments.ErrUnknownBill, "the invoice of a reference"); err != nil {
		return payments.Bill{}, err
	}
	i := invoiceOf(row)
	switch {
	case i.Status == domain.InvoicePaid:
		return payments.Bill{}, payments.ErrBillPaid
	case i.Status == domain.InvoiceVoid, i.Company == nil:
		return payments.Bill{}, payments.ErrBillClosed
	}
	return payments.Bill{
		InvoiceNumber: i.Number, Amount: i.Total, Customer: i.BilledTo.Name,
		Description: l.books.Words.Description(i.Number),
	}, nil
}

// BillPaid records money that a provider took against an invoice's reference. It has moved
// already, so it is never turned away once the invoice is found: paid twice, for the wrong
// amount, or for an invoice cancelled meanwhile, it is recorded and has to be sent back. The
// same transaction told of again changes nothing.
func (l *Ledger) BillPaid(ctx context.Context, provider string, paid payments.BillPayment) error {
	const longest = 64
	if paid.TransID == "" || len(paid.TransID) > longest {
		return apperror.Invalid("TransID", "The transaction needs an ID of at most 64 characters.")
	}
	number := domain.NumberOf(paid.Reference)
	if number == "" {
		return payments.ErrUnknownBill
	}
	if now := l.books.Now(); paid.PaidAt.IsZero() || paid.PaidAt.After(now) {
		paid.PaidAt = now
	}
	err := l.books.DB.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		return l.billPaid(ctx, tx, provider, number, paid)
	})
	if referenceTaken(err) { // told of twice at once: the other recorded it
		return nil
	}
	return err
}

func (l *Ledger) billPaid(
	ctx context.Context, tx *database.Tx, provider, number string, paid payments.BillPayment,
) error {
	q := store.New(tx)
	seen, err := q.GetInvoiceByNumber(ctx, number)
	if err := found(err, payments.ErrUnknownBill, "the invoice of a reference"); err != nil {
		return err
	}
	// Its company is held before it, as apply does.
	if seen.TenantID != nil {
		if _, err := hold(ctx, tx, *seen.TenantID); err != nil {
			return err
		}
	}
	row, err := q.HoldInvoiceByNumber(ctx, number)
	if err != nil {
		return wrap(err, "hold the invoice of a reference")
	}
	i, reference := invoiceOf(row), domain.ProviderReference(provider, paid.TransID)
	if _, err := q.HoldPaymentByReference(ctx, reference); !none(err) {
		return wrap(err, "look for a payment recorded already") // no error: it was
	}
	made, err := q.CreatePayment(ctx, store.CreatePaymentParams{
		TenantID: i.Company, InvoiceID: i.ID, Provider: provider, Reference: reference,
		ProviderRef: &paid.TransID, PayerPhone: payerOf(paid), AmountSantim: paid.Amount,
		Status: domain.PaymentPaid, Raw: paid.Raw, CompletedAt: &paid.PaidAt,
	})
	if err != nil {
		return wrap(err, "record a payment")
	}
	p := paymentOf(made)
	tx.AfterCommit(func() { l.books.tellPayment(ctx, p) })
	if p.Amount != i.Total {
		return l.books.sendBack(ctx, tx, p, &i, domain.WrongAmount(p.Amount, i))
	}
	return l.books.apply(ctx, tx, p, paid.PaidAt)
}

// payerOf is the phone that paid, as phones are kept here; nil when it can't be read.
func payerOf(paid payments.BillPayment) *string {
	local, err := phone.Normalize(paid.Payer)
	if err != nil {
		return nil
	}
	return &local
}

// Payment is one of a company's payments. While it waits, its provider is asked how it went,
// at most every few seconds, so that coming back from the checkout shows the outcome even
// when the provider's report is late or lost.
func (l *Ledger) Payment(ctx context.Context, by identity.Actor, id uuid.UUID) (domain.Payment, error) {
	const askEvery = 10 * time.Second
	if !by.CanManageCompany() {
		return domain.Payment{}, identity.ErrNotAllowed
	}
	p, err := l.payment(ctx, by.TenantID, id)
	if err != nil || p.Status != domain.PaymentPending {
		return p, err
	}
	if err := l.ask(ctx, id, askEvery); err != nil {
		l.books.Log.WarnContext(ctx, "ask how a payment went", logger.Err(err), slog.String("reference", p.Reference))
	}
	return l.payment(ctx, by.TenantID, id)
}

func (l *Ledger) payment(ctx context.Context, company, id uuid.UUID) (domain.Payment, error) {
	row, err := store.New(l.books.DB).GetPayment(ctx, store.GetPaymentParams{ID: id, TenantID: &company})
	if err := found(err, errNoPayment, "a payment"); err != nil {
		return domain.Payment{}, err
	}
	return paymentFor(row.Payment, row.InvoiceNumber, ""), nil
}

// ask asks a payment's provider how it went, unless that was done within the interval, and
// applies the answer once there is one.
func (l *Ledger) ask(ctx context.Context, id uuid.UUID, atMostEvery time.Duration) error {
	const patience = 10 * time.Second
	now := l.books.Now()
	p, err := store.New(l.books.DB).ClaimPaymentCheck(ctx, store.ClaimPaymentCheckParams{
		ID: id, Now: &now, CheckedBefore: new(now.Add(-atMostEvery)),
	})
	if none(err) {
		return nil
	}
	if err != nil {
		return wrap(err, "ask about a payment")
	}
	provider, ok := l.books.Providers.Find(p.Provider)
	if !ok {
		return nil
	}
	asked, ok := provider.(payments.Querier)
	if !ok {
		return nil
	}
	waiting, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	n, done, err := asked.Query(waiting, p.Reference)
	if err != nil || !done {
		return wrap(err, "ask "+provider.Label())
	}
	return l.Settle(ctx, p.Provider, n)
}

// AskAll asks the providers that can be asked how the payments went that they haven't
// reported on. It stops after a while, so that one that doesn't answer can't hold up the
// other jobs: the rest wait for the next time.
func (l *Ledger) AskAll(ctx context.Context) error {
	const patience = 30 * time.Second
	codes := l.books.Providers.asked()
	if len(codes) == 0 {
		return nil
	}
	now := l.books.Now()
	waiting, err := store.New(l.books.DB).ListPaymentsToCheck(ctx, store.ListPaymentsToCheckParams{
		Providers: codes, StartedBefore: now.Add(-domain.AskAfter), StartedAfter: now.Add(-domain.AskUntil),
		CheckedBefore: new(now.Add(-domain.AskEvery)),
	})
	if err != nil {
		return wrap(err, "the payments to ask about")
	}
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	for _, p := range waiting {
		if ctx.Err() != nil {
			break
		}
		if err := l.ask(ctx, p.ID, domain.AskEvery); err != nil {
			l.books.Log.WarnContext(ctx, "ask how a payment went",
				logger.Err(err), slog.String("reference", p.Reference))
		}
	}
	return nil
}

// Prompt is a payment that waits at a provider which only pretends to take money, for the
// page that plays its checkout. Knowing the reference is the permission.
func (l *Ledger) Prompt(ctx context.Context, reference string) (domain.Payment, payments.Provider, error) {
	missing := apperror.NotFound("There is no payment with this reference.")
	row, err := store.New(l.books.DB).GetPaymentByReference(ctx, reference)
	if err := found(err, missing, "a payment"); err != nil {
		return domain.Payment{}, nil, err
	}
	provider, ok := l.books.Providers.Find(row.Payment.Provider)
	if !ok || !provider.Mock() {
		return domain.Payment{}, nil, missing
	}
	return paymentFor(row.Payment, row.InvoiceNumber, row.Company), provider, nil
}
