package app

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/billing/store"
	"github.com/kiflet/backend/internal/platform/database/databasetest"
)

// known are the platform's own account and a company that owes.
func known() *played {
	p := newPlayed(paying())
	account := paying()
	account.ID, account.ContactPhone = company, new("0911223344")
	p.Finds["ListCompanies"] = []any{
		store.ListCompaniesRow{Tenant: store.Tenant{ID: kebede.TenantID, Name: "Kiflet"}},
		store.ListCompaniesRow{
			Tenant: account, Drivers: 3, Staff: 2, Booked: 40, LastBooked: now.Add(-time.Hour),
			DebtNumber: "INV-2026-00007", DebtDueAt: now,
		},
	}
	return p
}

func TestCompanies(t *testing.T) {
	p := known()
	got, err := p.operator().Companies(t.Context(), kebede, "")
	if err != nil || got.Companies != 1 || got.Drivers != 3 || got.Booked != 40 || len(got.Found) != 1 {
		t.Fatalf("the companies: %+v, %v", got, err)
	}
	c := got.Found[0]
	if c.ID != company || *c.Phone != "0911223344" || c.Work.Staff != 2 || !c.Work.LastBooked.Equal(now.Add(-time.Hour)) ||
		c.Debt == nil || c.Debt.Number != "INV-2026-00007" || !c.Debt.DueAt.Equal(now) {
		t.Errorf("a company: %+v", c)
	}
	if got, err := p.operator().Companies(t.Context(), kebede, "nobody"); err != nil || got.Companies != 1 || len(got.Found) != 0 {
		t.Errorf("one that there isn't: %+v, %v", got, err)
	}
	p.Fails["ListCompanies"] = errDown
	if _, err := p.operator().Companies(t.Context(), kebede, ""); !errors.Is(err, errDown) {
		t.Errorf("when they can't be read: %v", err)
	}
}

func TestCompany(t *testing.T) {
	p := known()
	p.Finds["ListCompanies"] = []any{store.ListCompaniesRow{Tenant: paying()}}
	got, err := p.operator().Company(t.Context(), kebede, company)
	if err != nil || got.Debt != nil || got.Work.LastBooked != nil {
		t.Errorf("a company that owes nothing and never booked: %+v, %v", got, err)
	}
	if of := databasetest.Last[*uuid.UUID](t, p.Postgres, "ListCompanies"); *of != company {
		t.Errorf("asked for %s", of)
	}
	_, err = p.operator().Company(t.Context(), kebede, kebede.TenantID)
	refused(t, "the platform's own", err, "Company not found.")
	p.Finds["ListCompanies"] = nil
	_, err = p.operator().Company(t.Context(), kebede, company)
	refused(t, "one that there isn't", err, "Company not found.")
	p.Fails["ListCompanies"] = errDown
	if _, err := p.operator().Company(t.Context(), kebede, company); !errors.Is(err, errDown) {
		t.Errorf("when it can't be read: %v", err)
	}
}
