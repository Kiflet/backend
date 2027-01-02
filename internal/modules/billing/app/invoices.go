package app

import (
	"context"
	"log/slog"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/billing/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/payments"
)

var (
	errNoInvoice = apperror.NotFound("Invoice not found.")
	errNoPayment = apperror.NotFound("Payment not found.")
	errNoCompany = apperror.NotFound("Company not found.")
)

// Invoices are a company's, for its admins to read and pay (FR-044).
type Invoices struct{ books *Books }

// NewInvoices makes Invoices.
func NewInvoices(books *Books) *Invoices { return &Invoices{books} }

// Detail is an invoice with the money that came for it, and the tries at paying it, newest
// first.
type Detail struct {
	domain.Invoice
	Payments []domain.Payment
}

// Get is one of a company's invoices.
func (v *Invoices) Get(ctx context.Context, by identity.Actor, id uuid.UUID) (Detail, error) {
	if !by.CanManageCompany() {
		return Detail{}, identity.ErrNotAllowed
	}
	row, err := store.New(v.books.DB).GetInvoice(ctx, store.GetInvoiceParams{ID: id, TenantID: &by.TenantID})
	if err := found(err, errNoInvoice, "an invoice"); err != nil {
		return Detail{}, err
	}
	return detail(ctx, v.books.DB, invoiceOf(row))
}

// detail reads the payments of an invoice.
func detail(ctx context.Context, conn database.Conn, i domain.Invoice) (Detail, error) {
	out := Detail{Invoice: i}
	rows, err := store.New(conn).ListPaymentsByInvoice(ctx, store.ListPaymentsByInvoiceParams{
		InvoiceID: i.ID, TenantID: i.Company,
	})
	for _, r := range rows {
		out.Payments = append(out.Payments, paymentOf(r))
	}
	return out, wrap(err, "an invoice's payments")
}

// Payer is who pays for a company.
type Payer struct {
	identity.Actor
	Company string
	// EmailConfirmed is whether their address is known to be theirs.
	EmailConfirmed bool
}

// Started is a payment that waits for its payer at the provider's page.
type Started struct {
	Payment uuid.UUID
	Page    string
}

// Pay starts paying an invoice with a provider that has a checkout. The payment waits while
// the payer is at the provider's page, and ends when the provider reports how it went
// (Ledger). The payer's email must be confirmed, since the receipt and later invoices go
// there.
func (v *Invoices) Pay(ctx context.Context, by Payer, invoice uuid.UUID, provider string) (Started, error) {
	if !by.CanManageCompany() {
		return Started{}, identity.ErrNotAllowed
	}
	if !by.EmailConfirmed {
		return Started{}, apperror.Forbidden("Confirm your email address before paying: receipts and invoices are " +
			"sent there. Open the link we emailed you, or send it again from Your account.")
	}
	chosen, ok := v.books.Providers.Find(provider)
	if !ok {
		return Started{}, apperror.Invalid("provider", "Choose how to pay.")
	}
	starter, ok := chosen.(payments.Starter)
	if !ok {
		return Started{}, apperror.Invalid("provider",
			"Pay with "+chosen.Label()+" from your phone, quoting the invoice's reference.")
	}
	p, err := v.begin(ctx, by.Actor, invoice, provider)
	if err != nil {
		return Started{}, err
	}
	q := store.New(v.books.DB)
	checkout, err := starter.Start(ctx, v.books.Words.Charge(p, by.Company))
	if err != nil {
		about := []any{slog.String("provider", provider), slog.String("reference", p.Reference)}
		v.books.Log.ErrorContext(ctx, "start a payment", append(about, logger.Err(err))...)
		err := q.FinishPayment(ctx, store.FinishPaymentParams{
			ID: p.ID, Status: domain.PaymentFailed, Note: new("The provider could not be reached."),
		})
		if err != nil { // it expires instead
			v.books.Log.ErrorContext(ctx, "note that a payment failed", append(about, logger.Err(err))...)
		}
		return Started{}, apperror.Conflict(chosen.Label() +
			" could not be reached. Try again in a moment, or pay by bank transfer.")
	}
	if checkout.ProviderRef != "" {
		err := q.SetProviderRef(ctx, store.SetProviderRefParams{ID: p.ID, ProviderRef: &checkout.ProviderRef})
		if err != nil { // the payer can go on: the provider is asked by our reference
			v.books.Log.ErrorContext(ctx, "keep the provider's name for a payment",
				logger.Err(err), slog.String("reference", p.Reference))
		}
	}
	return Started{Payment: p.ID, Page: checkout.RedirectURL}, nil
}

// begin records a try at paying an open invoice.
func (v *Invoices) begin(
	ctx context.Context, by identity.Actor, invoice uuid.UUID, provider string,
) (domain.Payment, error) {
	var out domain.Payment
	err := v.books.DB.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		q := store.New(tx)
		held, err := q.HoldInvoice(ctx, store.HoldInvoiceParams{ID: invoice, TenantID: &by.TenantID})
		if err := found(err, errNoInvoice, "hold an invoice"); err != nil {
			return err
		}
		i := invoiceOf(held)
		if err := i.Payable(); err != nil {
			return err
		}
		row, err := q.CreatePayment(ctx, store.CreatePaymentParams{
			TenantID: &by.TenantID, InvoiceID: i.ID, Provider: provider, Reference: domain.NewReference(),
			AmountSantim: i.Total, Status: domain.PaymentPending,
		})
		if err != nil {
			return wrap(err, "start a payment")
		}
		out = paymentFor(row, i.Number, i.BilledTo.Name)
		v.books.Audit.Write(ctx, tx, audit.Entry{
			Action: "payment_started", EntityType: onInvoice, EntityID: i.ID, NewValue: map[string]any{
				"invoice": i.Number, "provider": provider, "amount": payments.FormatETB(i.Total),
			},
		}.By(by))
		return nil
	})
	return out, err
}
