package http

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
)

// playedAccounts plays what the operator does about a company.
type playedAccounts struct{ *played }

// company is the company as the operator sees it, on the Business plan.
func (p *played) company() domain.Company {
	return domain.Company{
		Account: p.overview.Account, Phone: new("0911223344"),
		Work: domain.Work{Drivers: 5, Staff: 3, Booked: 20, LastBooked: new(now.Add(-time.Hour))},
	}
}

func (p playedAccounts) Companies(_ context.Context, by identity.Actor, search string) (domain.CompanyList, error) {
	on := domain.Company{Account: domain.Account{Name: "Blue Nile", CreatedAt: now, Subscription: domain.Subscription{Plan: domain.Trial}}}
	list := domain.ListCompanies([]domain.Company{p.company(), on}, "")
	return list, p.asked(by.TenantID, "companies", uuid.Nil, search)
}

func (p playedAccounts) Company(_ context.Context, by identity.Actor, id uuid.UUID) (domain.Company, error) {
	return p.company(), p.asked(by.TenantID, "company", id)
}

func (p playedAccounts) InvoicesOf(_ context.Context, by identity.Actor, id uuid.UUID) ([]domain.Invoice, error) {
	return []domain.Invoice{p.invoice.Invoice}, p.asked(by.TenantID, "invoices", id)
}

func (p playedAccounts) ExtendTrial(_ context.Context, by identity.Actor, id uuid.UUID, days int) error {
	return p.asked(by.TenantID, "extend", id, strconv.Itoa(days))
}

func (p playedAccounts) SetOffer(_ context.Context, by identity.Actor, id uuid.UUID, o domain.Offer) error {
	return p.asked(by.TenantID, "offer", id, strconv.Itoa(int(o.Monthly)), strconv.Itoa(int(*o.Drivers)), strconv.Itoa(int(*o.Texts)))
}

func (p playedAccounts) WithdrawOffer(_ context.Context, by identity.Actor, id uuid.UUID) error {
	return p.asked(by.TenantID, "withdraw", id)
}

func (p playedAccounts) SetActive(_ context.Context, by identity.Actor, id uuid.UUID, active bool) error {
	return p.asked(by.TenantID, "set active", id, strconv.FormatBool(active))
}

// playedTickets plays a company's questions.
type playedTickets struct{ *played }

func (p playedTickets) Of(_ context.Context, id uuid.UUID) ([]api.TicketSummary, error) {
	return []api.TicketSummary{{Subject: "How do I add a driver?"}}, p.asked(id, "tickets", id)
}

func TestListCompanies(t *testing.T) {
	p := newPlayed()
	got := read[api.PlatformCompanies](t, p.ask("GET /platform/companies?q=abay&page=1&per_page=1", ""), 200)
	same(t, "the companies", got, api.PlatformCompanies{
		Page: 1, PerPage: 1, Total: 2, Figures: api.PlatformFigures{Companies: 2, Drivers: 5, Shipments30Days: 20},
		Companies: []api.CompanyRow{{
			Id: company, Name: "Abay Freight", City: "Addis Ababa", Phone: new("0911223344"), Active: true,
			Plan: label("business", "Business"), Cycle: new(label("monthly", "Monthly")), Standing: api.Standing{State: "active"},
			PeriodEnd: new(inUTC.AddDate(0, 0, 20)), Drivers: api.Allowance{Used: 5, Allowed: 50}, Staff: 3,
			Shipments30Days: 20, LastShipmentAt: new(inUTC.Add(-time.Hour)),
			Actions: []string{"offer", "suspend", "delete"},
		}},
	})
	same(t, "searched for", p.said, []string{"abay"})
	got = read[api.PlatformCompanies](t, p.ask("GET /platform/companies?page=2&per_page=1", ""), 200)
	if len(got.Companies) != 1 || got.Companies[0].Cycle != nil || got.Companies[0].LastShipmentAt != nil || !got.Companies[0].Since.Equal(now) {
		t.Errorf("one on its trial: %+v", got.Companies)
	}
	if got := read[api.PlatformCompanies](t, p.ask("GET /platform/companies?page=9", ""), 200); got.Companies == nil || len(got.Companies) != 0 {
		t.Errorf("past the last page: %+v", got.Companies)
	}
}

