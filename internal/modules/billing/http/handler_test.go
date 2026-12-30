package http

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/billing/app"
	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/pkg/payments"
)

var (
	addis   = time.FixedZone("EAT", 3*60*60)
	now     = time.Date(2026, 12, 11, 9, 30, 0, 0, addis)
	inUTC   = now.UTC()
	company = uuid.New()
	almaz   = identity.Actor{TenantID: company, UserID: uuid.New(), Name: "Almaz", Role: "admin"}
	errDown = errors.New("the connection was lost")
)

// played plays the use cases: it answers with what it is given, and keeps what it is told.
type played struct {
	overview  app.Overview
	chosen    app.Chosen
	invoice   app.Detail
	payment   domain.Payment
	money     app.Money
	providers app.Providers
	bank      string
	sandbox   string
	fails     map[string]error
	payer     identity.Principal

	did   []string
	about uuid.UUID
	said  []string // what was typed
	paid  app.Payer
}

// asked notes what was asked, and is the error that it ends in.
func (p *played) asked(by uuid.UUID, what string, about uuid.UUID, said ...string) error {
	p.did, p.about, p.said = append(p.did, what), about, said
	if by != company {
		return errors.New("another company's")
	}
	return p.fails[what]
}

// Its five sides.
type (
	playedPlans    struct{ *played }
	playedInvoices struct{ *played }
	playedPayments struct{ *played }
	playedUsage    struct{ *played }
	playedOperator struct{ *played }
)

func (p playedPlans) Overview(_ context.Context, by identity.Actor) (app.Overview, error) {
	return p.overview, p.asked(by.TenantID, "overview", uuid.Nil)
}

func (p playedPlans) Choose(_ context.Context, by identity.Actor, c domain.Choice) (app.Chosen, error) {
	return p.chosen, p.asked(by.TenantID, "choose", uuid.Nil, c.Plan, c.Cycle)
}

func (p playedPlans) StopRenewal(_ context.Context, by identity.Actor) (string, error) {
	return "Stopped.", p.asked(by.TenantID, "stop", uuid.Nil)
}

func (p playedPlans) ResumeRenewal(_ context.Context, by identity.Actor) (string, error) {
	return "Resumed.", p.asked(by.TenantID, "resume", uuid.Nil)
}

func (p playedInvoices) Get(_ context.Context, by identity.Actor, id uuid.UUID) (app.Detail, error) {
	return p.invoice, p.asked(by.TenantID, "invoice", id)
}

func (p playedInvoices) Pay(_ context.Context, by app.Payer, id uuid.UUID, provider string) (app.Started, error) {
	p.paid = by
	return app.Started{Payment: p.payment.ID, Page: "https://telebirr.example/pay"}, p.asked(by.TenantID, "pay", id, provider)
}

func (p playedPayments) Payment(_ context.Context, by identity.Actor, id uuid.UUID) (domain.Payment, error) {
	return p.payment, p.asked(by.TenantID, "payment", id)
}

func (p playedUsage) Of(_ context.Context, id uuid.UUID) (app.Used, error) {
	return app.Used{
		Drivers: 5, Vehicles: 4, Staff: 3, Booked: 20, Delivered: 18, Texts: 700, DriversAllowed: 50, TextsAllowed: 3000,
	}, p.asked(id, "usage", uuid.Nil)
}

func (p playedOperator) Money(_ context.Context, by identity.Actor) (app.Money, error) {
	return p.money, p.asked(by.TenantID, "money", uuid.Nil)
}

func (p playedOperator) Invoice(_ context.Context, by identity.Actor, id uuid.UUID) (app.Detail, error) {
	return p.invoice, p.asked(by.TenantID, "any invoice", id)
}

func (p playedOperator) MarkPaid(_ context.Context, by identity.Actor, id uuid.UUID, reference, note string) error {
	return p.asked(by.TenantID, "mark paid", id, reference, note)
}

func (p playedOperator) MarkRefunded(_ context.Context, by identity.Actor, id uuid.UUID, reference string) error {
	return p.asked(by.TenantID, "mark refunded", id, reference)
}

func (p playedOperator) CancelInvoice(_ context.Context, by identity.Actor, id uuid.UUID, reason string) error {
	return p.asked(by.TenantID, "cancel", id, reason)
}

// till plays telebirr, whose payers pay at a checkout.
type till struct{}

