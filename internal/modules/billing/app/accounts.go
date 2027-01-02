package app

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/database"
)

// Accounts say what each company may do on its plan, to the modules that do it.
type Accounts struct {
	people drivers
	now    func() time.Time
}

// NewAccounts makes Accounts.
func NewAccounts(people drivers, now func() time.Time) *Accounts {
	return &Accounts{people: people, now: now}
}

// RequireWritable refuses a company that is read-only, because its trial or its plan has
// ended or it hasn't paid.
func (a *Accounts) RequireWritable(ctx context.Context, conn database.Conn, company uuid.UUID) error {
	account, err := read(ctx, conn, company)
	if err != nil {
		return err
	}
	return a.requireWritable(ctx, conn, account)
}

func (a *Accounts) requireWritable(ctx context.Context, conn database.Conn, account domain.Account) error {
	var debt *domain.Debt
	if !account.OnTrial() { // which owes nothing
		var err error
		if debt, err = oldestDebt(ctx, conn, account.ID); err != nil {
			return err
		}
	}
	return domain.StandingOf(account.Paying(debt), a.now()).Refusal()
}

// DriverPlaces are how many active drivers a company has, and how many its plan allows.
func (a *Accounts) DriverPlaces(ctx context.Context, conn database.Conn, company uuid.UUID) (fleet.Places, error) {
	account, err := read(ctx, conn, company)
	if err != nil {
		return fleet.Places{}, err
	}
	used, err := a.people.CountDrivers(ctx, conn, company)
	return fleet.Places{Used: used, Allowed: account.Drivers, Plan: domain.PlanName(account.Plan)}, err
}

// RequirePlace refuses another active driver to a company that is read-only, or whose plan
// has no place left. The company is held until tx ends, so that two drivers added at once
// can't both take the last place.
func (a *Accounts) RequirePlace(ctx context.Context, tx *database.Tx, company uuid.UUID) error {
	account, err := hold(ctx, tx, company)
	if err != nil {
		return err
	}
	if err := a.requireWritable(ctx, tx, account); err != nil {
		return err
	}
	used, err := a.people.CountDrivers(ctx, tx, company)
	if err != nil {
		return err
	}
	if used >= int64(account.Drivers) {
		return account.NoPlace()
	}
	return nil
}

// TextAllowance is how many texts a company may send.
func (*Accounts) TextAllowance(ctx context.Context, conn database.Conn, company uuid.UUID) (notify.Allowance, error) {
	account, err := read(ctx, conn, company)
	if err != nil {
		return notify.Allowance{}, err
	}
	return account.TextAllowance(), nil
}