func TestGetCompany(t *testing.T) {
	p := newPlayed()
	a := &p.overview.Account
	a.NextPlan, a.Offer = new(domain.Starter), &domain.Offer{Monthly: 2_000_000, Texts: new(int32(9000))}
	got := read[api.PlatformCompany](t, p.ask("GET /platform/companies/"+company.String(), ""), 200)
	same(t, "the company", got, api.PlatformCompany{
		Id: company, Name: "Abay Freight", City: "Addis Ababa", Phone: new("0911223344"), Active: true,
		Email: new("office@abay.et"), Tin: new("0012345678"),
		Plan: label("business", "Business"), Cycle: new(label("monthly", "Monthly")), Standing: api.Standing{State: "active"},
		PeriodEnd: new(inUTC.AddDate(0, 0, 20)), NextPlan: new(label("starter", "Starter")),
		Offer:   &api.CompanyOffer{MonthlySantim: 2_000_000, Texts: 9000},
		Drivers: api.Allowance{Used: 5, Allowed: 50}, Staff: 3, Texts: api.Allowance{Used: 700, Allowed: 3000},
		Shipments30Days: 20, LastShipmentAt: new(inUTC.Add(-time.Hour)),
		Invoices: []api.InvoiceSummary{p.summary()}, Tickets: []api.TicketSummary{{Subject: "How do I add a driver?"}},
		Actions: []string{"offer", "withdraw_offer", "suspend", "delete"},
	})
	for _, what := range []string{"company", "invoices", "tickets", "usage"} {
		p := newPlayed()
		p.fails[what] = errDown
		if w := p.ask("GET /platform/companies/"+company.String(), ""); w.Code != http.StatusInternalServerError {
			t.Errorf("without its %s: %d", what, w.Code)
		}
	}
}

func TestChangeCompany(t *testing.T) {
	path := "/platform/companies/" + company.String()
	for _, tt := range []struct {
		request, body, did string
		said               []string
	}{
		{"POST " + path + "/trial", `{"days": 14}`, "extend", []string{"14"}},
		{"PUT " + path + "/offer", `{"monthly_santim": 2000000, "drivers": 300, "texts": 9000}`, "offer", []string{"2000000", "300", "9000"}},
		{"DELETE " + path + "/offer", "", "withdraw", nil},
		{"POST " + path + "/suspend", "", "set active", []string{"false"}},
		{"POST " + path + "/restore", "", "set active", []string{"true"}},
	} {
		p := newPlayed()
		p.fails["company"] = errDown // which is read once it is changed
		if w := p.ask(tt.request, tt.body); w.Code != http.StatusInternalServerError || !slices.Equal(p.did, []string{tt.did, "company"}) || p.about != company {
			t.Errorf("%s: %d, did %q to %s", tt.request, w.Code, p.did, p.about)
		}
		p = newPlayed()
		if got := read[api.PlatformCompany](t, p.ask(tt.request, tt.body), 200); got.Id != company || p.did[0] != tt.did {
			t.Errorf("%s: %+v, did %q", tt.request, got, p.did)
		}
		p = newPlayed()
		p.fails[tt.did] = errDown
		if w := p.ask(tt.request, tt.body); w.Code != http.StatusInternalServerError || !slices.Equal(p.did, []string{tt.did}) || !slices.Equal(p.said, tt.said) {
			t.Errorf("%s when it fails: %d, did %q with %q", tt.request, w.Code, p.did, p.said)
		}
	}
	p := newPlayed()
	if w := p.ask("PUT "+path+"/offer", `{"monthly_santim": 150, "drivers": 300, "texts": 9000}`); w.Code != http.StatusBadRequest || len(p.did) != 0 {
		t.Errorf("a price that isn't in birr: %d, did %q", w.Code, p.did)
	}
}