func (till) Code() string        { return "telebirr" }
func (till) Label() string       { return "telebirr" }
func (till) Mock() bool          { return false }
func (till) Flow() payments.Flow { return payments.FlowCheckout }
func (till) Start(context.Context, payments.Charge) (payments.Checkout, error) {
	return payments.Checkout{}, nil
}

// cbeBirr is CBE Birr, played by a page of this app when standIn is set.
func cbeBirr(t *testing.T, standIn bool) *payments.CBEBirr {
	t.Helper()
	out, err := payments.NewCBEBirr(payments.CBEBirrConfig{
		MerchantID: "123456", Username: "cbe", Password: "secret", StandIn: standIn,
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// newPlayed has a company on the Business plan, with an open invoice for its renewal.
func newPlayed() *played {
	a := domain.Account{
		ID: company, Name: "Abay Freight", City: "Addis Ababa", TIN: new("0012345678"), Email: new("office@abay.et"), Active: true,
		Subscription: domain.Subscription{
			Plan: domain.Business, Cycle: domain.Monthly, Drivers: 50, Texts: 3000,
			PeriodStart: new(now.AddDate(0, 0, -10)), PeriodEnd: new(now.AddDate(0, 0, 20)),
		},
	}
	i := domain.Invoice{
		ID: uuid.New(), Company: &company, CompanyName: "Abay Freight", Number: "INV-2026-00007", Kind: domain.ForRenewal,
		Plan: domain.Business, Cycle: domain.Monthly, Status: domain.InvoiceOpen, IssuedAt: now, DueAt: now.AddDate(0, 0, 7),
		Lines:    []domain.Line{{Description: "A month", Quantity: 1, Unit: 900_000, Amount: 900_000}},
		Texts:    &domain.Texts{Month: "2026-11", Sent: 3120, Included: 3000, Extra: 120},
		Subtotal: 900_000, VAT: 135_000, Total: 1_035_000,
	}
	i.BilledTo.Name, i.BilledTo.TIN, i.BilledTo.City = a.Name, a.TIN, &a.City
	pay := domain.Payment{
		ID: uuid.New(), Company: &company, CompanyName: "Abay Freight", InvoiceID: i.ID, InvoiceNumber: i.Number,
		Provider: "telebirr", Reference: "PAY-ABC", Amount: i.Total, Status: domain.PaymentPending, CreatedAt: now,
		Payer: new("0911223344"),
	}
	return &played{
		overview: app.Overview{
			Account: a, Running: true, Offers: domain.Situation{Account: a, ActiveDrivers: 5, Now: now}.Offers(),
			Standing: domain.Standing{State: domain.Active}, Invoices: []domain.Invoice{i},
		},
		invoice: app.Detail{Invoice: i, Payments: []domain.Payment{pay}}, payment: pay, providers: app.Providers{till{}},
		fails: map[string]error{}, payer: identity.Principal{TenantID: company, TenantName: "Abay Freight", EmailVerified: true},
	}
}

// ask is the answer to "METHOD /path".
func (p *played) ask(request, body string) *httptest.ResponseRecorder {
	h := New(Deps{
		Plans: playedPlans{p}, Invoices: playedInvoices{p}, Payments: playedPayments{p}, Usage: playedUsage{p},
		Operator: playedOperator{p}, Providers: p.providers, BankDetails: p.bank, SupportEmail: "help@kiflet.example",
		Sandbox: p.sandbox, Now: func() time.Time { return now },
		Accounts: playedAccounts{p}, Companies: playedAccounts{p}, Tickets: playedTickets{p},
	})
	ops := apihttp.Operations(struct {
		apihttp.NotMoved
		*Handler
	}{Handler: h}, apihttp.NewErrors(slog.New(slog.DiscardHandler)))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /plans", ops.ListPlans)
	mux.HandleFunc("GET /billing", ops.GetBilling)
	mux.HandleFunc("POST /billing/plan", ops.ChoosePlan)
	mux.HandleFunc("POST /billing/stop", ops.StopRenewal)
	mux.HandleFunc("POST /billing/resume", ops.ResumeRenewal)
	mux.HandleFunc("GET /invoices/{id}", ops.GetInvoice)
	mux.HandleFunc("POST /invoices/{id}/pay", ops.PayInvoice)
	mux.HandleFunc("GET /payments/{id}", ops.GetPayment)
	mux.HandleFunc("GET /platform/billing", ops.GetPlatformBilling)
	mux.HandleFunc("GET /platform/companies", ops.ListCompanies)
	mux.HandleFunc("GET /platform/companies/{id}", ops.GetCompany)
	mux.HandleFunc("POST /platform/companies/{id}/trial", ops.ExtendTrial)
	mux.HandleFunc("PUT /platform/companies/{id}/offer", ops.SetEnterpriseOffer)
	mux.HandleFunc("DELETE /platform/companies/{id}/offer", ops.WithdrawEnterpriseOffer)
	mux.HandleFunc("POST /platform/companies/{id}/suspend", ops.SuspendCompany)
	mux.HandleFunc("POST /platform/companies/{id}/restore", ops.RestoreCompany)
	mux.HandleFunc("GET /platform/invoices/{id}", ops.GetPlatformInvoice)
	mux.HandleFunc("POST /platform/invoices/{id}/paid", ops.MarkInvoicePaid)
	mux.HandleFunc("POST /platform/invoices/{id}/cancel", ops.CancelInvoice)
	mux.HandleFunc("POST /platform/payments/{id}/refunded", ops.MarkPaymentRefunded)
	method, path, _ := strings.Cut(request, " ")
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r.WithContext(identity.WithActor(identity.WithPrincipal(r.Context(), &p.payer), almaz)))
	return w
}

// read is an answer's body, of a status.
func read[T any](t *testing.T, w *httptest.ResponseRecorder, status int) (out T) {
	t.Helper()
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != status {
		t.Fatalf("status %d, want %d, %v: %s", w.Code, status, err, w.Body)
	}
	return out
}

// same compares what was answered as JSON, which says where they differ.
func same(t *testing.T, what string, got, want any) {
	t.Helper()
	if reflect.DeepEqual(got, want) {
		return
	}
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	t.Errorf("%s:\n%s\nwant\n%s", what, g, w)
}

func label(code, label string) api.CodeLabel { return api.CodeLabel{Code: code, Label: label} }

// summary is the open invoice as a list shows it.
func (p *played) summary() api.InvoiceSummary {
	return api.InvoiceSummary{
		Id: p.invoice.ID, Number: "INV-2026-00007", Kind: label("renewal", "Renewal"), Status: label("open", "Open"),
		IssuedAt: inUTC, DueAt: inUTC.AddDate(0, 0, 7), TotalSantim: 1_035_000,
	}
}

func TestListPlans(t *testing.T) {
	got := read[api.Plans](t, newPlayed().ask("GET /plans", ""), 200)
	same(t, "the plans", got.Plans, []api.PublicPlan{
		{Code: "starter", Label: "Starter", SelfServe: true, Drivers: 10, Texts: 500, MonthlySantim: new(250_000), AnnualSantim: new(2_500_000)},
		{Code: "business", Label: "Business", SelfServe: true, Drivers: 50, Texts: 3000, MonthlySantim: new(900_000), AnnualSantim: new(9_000_000)},
		{Code: "enterprise", Label: "Enterprise", Drivers: 500, Texts: 10_000},
	})
	if got.TrialDays != domain.TrialDays || got.VatPercent != 15 || got.ExtraTextSantim != 50 || got.SupportEmail != "help@kiflet.example" {
		t.Errorf("%+v", got)
	}
}

func TestGetBilling(t *testing.T) {
	p := newPlayed()
	p.bank = "Commercial Bank of Ethiopia, account 1000"
	a := &p.overview.Account
	a.NextPlan, a.NextCycle = new(domain.Starter), new(domain.Annual)
	p.overview.Offers = domain.Situation{Account: *a, ActiveDrivers: 5, Now: now}.Offers()
	got := read[api.Billing](t, p.ask("GET /billing", ""), 200)
	same(t, "the billing page", got, api.Billing{
		Standing: api.Standing{State: "active"}, Renews: true, Actions: []string{"stop_renewal"},
		Plan: api.BillingPlan{
			Code: "business", Label: "Business", Cycle: new(label("monthly", "Monthly")), Drivers: 50, Texts: 3000,
			PeriodStart: new(inUTC.AddDate(0, 0, -10)), PeriodEnd: new(inUTC.AddDate(0, 0, 20)), PriceSantim: new(900_000),
		},
		NextPeriod: &api.BillingNext{
			From: inUTC.AddDate(0, 0, 20), Plan: new(label("starter", "Starter")), Cycle: new(label("annual", "Annual")),
		},
		ThisMonth: api.BillingMonth{Booked: 20, Delivered: 18, Vehicles: 4, Staff: 3},
		Drivers:   api.Allowance{Used: 5, Allowed: 50}, Texts: api.Allowance{Used: 700, Allowed: 3000},
		ToPay: []api.InvoiceSummary{p.summary()}, Invoices: []api.InvoiceSummary{p.summary()},
		Plans: []api.PlanOffer{
			{
				Code: "starter", Label: "Starter", Drivers: 10, Texts: 500, Next: true, Change: new("downgrade"),
				MonthlySantim: new(250_000), AnnualSantim: new(2_500_000),
			},
			{
				Code: "business", Label: "Business", Drivers: 50, Texts: 3000, Current: true,
				MonthlySantim: new(900_000), AnnualSantim: new(9_000_000),
			},
			{Code: "enterprise", Label: "Enterprise", Drivers: 500, Texts: 10_000},
		},
		BilledTo: api.BilledTo{
			Name: "Abay Freight", Tin: new("0012345678"), City: new("Addis Ababa"), Email: new("office@abay.et"),
		},
		WaysToPay: []api.CodeLabel{label("telebirr", "telebirr")}, BankDetails: &p.bank, VatPercent: 15, ExtraTextSantim: 50,
	})
	if !slices.Equal(p.did, []string{"overview", "usage"}) {
		t.Errorf("asked %v", p.did)
	}
}

func TestGetBillingOtherwise(t *testing.T) {
	p := newPlayed()
	p.overview.Ending, p.overview.Account.NextPlan = true, new(domain.Starter)
	if got := read[api.Billing](t, p.ask("GET /billing", ""), 200); got.Renews || got.NextPeriod != nil ||
		!slices.Equal(got.Actions, []string{"resume_renewal"}) || got.BankDetails != nil {
		t.Errorf("with renewal off: %+v", got)
	}
	p = newPlayed()
	p.overview.Running, p.overview.Offers = false, nil
	p.overview.Account.Subscription = domain.Subscription{Plan: domain.Trial, Cycle: domain.Monthly, Drivers: 10, Texts: 500}
	got := read[api.Billing](t, p.ask("GET /billing", ""), 200)
	same(t, "on a trial", got.Plan, api.BillingPlan{Code: "trial", Label: "Free trial", Drivers: 10, Texts: 500})
	if got.Renews || len(got.Actions) != 0 || got.Actions == nil || got.Plans == nil {
		t.Errorf("on a trial: %+v", got)
	}
}

func TestStandingJSON(t *testing.T) {
	due := now.AddDate(0, 0, -1)
	late := domain.Standing{
		State: domain.PastDue, Debt: &domain.Debt{Number: "INV-1", DueAt: due}, ReadOnlyAt: &now, DaysLeft: 6,
	}
	want := api.Standing{
		State: "past_due", DaysLeft: 6, ReadOnlyAt: &inUTC, Action: new(late.Action()),
		Invoice: &api.StandingInvoice{Number: "INV-1", DueAt: due.UTC()},
	}
	same(t, "to one who can pay", StandingJSON(late, true), want)
	want.Action = nil
	same(t, "to one who can't", StandingJSON(late, false), want)
}

func TestChangePlan(t *testing.T) {
	p := newPlayed()
	p.chosen = app.Chosen{Invoice: &p.invoice.Invoice}
	got := read[api.BillingChange](t, p.ask("POST /billing/plan", `{"plan":"starter","cycle":"annual"}`), 200)
	same(t, "one to pay", got, api.BillingChange{Invoice: new(p.summary())})
	if !slices.Equal(p.said, []string{"starter", "annual"}) {
		t.Errorf("chose %v", p.said)
	}
	p.chosen = app.Chosen{Message: "Your plan changes."}
	got = read[api.BillingChange](t, p.ask("POST /billing/plan", `{"plan":"starter","cycle":"annual"}`), 200)
	same(t, "one with nothing to pay", got, api.BillingChange{Message: new("Your plan changes.")})
	for path, said := range map[string]string{"/billing/stop": "Stopped.", "/billing/resume": "Resumed."} {
		same(t, path, read[api.BillingChange](t, p.ask("POST "+path, ""), 200).Message, &said)
	}
}

func TestGetInvoice(t *testing.T) {
	p := newPlayed()
	p.providers = app.Providers{till{}, cbeBirr(t, true)}
	want := api.Invoice{
		Id: p.invoice.ID, Number: "INV-2026-00007", Kind: label("renewal", "Renewal"), Status: label("open", "Open"),
		IssuedAt: inUTC, DueAt: inUTC.AddDate(0, 0, 7), Plan: label("business", "Business"), Cycle: label("monthly", "Monthly"),
		BilledTo: api.BilledTo{Name: "Abay Freight", Tin: new("0012345678"), City: new("Addis Ababa")},
		Lines:    []api.InvoiceLine{{Description: "A month", Quantity: 1, UnitSantim: 900_000, AmountSantim: 900_000}},
		Texts:    &api.InvoiceTexts{Month: "2026-11", Sent: 3120, Included: 3000, Charged: 120}, SubtotalSantim: 900_000,
		VatPercent: 15, VatSantim: 135_000, TotalSantim: 1_035_000, SupportEmail: "help@kiflet.example",
		Payments: []api.InvoicePayment{{
			Id: p.payment.ID, Provider: label("telebirr", "telebirr"), Status: label("pending", "Pending"), AmountSantim: 1_035_000,
			At: inUTC, Reference: "PAY-ABC", PayerPhone: new("0911••••44"),
		}},
		Pay: &api.InvoiceWays{
			Checkouts: []api.CodeLabel{label("telebirr", "telebirr")}, Simulated: true,
			ByPhone: []api.PayByPhone{{
				Provider: label("cbebirr", "CBE Birr"), MerchantId: "123456", Reference: "202600007",
				SimulatorUrl: new("/dev/cbebirr?merchant=123456&ref=202600007"),
			}},
		},
	}
	path := "/invoices/" + p.invoice.ID.String()
	got := read[api.Invoice](t, p.ask("GET "+path, ""), 200)
	same(t, "an open invoice", got, want)
	if p.about != p.invoice.ID {
		t.Errorf("asked for %s", p.about)
	}

	p.payer.EmailVerified = false
	if got = read[api.Invoice](t, p.ask("GET "+path, ""), 200); !got.Pay.ConfirmEmail {
		t.Error("an address that isn't confirmed isn't said")
	}
	p.invoice.Status, p.invoice.PaidAt = domain.InvoicePaid, &now
	if got = read[api.Invoice](t, p.ask("GET "+path, ""), 200); got.Pay != nil || !got.PaidAt.Equal(now) {
		t.Errorf("a paid invoice: %+v", got)
	}
}

// Where the payer's phone is played depends on what this server is connected to.
func TestSimulatorOf(t *testing.T) {
	real := cbeBirr(t, false)
	h := New(Deps{Sandbox: "https://sandbox.example"})
	for _, c := range []struct{ name, got, want string }{
		{"the sandbox", h.simulatorOf(real, "2026", "0911223344"), "https://sandbox.example/phones/0911223344?merchant=123456&ref=2026"},
		{"for no one we know", h.simulatorOf(real, "2026", ""), "https://sandbox.example/phones/0911000000?merchant=123456&ref=2026"},
		{"the real one", New(Deps{}).simulatorOf(real, "2026", "0911223344"), ""},
	} {
		if c.got != c.want {
			t.Errorf("%s: %s, want %s", c.name, c.got, c.want)
		}
	}
	if !h.simulated() || New(Deps{Providers: app.Providers{real}}).simulated() {
		t.Error("only a sandbox, or a stand-in, moves no money")
	}
}

func TestPayInvoice(t *testing.T) {
	p := newPlayed()
	got := read[api.PaymentStarted](t, p.ask("POST /invoices/"+p.invoice.ID.String()+"/pay", `{"provider":"telebirr"}`), 201)
	same(t, "started", got, api.PaymentStarted{PaymentId: p.payment.ID, CheckoutUrl: "https://telebirr.example/pay"})
	if want := (app.Payer{Actor: almaz, Company: "Abay Freight", EmailConfirmed: true}); p.paid != want || p.said[0] != "telebirr" {
		t.Errorf("paid by %+v with %v", p.paid, p.said)
	}
	one := read[api.PaymentDetail](t, p.ask("GET /payments/"+p.payment.ID.String(), ""), 200)
	if one.Id != p.payment.ID || one.Invoice.Number != "INV-2026-00007" || one.Status.Code != "pending" || !one.At.Equal(now) || one.Simulated {
		t.Errorf("the payment: %+v", one)
	}
}

func TestPlatformBilling(t *testing.T) {
	p := newPlayed()
	gone := p.payment
	gone.Company, gone.CompletedAt, gone.RefundDue = nil, new(now.Add(time.Hour)), true
	p.money = app.Money{
		Recurring: 1, Paying: 2, Collected: 3, Owed: 4, Overdue: 5, Unpaid: []domain.Invoice{p.invoice.Invoice},
		Payments: []domain.Payment{p.payment}, Refunds: []domain.Payment{gone},
	}
	got := read[api.PlatformBilling](t, p.ask("GET /platform/billing", ""), 200)
	if got.RecurringSantim != 1 || got.Paying != 2 || got.CollectedSantim != 3 || got.UnpaidSantim != 4 || got.Overdue != 5 {
		t.Errorf("%+v", got)
	}
	same(t, "the unpaid", got.Unpaid, []api.PlatformInvoiceRow{{
		Company: api.CompanyRef{Id: &company, Name: "Abay Freight"}, Plan: label("business", "Business"), Invoice: p.summary(),
	}})
	if one := got.Payments[0]; !one.At.Equal(now) || *one.PayerPhone != "0911223344" || *one.Company.Id != company {
		t.Errorf("a payment that waits: %+v", one)
	}
	if one := got.Refunds[0]; !one.At.Equal(now.Add(time.Hour)) || one.Company.Id != nil || !one.RefundDue {
		t.Errorf("one to send back: %+v", one)
	}
}

func TestPlatformInvoice(t *testing.T) {
	p := newPlayed()
	id := p.invoice.ID.String()
	for request, said := range map[string][]string{
		"GET /platform/invoices/" + id:              nil,
		"POST /platform/invoices/" + id + "/paid":   {"FT1", "By the branch"},
		"POST /platform/invoices/" + id + "/cancel": {"A mistake"},
	} {
		p.did = nil
		got := read[api.PlatformInvoice](t, p.ask(request, `{"reference":"FT1","note":"By the branch","reason":"A mistake"}`), 200)
		if got.Invoice.Id != p.invoice.ID || got.Company.Name != "Abay Freight" || !slices.Equal(got.Actions, []string{"mark_paid", "cancel"}) ||
			got.Invoice.Pay != nil {
			t.Errorf("%s: %+v", request, got)
		}
		if p.about != p.invoice.ID || (said != nil && len(p.did) != 2) {
			t.Errorf("%s did %v to %s, told %v", request, p.did, p.about, said)
		}
	}
	p.invoice.Status = domain.InvoicePaid
	if got := read[api.PlatformInvoice](t, p.ask("GET /platform/invoices/"+id, ""), 200); got.Actions == nil || len(got.Actions) != 0 {
		t.Errorf("a paid one's actions: %v", got.Actions)
	}
	ok := read[api.OKJSONResponse](t, p.ask("POST /platform/payments/"+p.payment.ID.String()+"/refunded", `{"reference":"FT9"}`), 200)
	if !ok.Ok || p.about != p.payment.ID || !slices.Equal(p.said, []string{"FT9"}) {
		t.Errorf("refunded %s with %v", p.about, p.said)
	}
}

// What a use case refuses is refused, and what fails says nothing of why.
func TestFailures(t *testing.T) {
	id := uuid.New().String()
	const body = `{"plan":"starter","cycle":"annual","provider":"telebirr","reference":"FT1"}`
	for _, c := range []struct{ request, at string }{
		{"GET /billing", "overview"},
		{"GET /billing", "usage"},
		{"POST /billing/plan", "choose"},
		{"POST /billing/stop", "stop"},
		{"POST /billing/resume", "resume"},
		{"GET /invoices/" + id, "invoice"},
		{"POST /invoices/" + id + "/pay", "pay"},
		{"GET /payments/" + id, "payment"},
		{"GET /platform/billing", "money"},
		{"GET /platform/invoices/" + id, "any invoice"},
		{"POST /platform/invoices/" + id + "/paid", "mark paid"},
		{"POST /platform/invoices/" + id + "/paid", "any invoice"},
		{"POST /platform/invoices/" + id + "/cancel", "cancel"},
		{"POST /platform/invoices/" + id + "/cancel", "any invoice"},
		{"POST /platform/payments/" + id + "/refunded", "mark refunded"},
	} {
		p := newPlayed()
		p.fails[c.at] = errDown
		if w := p.ask(c.request, body); w.Code != 500 || strings.Contains(w.Body.String(), "connection") {
			t.Errorf("%s without the %s: %d, %s", c.request, c.at, w.Code, w.Body)
		}
		p.fails[c.at] = identity.ErrNotAllowed
		if w := p.ask(c.request, body); w.Code != 403 {
			t.Errorf("%s not allowed the %s: %d, %s", c.request, c.at, w.Code, w.Body)
		}
	}
}
