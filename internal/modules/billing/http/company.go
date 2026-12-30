package http

import (
	"context"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/billing/app"
	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
)

// ListPlans is what the plans cost and include, for anyone.
func (h *Handler) ListPlans(context.Context, api.ListPlansRequestObject) (api.ListPlansResponseObject, error) {
	out := api.ListPlans200JSONResponse{
		TrialDays: domain.TrialDays, VatPercent: domain.VATPercent, ExtraTextSantim: domain.ExtraText,
		SupportEmail: h.SupportEmail, Plans: []api.PublicPlan{},
	}
	for _, p := range domain.Plans {
		if p.Code == domain.Trial {
			continue
		}
		plan := api.PublicPlan{
			Code: p.Code, Label: p.Name, SelfServe: p.SelfServe, Drivers: int(p.Drivers), Texts: int(p.Texts),
		}
		if p.Monthly > 0 { // Enterprise has no list price
			plan.MonthlySantim = santim(p.Monthly)
			plan.AnnualSantim = santim(domain.PeriodPrice(p.Monthly, domain.Annual))
		}
		out.Plans = append(out.Plans, plan)
	}
	return out, nil
}

// GetBilling is the billing page of a company.
func (h *Handler) GetBilling(ctx context.Context, _ api.GetBillingRequestObject) (api.GetBillingResponseObject, error) {
	by := identity.ActorFrom(ctx)
	o, err := h.Plans.Overview(ctx, by)
	if err != nil {
		return nil, err
	}
	used, err := h.Usage.Of(ctx, by.TenantID)
	if err != nil {
		return nil, err
	}
	a, now := o.Account, h.Now()
	out := api.GetBilling200JSONResponse{
		Standing: StandingJSON(o.Standing, true), Renews: o.Running && !o.Ending,
		Plan: planJSON(o), NextPeriod: nextPeriod(o),
		ThisMonth: api.BillingMonth{
			Booked: int(used.Booked), Delivered: int(used.Delivered),
			Vehicles: int(used.Vehicles), Staff: int(used.Staff),
		},
		Drivers: api.Allowance{Used: int(used.Drivers), Allowed: int(used.DriversAllowed)},
		Texts:   api.Allowance{Used: int(used.Texts), Allowed: int(used.TextsAllowed)},
		ToPay:   summariesJSON(o.ToPay(), now), Invoices: summariesJSON(o.Invoices, now),
		Plans:     make([]api.PlanOffer, len(o.Offers)),
		BilledTo:  api.BilledTo{Name: a.Name, Tin: a.TIN, City: &a.City, Email: a.Email},
		WaysToPay: []api.CodeLabel{}, BankDetails: orNull(h.BankDetails),
		VatPercent: domain.VATPercent, ExtraTextSantim: domain.ExtraText, Actions: []string{},
	}
	switch {
	case o.Ending:
		out.Actions = append(out.Actions, "resume_renewal")
	case o.Running:
		out.Actions = append(out.Actions, "stop_renewal")
	}
	for i, p := range o.Offers {
		out.Plans[i] = offerJSON(p)
	}
	for _, p := range h.Providers {
		out.WaysToPay = append(out.WaysToPay, h.providerJSON(p.Code()))
	}
	return out, nil
}

// planJSON is what a company pays for now. It has no price on a trial, or once the plan has
// ended.
func planJSON(o app.Overview) api.BillingPlan {
	a := o.Account
	out := api.BillingPlan{
		Code: a.Plan, Label: domain.PlanName(a.Plan), Drivers: int(a.Drivers), Texts: int(a.Texts),
		PeriodStart: apihttp.UTC(a.PeriodStart), PeriodEnd: apihttp.UTC(a.PeriodEnd),
	}
	if a.OnTrial() {
		return out
	}
	out.Cycle = new(apihttp.Code(text.KindCycle, a.Cycle))
	if current := o.Current(); current != nil && current.Terms != nil {
		out.PriceSantim = santim(domain.PeriodPrice(current.Terms.Monthly, a.Cycle))
	}
	return out
}

// nextPeriod is what changes when the period ends; nil for nothing.
func nextPeriod(o app.Overview) *api.BillingNext {
	a := o.Account
	if !o.Running || o.Ending || (a.NextPlan == nil && a.NextCycle == nil) {
		return nil
	}
	out := api.BillingNext{From: database.OrZero(a.PeriodEnd).UTC()}
	if a.NextPlan != nil {
		out.Plan = new(planNamed(*a.NextPlan))
	}
	if a.NextCycle != nil {
		out.Cycle = new(apihttp.Code(text.KindCycle, *a.NextCycle))
	}
	return &out
}

func offerJSON(p domain.PlanOffer) api.PlanOffer {
	out := api.PlanOffer{
		Code: p.Plan.Code, Label: p.Plan.Name, Drivers: int(p.Drivers()), Texts: int(p.Texts()),
		Current: p.Current, Next: p.Next, Change: orNull(p.Change), Blocked: orNull(p.Blocked),
	}
	if p.Terms != nil {
		out.MonthlySantim = santim(p.Terms.Monthly)
		out.AnnualSantim = santim(domain.PeriodPrice(p.Terms.Monthly, domain.Annual))
	}
	return out
}

// ChoosePlan changes the company's plan, or how often it is billed.
func (h *Handler) ChoosePlan(
	ctx context.Context, r api.ChoosePlanRequestObject,
) (api.ChoosePlanResponseObject, error) {
	chosen, err := h.Plans.Choose(ctx, identity.ActorFrom(ctx), domain.Choice{Plan: r.Body.Plan, Cycle: r.Body.Cycle})
	if err != nil {
		return nil, err
	}
	out := api.ChoosePlan200JSONResponse{Message: orNull(chosen.Message)}
	if chosen.Invoice != nil {
		out.Invoice = new(summaryJSON(*chosen.Invoice, h.Now()))
	}
	return out, nil
}

// StopRenewal turns the plan's renewal off.
func (h *Handler) StopRenewal(
	ctx context.Context, _ api.StopRenewalRequestObject,
) (api.StopRenewalResponseObject, error) {
	said, err := h.Plans.StopRenewal(ctx, identity.ActorFrom(ctx))
	if err != nil {
		return nil, err
	}
	return api.StopRenewal200JSONResponse{Message: &said}, nil
}

// ResumeRenewal turns it back on.
func (h *Handler) ResumeRenewal(
	ctx context.Context, _ api.ResumeRenewalRequestObject,
) (api.ResumeRenewalResponseObject, error) {
	said, err := h.Plans.ResumeRenewal(ctx, identity.ActorFrom(ctx))
	if err != nil {
		return nil, err
	}
	return api.ResumeRenewal200JSONResponse{Message: &said}, nil
}
