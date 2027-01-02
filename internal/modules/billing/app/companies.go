package app

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/billing/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/database"
)

// Companies are the companies that a search finds, the newest first. The platform's own
// account isn't one.
func (o *Operator) Companies(ctx context.Context, by identity.Actor, search string) (domain.CompanyList, error) {
	if !by.IsPlatformAdmin() {
		return domain.CompanyList{}, identity.ErrNotAllowed
	}
	all, err := o.companies(ctx, nil)
	if err != nil {
		return domain.CompanyList{}, err
	}
	all = slices.DeleteFunc(all, func(c domain.Company) bool { return c.ID == by.TenantID })
	return domain.ListCompanies(all, search), nil
}

// Company is one of them.
func (o *Operator) Company(ctx context.Context, by identity.Actor, id uuid.UUID) (domain.Company, error) {
	if !by.IsPlatformAdmin() {
		return domain.Company{}, identity.ErrNotAllowed
	}
	found, err := o.companies(ctx, &id)
	if err != nil {
		return domain.Company{}, err
	}
	if len(found) == 0 || id == by.TenantID {
		return domain.Company{}, errNoCompany
	}
	return found[0], nil
}

// companies are every company, or the one with this ID.
func (o *Operator) companies(ctx context.Context, id *uuid.UUID) ([]domain.Company, error) {
	rows, err := store.New(o.books.DB).ListCompanies(ctx, id)
	if err != nil {
		return nil, wrap(err, "list the companies")
	}
	out := make([]domain.Company, len(rows))
	for i, r := range rows {
		out[i] = domain.Company{
			Account: accountOf(r.Tenant), Phone: r.Tenant.ContactPhone,
			Work: domain.Work{
				Drivers: int(r.Drivers), Staff: int(r.Staff),
				Booked: int(r.Booked), LastBooked: database.OrNull(r.LastBooked),
			},
		}
		if r.DebtNumber != "" {
			out[i].Debt = &domain.Debt{Number: r.DebtNumber, DueAt: r.DebtDueAt}
		}
	}
	return out, nil
}
