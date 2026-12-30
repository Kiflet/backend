package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/billing/store"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

func (p *played) accounts() *Accounts { return NewAccounts(p, func() time.Time { return now }) }

func TestRequireWritable(t *testing.T) {
	over := trying()
	over.TrialEndsAt = new(now.Add(-time.Hour))
	longOwed := store.GetOldestDebtRow{Number: "INV-1", DueAt: now.AddDate(0, 0, -domain.GraceDays)}
	for _, c := range []struct {
		name  string
		in    store.Tenant
		debt  []any
		wants string // in what is said, when it is refused
	}{
		{name: "one that pays", in: paying()},
		{name: "one on its trial", in: trying()},
		{name: "a trial's debts, which it can't have", in: trying(), debt: []any{longOwed}},
		{name: "a trial that is over", in: over, wants: "trial"},
		{name: "one that hasn't paid", in: paying(), debt: []any{longOwed}, wants: "INV-1"},
	} {
		p := newPlayed(c.in)
		p.finds["GetOldestDebt"] = c.debt
		err := p.accounts().RequireWritable(t.Context(), p, company)
		e, ok := apperror.As(err)
		if ok != (c.wants != "") || (ok && !strings.Contains(e.Message, c.wants)) || (!ok && err != nil) {
			t.Errorf("%s: %v, want it to say %q", c.name, err, c.wants)
		}
	}
	p := newPlayed(paying())
	delete(p.finds, "GetAccount")
	if err := p.accounts().RequireWritable(t.Context(), p, company); !errors.Is(err, tenancy.ErrNoCompany) {
		t.Errorf("a company that there isn't: %v", err)
	}
}

func TestDriverPlaces(t *testing.T) {
	p := newPlayed(paying())
	p.drivers = 12
	got, err := p.accounts().DriverPlaces(t.Context(), p, company)
	if want := (fleet.Places{Used: 12, Allowed: 50, Plan: "Business"}); err != nil || got != want {
		t.Errorf("%+v, %v, want %+v", got, err, want)
	}
	eachFailing(t, func() *played { return newPlayed(paying()) }, func(p *played) error {
		_, err := p.accounts().DriverPlaces(t.Context(), p, company)
		return err
	}, "GetAccount", "drivers")
}

func TestRequirePlace(t *testing.T) {
	add := func(p *played) error {
		return p.InTx(t.Context(), func(ctx context.Context, tx *database.Tx) error {
			return p.accounts().RequirePlace(ctx, tx, company)
		})
	}
	p := newPlayed(paying())
	p.drivers = 49
	if err := add(p); err != nil || !p.did("HoldAccount") {
		t.Errorf("the last place: %v, and the company held: %v", err, p.did("HoldAccount"))
	}
	p.drivers = 50
	refused(t, "one too many", add(p),
		"Your Business plan allows 50 active drivers. Deactivate one, or move to a bigger plan on the Billing page.")
	over := trying()
	over.TrialEndsAt = &now
	if err := add(newPlayed(over)); err == nil {
		t.Error("a company that is read-only gets another driver")
	}
	eachFailing(t, func() *played { return newPlayed(paying()) }, add, "HoldAccount", "GetOldestDebt", "drivers")
}

func TestTextAllowance(t *testing.T) {
	p := newPlayed(paying())
	got, err := p.accounts().TextAllowance(t.Context(), p, company)
	if err != nil || got != (notify.Allowance{PerHour: 1000}) {
		t.Errorf("%+v, %v", got, err)
	}
	p.fails["GetAccount"] = errDown
	if _, err = p.accounts().TextAllowance(t.Context(), p, company); !errors.Is(err, errDown) {
		t.Errorf("without the database: %v", err)
	}
}

func TestUsage(t *testing.T) {
	use := func(p *played) (Used, error) {
		return NewUsage(UsageDeps{
			DB: p, People: p, Vehicles: p, Loads: p, Texts: p, Today: func() time.Time { return now },
		}).Of(t.Context(), company)
	}
	a := paying()
	a.SubscribedAt = new(now.AddDate(0, 0, -2))
	p := newPlayed(a)
	p.drivers = 9
	got, err := use(p)
	want := Used{
		Drivers: 9, Vehicles: 4, Staff: 3, Booked: 5, Delivered: 6, Texts: 7, DriversAllowed: 50, TextsAllowed: 3000,
	}
	if err != nil || got != want {
		t.Errorf("%+v, %v, want %+v", got, err, want)
	}
	month := domain.MonthStart(now)
	if !p.since[0].Equal(month) || !p.since[1].Equal(month) || !p.since[2].Equal(*a.SubscribedAt) {
		t.Errorf("counted since %v; want the month's loads, and the texts since the plan started", p.since)
	}
	eachFailing(t, func() *played { return newPlayed(paying()) }, func(p *played) error { _, err := use(p); return err },
		"GetAccount", "drivers", "vehicles", "staff", "booked", "delivered", "texts")
}
