package domain

import (
	"slices"
	"testing"
	"time"
)

func TestCompanyActions(t *testing.T) {
	offered := &Offer{Monthly: 900_000}
	for name, tt := range map[string]struct {
		company Account
		want    []string
	}{
		"on trial":                   {Account{Active: true, Subscription: Subscription{Plan: Trial}}, []string{"extend_trial", "offer", "suspend", "delete"}},
		"suspended":                  {Account{Subscription: Subscription{Plan: "starter"}}, []string{"offer", "restore", "delete"}},
		"offered Enterprise":         {Account{Active: true, Offer: offered, Subscription: Subscription{Plan: "starter"}}, []string{"offer", "withdraw_offer", "suspend", "delete"}},
		"on Enterprise, which stays": {Account{Active: true, Offer: offered, Subscription: Subscription{Plan: Enterprise}}, []string{"offer", "suspend", "delete"}},
	} {
		if got := (Company{Account: tt.company}).Actions(); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
	}
}

func TestCompanyStanding(t *testing.T) {
	now := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	c := Company{Account: Account{Subscription: Subscription{Plan: "starter", PeriodEnd: new(now.AddDate(0, 0, -1))}}}
	if s := c.Standing(now); s.State != Active || s.Ends != nil {
		t.Errorf("one that renews: %+v", s)
	}
	c.Debt = &Debt{Number: "KF-2026-0001", DueAt: now.AddDate(0, 0, 1)}
	if s := c.Standing(now); s.State != Due || s.Debt.Number != "KF-2026-0001" {
		t.Errorf("one that owes: %+v", s)
	}
	c.StoppedAt = &now
	if s := c.Standing(now); s.State != Ended {
		t.Errorf("one whose subscription is over: %+v", s)
	}
}

func TestListCompanies(t *testing.T) {
	all := []Company{
		{Account: Account{Name: "Abay Freight", City: "Addis Ababa", TIN: new("0012345678")}, Work: Work{Drivers: 3, Booked: 10}},
		{Account: Account{Name: "Blue Nile", City: "Bahir Dar", Email: new("Office@nile.example")}, Phone: new("0911223344"), Work: Work{Drivers: 2, Booked: 1}},
	}
	for search, want := range map[string][]string{
		"": {"Abay Freight", "Blue Nile"}, " ABAY ": {"Abay Freight"}, "bahir": {"Blue Nile"}, "0911": {"Blue Nile"},
		"office@NILE": {"Blue Nile"}, "00123": {"Abay Freight"}, "nobody": nil,
	} {
		got := ListCompanies(all, search)
		var names []string
		for _, c := range got.Found {
			names = append(names, c.Name)
		}
		if !slices.Equal(names, want) || got.Companies != 2 || got.Drivers != 5 || got.Booked != 11 {
			t.Errorf("%q finds %q, want %q; of all: %+v", search, names, want, got)
		}
	}
}
