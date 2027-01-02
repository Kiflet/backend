package app

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/alerts"
	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/billing/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/database/databasetest"
	"github.com/kiflet/backend/internal/platform/live"
	"github.com/kiflet/backend/pkg/payments"
)

var (
	addis   = time.FixedZone("EAT", 3*60*60)
	now     = time.Date(2026, 12, 11, 9, 30, 0, 0, addis)
	errDown = errors.New("the connection was lost")
	company = uuid.New()
	almaz   = identity.Actor{TenantID: company, UserID: uuid.New(), Name: "Almaz", Role: "admin", IP: "10.0.0.1"}
	// hana dispatches, and has nothing to do with money.
	hana = identity.Actor{TenantID: company, UserID: uuid.New(), Name: "Hana", Role: "dispatcher"}
	// kebede runs the platform.
	kebede = identity.Actor{TenantID: uuid.New(), UserID: uuid.New(), Name: "Kebede", Role: "platform_admin"}
)

// paying is the company on the Business plan, whose period is December.
func paying() store.Tenant {
	return store.Tenant{
		ID: company, Name: "Abay Freight", RegionCity: "Addis Ababa", IsActive: true, Tin: new("0012345678"),
		Plan: domain.Business, BillingCycle: domain.Monthly, MaxDrivers: 50, SmsQuota: 3000, SmsMonthQuota: 3000,
		PeriodStart: new(now.AddDate(0, 0, -10)), PeriodEnd: new(now.AddDate(0, 0, 20)),
		SubscribedAt: new(now.AddDate(0, 0, -40)), BillingAnchorDay: new(int32(1)),
		SmsBilledMonth: new(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)),
	}
}

// trying is the company on its trial.
func trying() store.Tenant {
	return store.Tenant{
		ID: company, Name: "Abay Freight", RegionCity: "Addis Ababa", IsActive: true, CreatedAt: now.AddDate(0, 0, -9),
		Plan: domain.Trial, BillingCycle: domain.Monthly, MaxDrivers: 10, SmsQuota: 500, SmsMonthQuota: 500,
		TrialEndsAt: new(now.AddDate(0, 0, 5)),
	}
}

// owed is an open invoice of the company's.
func owed(kind string) store.Invoice {
	return store.Invoice{
		ID: uuid.New(), TenantID: &company, Number: "INV-2026-00007", Kind: kind, Plan: domain.Business,
		BillingCycle: domain.Monthly, PeriodStart: new(now.AddDate(0, 0, -10)), PeriodEnd: new(now.AddDate(0, 0, 20)),
		Lines: []domain.Line{{Description: "A plan", Quantity: 1, Unit: 900_000, Amount: 900_000}}, SubtotalSantim: 900_000,
		VatSantim: 135_000, TotalSantim: 1_035_000, Status: domain.InvoiceOpen, IssuedAt: now, DueAt: now.AddDate(0, 0, 7),
		CustomerName: "Abay Freight",
	}
}

// played plays Postgres and the rest of the app.
type played struct {
	*databasetest.Postgres

	drivers  int64
	recorded []audit.Entry
	emailed  []notify.Email
	told     []live.Update
	raised   []alerts.Alert
	since    []time.Time
}

func newPlayed(a store.Tenant) *played {
	p := &played{Postgres: databasetest.New()}
	p.Finds["GetAccount"], p.Finds["HoldAccount"] = []any{a}, []any{a}
	p.Finds["NextInvoiceNumber"] = []any{int32(12)}
	p.Finds["ListContacts"] = []any{store.ListContactsRow{FullName: "Almaz", Email: "almaz@abay.et", Verified: true}}
	p.Makes["CreateInvoice"] = func(args []any) any {
		in := databasetest.As[store.CreateInvoiceParams](args)
		return store.Invoice{
			ID: uuid.New(), TenantID: in.TenantID, Number: in.Number, Kind: in.Kind, Plan: in.Plan,
			BillingCycle: in.BillingCycle, PeriodStart: in.PeriodStart, PeriodEnd: in.PeriodEnd, Lines: in.Lines,
			Usage: in.Usage, SubtotalSantim: in.SubtotalSantim, VatSantim: in.VatSantim, TotalSantim: in.TotalSantim,
			Status: domain.InvoiceOpen, IssuedAt: in.IssuedAt, DueAt: in.DueAt, CustomerName: in.CustomerName,
		}
	}
	p.Makes["CreatePayment"] = func(args []any) any {
		in := databasetest.As[store.CreatePaymentParams](args)
		return store.Payment{
			ID: uuid.New(), TenantID: in.TenantID, InvoiceID: in.InvoiceID, Provider: in.Provider,
			Reference: in.Reference, ProviderRef: in.ProviderRef, AmountSantim: in.AmountSantim, Status: in.Status,
			CreatedAt: now, CompletedAt: in.CompletedAt,
		}
	}
	return p
}

