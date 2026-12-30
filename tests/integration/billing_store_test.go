//go:build integration

package integration

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	auditapp "github.com/kiflet/backend/internal/modules/audit/app"
	billingapp "github.com/kiflet/backend/internal/modules/billing/app"
	billing "github.com/kiflet/backend/internal/modules/billing/domain"
	billingstore "github.com/kiflet/backend/internal/modules/billing/store"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/live"
	"github.com/kiflet/backend/pkg/payments"
)

// unheard is told what billing tells people, and tells no one. No company has drivers for it.
type unheard struct{}

func (unheard) Queue(context.Context, *database.Tx, notify.Email)                     {}
func (unheard) Send(context.Context, uuid.UUID, live.Update)                          {}
func (unheard) CountDrivers(context.Context, database.Conn, uuid.UUID) (int64, error) { return 0, nil }

// TestMoneyOfAnotherCompany (FR-005, FR-044 AC-044.5): a company's invoices, payments, contacts and
// texts, asked for or changed as if they were another company's, are never seen or touched,
// on a connection that sees every company's rows.
func TestMoneyOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	ours, theirs := e.company("Asking Billing"), e.company("Asked Billing")
	us, them := adminOf(t, ours), adminOf(t, theirs)
	db, log, now := everyRow{pool}, slog.New(slog.DiscardHandler), time.Now()
	books := billingapp.NewBooks(billingapp.BooksDeps{
		DB: db, Audit: auditapp.NewLog(log), Emails: unheard{}, Dashboards: unheard{}, Now: time.Now, Log: log,
		Providers: billingapp.Providers{payments.NewMock("telebirr", "telebirr", []byte("secret"), func(string) string { return "/" })},
		Words:     billing.Words{Product: "Kiflet", Site: "https://kiflet.example", Zone: time.UTC},
	})
	plans, invoices, ledger := billingapp.NewPlans(books, unheard{}), billingapp.NewInvoices(books), billingapp.NewLedger(books)
	q := billingstore.New(db)

	// They chose a plan, started paying for it, and owe for a renewal.
	starter := billing.Choice{Plan: billing.Starter, Cycle: billing.Monthly}
	chosen, err := plans.Choose(everyone, them, starter)
	if err != nil {
		t.Fatal(err)
	}
	plan := chosen.Invoice.ID
	started, err := invoices.Pay(everyone, billingapp.Payer{Actor: them, Company: "Asked Billing", EmailConfirmed: true}, plan, "telebirr")
	if err != nil {
		t.Fatal(err)
	}
	debt, err := q.CreateInvoice(everyone, billingstore.CreateInvoiceParams{
		TenantID: &them.TenantID, Number: "INV-2020-" + uuid.NewString()[:8], Kind: billing.ForRenewal, Plan: billing.Starter,
		BillingCycle: billing.Monthly, Lines: []billing.Line{}, SubtotalSantim: 100, VatSantim: 15, TotalSantim: 115,
		IssuedAt: now, DueAt: now, CustomerName: "Asked Billing",
	})
	if err != nil {
		t.Fatal(err)
	}

	missing := func(what string, err error) {
		t.Helper()
		if e, ok := apperror.As(err); !ok || e.Kind != apperror.KindNotFound {
			t.Errorf("theirs %s as ours: %v", what, err)
		}
	}
	_, err = invoices.Get(everyone, us, plan)
	missing("read", err)
	_, err = invoices.Pay(everyone, billingapp.Payer{Actor: us, EmailConfirmed: true}, plan, "telebirr")
	missing("paid", err)
	_, err = ledger.Payment(everyone, us, started.Payment)
	missing("payment read", err)
	o, err := plans.Overview(everyone, us)
	if err != nil || len(o.Invoices) != 0 || o.Standing.Debt != nil {
		t.Errorf("our billing page: %+v, %v", o, err)
	}
	for what, find := range map[string]func() error{
		"debt":    func() error { _, err := q.GetOldestDebt(everyone, &us.TenantID); return err },
		"renewal": func() error { _, err := q.GetOpenRenewal(everyone, &us.TenantID); return err },
		"choice":  func() error { _, err := q.GetOpenPlanInvoice(everyone, &us.TenantID); return err },
		"invoice": func() error {
			_, err := q.HoldInvoice(everyone, billingstore.HoldInvoiceParams{ID: plan, TenantID: &us.TenantID})
			return err
		},
		"payment": func() error {
			_, err := q.GetPayment(everyone, billingstore.GetPaymentParams{ID: started.Payment, TenantID: &us.TenantID})
			return err
		},
	} {
		if err := find(); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("their %s is found as ours: %v", what, err)
		}
	}
	if list, err := q.ListPaymentsByInvoice(everyone, billingstore.ListPaymentsByInvoiceParams{InvoiceID: plan, TenantID: &us.TenantID}); err != nil || len(list) != 0 {
		t.Errorf("their invoice's payments as ours: %+v, %v", list, err)
	}
	if who, err := q.ListContacts(everyone, us.TenantID); err != nil || len(who) != 1 || who[0].Email != ours.email {
		t.Errorf("our contacts are %+v, %v", who, err)
	}

	// Nothing that we do about ours reaches theirs.
	if _, err := plans.Choose(everyone, us, starter); err != nil {
		t.Fatal(err)
	}
	if _, err := plans.Choose(everyone, us, billing.Choice{Plan: billing.Business, Cycle: billing.Annual}); err != nil {
		t.Fatal(err)
	}
	if err := q.MarkInvoicePaid(everyone, billingstore.MarkInvoicePaidParams{ID: plan, TenantID: &us.TenantID, PaidAt: &now}); err != nil {
		t.Fatal(err)
	}
	if n, err := q.VoidInvoice(everyone, billingstore.VoidInvoiceParams{ID: debt.ID, TenantID: &us.TenantID}); err != nil || n != 0 {
		t.Errorf("%d of theirs cancelled as ours, %v", n, err)
	}
	if o, err = plans.Overview(everyone, them); err != nil || len(o.ToPay()) != 2 {
		t.Errorf("they have to pay %+v, %v, want both as they were", o.ToPay(), err)
	}
	if o, err = plans.Overview(everyone, us); err != nil || len(o.ToPay()) != 1 || o.ToPay()[0].Plan != billing.Business {
		t.Errorf("we have to pay %+v, %v, want only the last choice", o.ToPay(), err)
	}
}

