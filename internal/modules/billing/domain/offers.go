package domain

import (
	"fmt"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// Offer are the Enterprise price and limits for one company.
type Offer struct {
	Monthly int64
	// Drivers and Texts are the plan's own when they are nil.
	Drivers *int32
	Texts   *int32
}

// NewOffer are the terms that the operator typed: a price in santim, how many drivers can be
// active and how many texts a month are included.
func NewOffer(monthly int64, drivers, texts int) (Offer, error) {
	const (
		birr        = 100
		dearest     = 10_000_000 * birr
		mostDrivers = 10_000
		mostTexts   = 1_000_000
	)
	switch {
	case monthly <= 0 || monthly%birr != 0:
		return Offer{}, apperror.Invalid("monthly_santim", "Enter a monthly price in whole birr.")
	case monthly > dearest:
		return Offer{}, apperror.Invalid("monthly_santim", "Enter a monthly price in birr.")
	case drivers < 1 || drivers > mostDrivers:
		return Offer{}, apperror.Invalid("drivers", "Allow between 1 and 10,000 drivers.")
	case texts < 0 || texts > mostTexts:
		return Offer{}, apperror.Invalid("texts", "Include between 0 and 1,000,000 texts a month.")
	}
	return Offer{Monthly: monthly, Drivers: new(int32(drivers)), Texts: new(int32(texts))}, nil
}

// Offered is the company with new Enterprise terms, and its subscription as that becomes: one
// already on Enterprise has the new limits now, and the new price from its next period. nil
// when nothing changes until it chooses the plan.
func (a Account) Offered(o Offer) (Account, *Subscription) {
	a.Offer = &o
	if a.Plan != Enterprise {
		return a, nil
	}
	enterprise, _ := PlanOf(Enterprise)
	a.Subscription = a.on(a.paidTerms(enterprise))
	return a, &a.Subscription
}

// PlanOffer is a plan as the billing page offers it to a company.
type PlanOffer struct {
	Plan Plan
	// Terms are what it would cost the company; nil for Enterprise until the operator makes
	// it an offer.
	Terms *Terms
	// Current is the plan it is on, and Next the one it changes to at the end of the period.
	Current bool
	Next    bool
	// Change is what choosing it does; "" when it can't be chosen.
	Change Change
	// Blocked is why it can't be chosen now.
	Blocked string
}

// Drivers and Texts are what the plan allows the company.
func (o PlanOffer) Drivers() int32 {
	if o.Terms != nil {
		return o.Terms.Drivers
	}
	return o.Plan.Drivers
}

// Texts are how many a month it includes.
func (o PlanOffer) Texts() int32 {
	if o.Terms != nil {
		return o.Terms.Texts
	}
	return o.Plan.Texts
}

// Offers are the plans that the company can pay for.
func (s Situation) Offers() []PlanOffer {
	var out []PlanOffer
	for _, p := range Plans {
		if p.Code != Trial {
			out = append(out, s.offer(p))
		}
	}
	return out
}

func (s Situation) offer(p Plan) PlanOffer {
	a := s.Account
	running := a.Running(s.Now)
	o := PlanOffer{Plan: p, Current: running && a.Plan == p.Code, Next: a.NextPlan != nil && *a.NextPlan == p.Code}
	terms, err := a.Terms(p.Code)
	if err != nil { // Enterprise, without an offer
		return o
	}
	o.Terms = &terms
	if o.Current {
		return o
	}
	o.Change = Subscribe
	if running {
		o.Change = s.changeTo(terms)
	}
	switch {
	case running && a.StoppedAt != nil:
		o.Blocked = "Turn renewal back on first."
	case running && s.Debt != nil && !o.Next:
		o.Blocked = "Pay invoice " + s.Debt.Number + " first."
	case s.ActiveDrivers > int64(terms.Drivers):
		o.Blocked = fmt.Sprintf("You have %d active drivers; this plan allows %d. Deactivate some first.",
			s.ActiveDrivers, terms.Drivers)
	}
	return o
}

// changeTo is what moving to other terms does.
func (s Situation) changeTo(t Terms) Change {
	cur, err := s.Account.Terms(s.Account.Plan)
	switch {
	case err != nil || t.Monthly > cur.Monthly:
		return Upgrade
	case t.Monthly < cur.Monthly:
		return Downgrade
	default:
		return Switch
	}
}