// books are made with the providers given.
func (p *played) books(providers ...payments.Provider) *Books {
	return NewBooks(BooksDeps{
		DB: p, Audit: p, Emails: p, Dashboards: p, Providers: providers, Now: func() time.Time { return now.UTC() },
		Words: domain.Words{Product: "Kiflet", Site: "https://kiflet.example", Zone: addis},
		Log:   slog.New(slog.DiscardHandler),
	})
}

// actions are what the audit log was told, in order.
func (p *played) actions() string {
	var out []string
	for _, e := range p.recorded {
		out = append(out, string(e.Action))
	}
	return strings.Join(out, " ")
}

// subjects are those of the emails that were sent, in order.
func (p *played) subjects() string {
	var out []string
	for _, e := range p.emailed {
		out = append(out, e.Subject)
	}
	return strings.Join(out, "; ")
}

// The rest of the app.

func (p *played) CountDrivers(context.Context, database.Conn, uuid.UUID) (int64, error) {
	return p.drivers, p.Fails["drivers"]
}

func (p *played) CountStaff(context.Context, database.Conn, uuid.UUID) (int64, error) {
	return 3, p.Fails["staff"]
}

func (p *played) CountInService(context.Context, database.Conn, uuid.UUID) (int64, error) {
	return 4, p.Fails["vehicles"]
}

func (p *played) CountCreatedSince(_ context.Context, _ database.Conn, s shipments.CreatedSince) (int64, error) {
	p.since = append(p.since, s.CreatedAt)
	return 5, p.Fails["booked"]
}

func (p *played) CountDeliveredSince(_ context.Context, _ database.Conn, s shipments.DeliveredSince) (int64, error) {
	p.since = append(p.since, *s.ActualDelivery)
	return 6, p.Fails["delivered"]
}

func (p *played) PartsSentSince(_ context.Context, _ database.Conn, _ uuid.UUID, since time.Time) (int64, error) {
	p.since = append(p.since, since)
	return 7, p.Fails["texts"]
}

func (p *played) Write(_ context.Context, _ database.Conn, e audit.Entry) {
	p.recorded = append(p.recorded, e)
}

func (p *played) Queue(_ context.Context, _ *database.Tx, m notify.Email) {
	p.emailed = append(p.emailed, m)
}

func (p *played) Send(_ context.Context, _ uuid.UUID, u live.Update) { p.told = append(p.told, u) }

func (p *played) Raise(_ context.Context, _ *database.Tx, a alerts.Alert) error {
	p.raised = append(p.raised, a)
	return p.Fails["alerts"]
}

func same[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
}

// refused checks that err is refused, saying so.
func refused(t *testing.T, what string, err error, said string) {
	t.Helper()
	if e, ok := apperror.As(err); !ok || e.Message != said {
		t.Errorf("%s: %v, want it refused with %q", what, err, said)
	}
}

// eachFailing runs do with each of these failing in turn, and wants the failure back, with
// nothing kept.
func eachFailing(t *testing.T, start func() *played, do func(p *played) error, names ...string) {
	t.Helper()
	for _, name := range names {
		p := start()
		p.Fails[name] = errDown
		if err := do(p); !errors.Is(err, errDown) || p.Committed {
			t.Errorf("without %s: %v, kept %v; want the failure, and nothing kept", name, err, p.Committed)
		}
	}
}