// TestCountedForEachCompany (FR-005, FR-044): what is counted and told of once is so
// for each company by itself.
func TestCountedForEachCompany(t *testing.T) {
	e := newEnv(t)
	us, them := adminOf(t, e.company("Counting Billing")).TenantID, adminOf(t, e.company("Counted Billing")).TenantID
	q, now := billingstore.New(everyRow{pool}), time.Now()
	texts := func(company uuid.UUID, status, direction string, parts int, at time.Time) {
		t.Helper()
		exec(t, `INSERT INTO sms_messages (tenant_id, phone, body, purpose, status, direction, segments, sent_at)
			VALUES ($1, '0911000000', 'A text', 'test', $2, $3, $4, $5)`, company, status, direction, parts, at)
	}
	texts(them, "sent", "outbound", 3, now.Add(-time.Hour))
	texts(them, "sent", "outbound", 1, now.Add(-30*time.Minute))
	texts(them, "sent", "outbound", 1, now)                    // from now on is the next period's
	texts(them, "sent", "outbound", 1, now.Add(-25*time.Hour)) // the period before
	texts(them, "failed", "outbound", 1, now.Add(-time.Hour))  // never went
	texts(them, "received", "inbound", 1, now.Add(-time.Hour)) // came from a driver
	texts(us, "sent", "outbound", 2, now.Add(-time.Hour))
	for company, want := range map[uuid.UUID]int64{us: 2, them: 4} {
		got, err := q.CountTextsSent(everyone, billingstore.CountTextsSentParams{
			TenantID: &company, Since: new(now.AddDate(0, 0, -1)), Until: &now,
		})
		if err != nil || got != want {
			t.Errorf("%d parts sent, %v, want %d", got, err, want)
		}
	}
	for _, company := range []uuid.UUID{us, them} {
		for n, want := range []int64{1, 0} {
			got, err := q.AddNotice(everyone, billingstore.AddNoticeParams{TenantID: company, Kind: "overdue", Episode: "INV-1"})
			if err != nil || got != want {
				t.Errorf("notice %d: %d, %v, want %d", n+1, got, err, want)
			}
		}
	}
}
