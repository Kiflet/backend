package app

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/billing/store"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
)

// read is a company, as it is on conn.
func read(ctx context.Context, conn database.Conn, id uuid.UUID) (domain.Account, error) {
	row, err := store.New(conn).GetAccount(ctx, id)
	if err := found(err, tenancy.ErrNoCompany, "a company's plan"); err != nil {
		return domain.Account{}, err
	}
	return accountOf(row), nil
}

// hold is a company, held until the transaction ends. What it pays for and what it owes
// change only while it is held, and where its invoice is held too, that comes after it.
func hold(ctx context.Context, tx *database.Tx, id uuid.UUID) (domain.Account, error) {
	row, err := store.New(tx).HoldAccount(ctx, id)
	if err := found(err, tenancy.ErrNoCompany, "hold a company's plan"); err != nil {
		return domain.Account{}, err
	}
	return accountOf(row), nil
}

// oldestDebt is the oldest invoice that a company owes; nil for none.
func oldestDebt(ctx context.Context, conn database.Conn, company uuid.UUID) (*domain.Debt, error) {
	row, err := store.New(conn).GetOldestDebt(ctx, &company)
	if none(err) {
		return nil, nil //nolint:nilnil // it owes nothing
	}
	if err != nil {
		return nil, wrap(err, "what a company owes")
	}
	return &domain.Debt{Number: row.Number, DueAt: row.DueAt}, nil
}

// openInvoice is an invoice that waits to be paid, as a query found it; nil for none.
func openInvoice(row store.Invoice, err error) (*domain.Invoice, error) {
	if none(err) {
		return nil, nil //nolint:nilnil // nothing waits
	}
	if err != nil {
		return nil, wrap(err, "an invoice that waits to be paid")
	}
	return new(invoiceOf(row)), nil
}

func accountOf(r store.Tenant) domain.Account {
	a := domain.Account{
		ID: r.ID, Name: r.Name, City: r.RegionCity, TIN: r.Tin, Email: r.ContactEmail, Active: r.IsActive,
		CreatedAt: r.CreatedAt, TrialEnds: r.TrialEndsAt,
		Subscription: domain.Subscription{
			Plan: r.Plan, Cycle: r.BillingCycle, Drivers: r.MaxDrivers, Texts: r.SmsQuota,
			PeriodStart: r.PeriodStart, PeriodEnd: r.PeriodEnd, SubscribedAt: r.SubscribedAt,
			NextPlan: r.PendingPlan, NextCycle: r.PendingCycle, BillingDay: r.BillingAnchorDay,
			StoppedAt: r.RenewalCancelledAt,
		},
		TextsBilledTo: r.SmsBilledMonth, MonthTexts: r.SmsMonthQuota,
	}
	if r.EnterprisePriceSantim != nil {
		a.Offer = &domain.Offer{
			Monthly: *r.EnterprisePriceSantim, Drivers: r.EnterpriseMaxDrivers, Texts: r.EnterpriseSmsQuota,
		}
	}
	return a
}

func invoiceOf(r store.Invoice) domain.Invoice {
	return domain.Invoice{
		ID: r.ID, Company: r.TenantID, Number: r.Number, Kind: r.Kind, Plan: r.Plan, Cycle: r.BillingCycle,
		PeriodStart: r.PeriodStart, PeriodEnd: r.PeriodEnd, Lines: r.Lines, Texts: r.Usage,
		Subtotal: r.SubtotalSantim, VAT: r.VatSantim, Total: r.TotalSantim, Status: r.Status,
		IssuedAt: r.IssuedAt, DueAt: r.DueAt, PaidAt: r.PaidAt, VoidedAt: r.VoidedAt,
		BilledTo: domain.BilledTo{Name: r.CustomerName, TIN: r.CustomerTin, City: r.CustomerCity},
	}
}

func invoicesOf(rows []store.Invoice) []domain.Invoice {
	out := make([]domain.Invoice, len(rows))
	for i, r := range rows {
		out[i] = invoiceOf(r)
	}
	return out
}

func paymentOf(r store.Payment) domain.Payment {
	return domain.Payment{
		ID: r.ID, Company: r.TenantID, InvoiceID: r.InvoiceID, Provider: r.Provider,
		Reference: r.Reference, ProviderRef: r.ProviderRef, Payer: r.PayerPhone, Amount: r.AmountSantim,
		Status: r.Status, Note: r.Note, RefundDue: r.RefundDue, CreatedAt: r.CreatedAt, CompletedAt: r.CompletedAt,
	}
}

// paymentFor is a payment with the invoice that it is for, and the company's name now.
func paymentFor(r store.Payment, invoice, company string) domain.Payment {
	p := paymentOf(r)
	p.InvoiceNumber, p.CompanyName = invoice, company
	return p
}

// save keeps what a company pays for.
func save(ctx context.Context, tx *database.Tx, company uuid.UUID, s domain.Subscription) error {
	return wrap(store.New(tx).SaveSubscription(ctx, store.SaveSubscriptionParams{
		ID: company, Plan: s.Plan, BillingCycle: s.Cycle, MaxDrivers: s.Drivers, SmsQuota: s.Texts,
		PeriodStart: s.PeriodStart, PeriodEnd: s.PeriodEnd, SubscribedAt: s.SubscribedAt,
		PendingPlan: s.NextPlan, PendingCycle: s.NextCycle, BillingAnchorDay: s.BillingDay,
		RenewalCancelledAt: s.StoppedAt,
	}), "save a subscription")
}
