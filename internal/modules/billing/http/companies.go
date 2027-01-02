package http

import (
	"context"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
)

// ListCompanies are the companies that a search finds, a page of them at a time.
func (h *Handler) ListCompanies(
	ctx context.Context, r api.ListCompaniesRequestObject,
) (api.ListCompaniesResponseObject, error) {
	list, err := h.Accounts.Companies(ctx, identity.ActorFrom(ctx), database.OrZero(r.Params.Q))
	if err != nil {
		return nil, err
	}
	page, length := apihttp.Page(r.Params.Page, r.Params.PerPage)
	shown := apihttp.OnPage(list.Found, page, length)
	out := api.ListCompanies200JSONResponse{
		Page: page, PerPage: length, Total: len(list.Found), Companies: make([]api.CompanyRow, len(shown)),
		Figures: api.PlatformFigures{
			Companies: list.Companies, Drivers: list.Drivers, Shipments30Days: list.Booked,
		},
	}
	for i, c := range shown {
		out.Companies[i] = h.companyRow(c)
	}
	return out, nil
}

func (h *Handler) companyRow(c domain.Company) api.CompanyRow {
	out := api.CompanyRow{
		Id: c.ID, Name: c.Name, City: c.City, Phone: c.Phone, Since: c.CreatedAt.UTC(), Active: c.Active,
		Plan: planNamed(c.Plan), Standing: StandingJSON(c.Standing(h.Now()), false),
		PeriodEnd: apihttp.UTC(c.PeriodEnd),
		Drivers:   api.Allowance{Used: c.Work.Drivers, Allowed: int(c.Drivers)}, Staff: c.Work.Staff,
		Shipments30Days: c.Work.Booked, LastShipmentAt: apihttp.UTC(c.Work.LastBooked),
		Actions: c.Actions(),
	}
	if !c.OnTrial() {
		out.Cycle = new(apihttp.Code(text.KindCycle, c.Cycle))
	}
	if c.NextPlan != nil {
		out.NextPlan = new(planNamed(*c.NextPlan))
	}
	if o := c.Offer; o != nil {
		out.Offer = &api.CompanyOffer{
			MonthlySantim: int(o.Monthly), Drivers: int(database.OrZero(o.Drivers)),
			Texts: int(database.OrZero(o.Texts)),
		}
	}
	return out
}

// GetCompany is a company as the operator manages it.
func (h *Handler) GetCompany(
	ctx context.Context, r api.GetCompanyRequestObject,
) (api.GetCompanyResponseObject, error) {
	out, err := h.company(ctx, r.Id)
	if err != nil {
		return nil, err
	}
	return api.GetCompany200JSONResponse(out), nil
}

// company is what the page of one of the companies shows.
func (h *Handler) company(ctx context.Context, id uuid.UUID) (api.PlatformCompany, error) {
	by := identity.ActorFrom(ctx)
	c, err := h.Accounts.Company(ctx, by, id)
	if err != nil {
		return api.PlatformCompany{}, err
	}
	invoices, err := h.Accounts.InvoicesOf(ctx, by, id)
	if err != nil {
		return api.PlatformCompany{}, err
	}
	tickets, err := h.Tickets.Of(ctx, id)
	if err != nil {
		return api.PlatformCompany{}, err
	}
	used, err := h.Usage.Of(ctx, id)
	if err != nil {
		return api.PlatformCompany{}, err
	}
	row := h.companyRow(c)
	return api.PlatformCompany{
		Id: row.Id, Name: row.Name, City: row.City, Phone: row.Phone, Since: row.Since, Active: row.Active,
		Plan: row.Plan, Cycle: row.Cycle, Standing: row.Standing, PeriodEnd: row.PeriodEnd, NextPlan: row.NextPlan,
		Offer: row.Offer, Drivers: row.Drivers, Staff: row.Staff,
		Shipments30Days: row.Shipments30Days, LastShipmentAt: row.LastShipmentAt,
		Email: c.Email, Tin: c.TIN, Texts: api.Allowance{Used: int(used.Texts), Allowed: int(used.TextsAllowed)},
		Invoices: summariesJSON(invoices, h.Now()), Tickets: tickets, Actions: row.Actions,
	}, nil
}

// changed is a company after a change to it, unless the change went wrong.
func (h *Handler) changed(ctx context.Context, id uuid.UUID, err error) (api.PlatformCompany, error) {
	if err != nil {
		return api.PlatformCompany{}, err
	}
	return h.company(ctx, id)
}

// ExtendTrial gives a company on its free trial more days.
func (h *Handler) ExtendTrial(
	ctx context.Context, r api.ExtendTrialRequestObject,
) (api.ExtendTrialResponseObject, error) {
	out, err := h.changed(ctx, r.Id, h.Accounts.ExtendTrial(ctx, identity.ActorFrom(ctx), r.Id, r.Body.Days))
	if err != nil {
		return nil, err
	}
	return api.ExtendTrial200JSONResponse(out), nil
}

// SetEnterpriseOffer sets the Enterprise price and limits for a company.
func (h *Handler) SetEnterpriseOffer(
	ctx context.Context, r api.SetEnterpriseOfferRequestObject,
) (api.SetEnterpriseOfferResponseObject, error) {
	terms, err := domain.NewOffer(int64(r.Body.MonthlySantim), r.Body.Drivers, r.Body.Texts)
	if err != nil {
		return nil, err
	}
	out, err := h.changed(ctx, r.Id, h.Accounts.SetOffer(ctx, identity.ActorFrom(ctx), r.Id, terms))
	if err != nil {
		return nil, err
	}
	return api.SetEnterpriseOffer200JSONResponse(out), nil
}

// WithdrawEnterpriseOffer takes them back.
func (h *Handler) WithdrawEnterpriseOffer(
	ctx context.Context, r api.WithdrawEnterpriseOfferRequestObject,
) (api.WithdrawEnterpriseOfferResponseObject, error) {
	out, err := h.changed(ctx, r.Id, h.Accounts.WithdrawOffer(ctx, identity.ActorFrom(ctx), r.Id))
	if err != nil {
		return nil, err
	}
	return api.WithdrawEnterpriseOffer200JSONResponse(out), nil
}

// SuspendCompany signs everyone in a company out, and keeps them out.
func (h *Handler) SuspendCompany(
	ctx context.Context, r api.SuspendCompanyRequestObject,
) (api.SuspendCompanyResponseObject, error) {
	out, err := h.changed(ctx, r.Id, h.Companies.SetActive(ctx, identity.ActorFrom(ctx), r.Id, false))
	if err != nil {
		return nil, err
	}
	return api.SuspendCompany200JSONResponse(out), nil
}

// RestoreCompany lets them in again.
func (h *Handler) RestoreCompany(
	ctx context.Context, r api.RestoreCompanyRequestObject,
) (api.RestoreCompanyResponseObject, error) {
	out, err := h.changed(ctx, r.Id, h.Companies.SetActive(ctx, identity.ActorFrom(ctx), r.Id, true))
	if err != nil {
		return nil, err
	}
	return api.RestoreCompany200JSONResponse(out), nil
}
