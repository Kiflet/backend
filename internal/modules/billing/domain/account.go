package domain

import (
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// Account is a company as billing knows it.
type Account struct {
	ID        uuid.UUID
	Name      string
	City      string
	TIN       *string
	Email     *string
	Active    bool
	CreatedAt time.Time
	// TrialEnds is when its free trial ends or ended.
	TrialEnds *time.Time
	Subscription
	// Offer are the Enterprise terms it was offered; nil for none.
	Offer *Offer
	// TextsBilledTo is the month that its texts are settled up to, as the database keeps a
	// date, and MonthTexts how many are included in the one that isn't settled yet.
	TextsBilledTo *time.Time
	MonthTexts    int32
}

// Subscription is what a company pays for now, and what it changes to.
type Subscription struct {
	Plan  string
	Cycle string
	// Drivers and Texts are what the plan allows this company.
	Drivers int32
	Texts   int32
	// PeriodStart and PeriodEnd are the period that is paid for; nil on a trial.
	PeriodStart *time.Time
	PeriodEnd   *time.Time
	// SubscribedAt is when the company first paid for a plan, or did again after it had
	// ended.
	SubscribedAt *time.Time
	// NextPlan and NextCycle are what it changes to at the end of the period.
	NextPlan  *string
	NextCycle *string
	// BillingDay is the day of the month that its periods start on; nil for one from before
	// it was recorded.
	BillingDay *int32
	// StoppedAt is when its renewal was turned off.
	StoppedAt *time.Time
}

// Terms are what a plan costs a company and what it allows.
type Terms struct {
	Plan    Plan
	Monthly int64
	Drivers int32
	Texts   int32
}

// OnTrial says whether the company is on its free trial.
func (a Account) OnTrial() bool { return a.Plan == Trial }

// Subscribed says whether the company has a paid period, as opposed to a trial (or the
// platform's own account, which never pays).
func (a Account) Subscribed() bool { return !a.OnTrial() && a.PeriodEnd != nil }

// Ends is when a subscription ends whose renewal was turned off; nil while it renews.
func (s Subscription) Ends() *time.Time {
	if s.StoppedAt == nil {
		return nil
	}
	return s.PeriodEnd
}

// Ended says whether the subscription wasn't renewed and is over.
func (s Subscription) Ended(now time.Time) bool {
	ends := s.Ends()
	return ends != nil && !now.Before(*ends)
}

// Running says whether a paid period runs now, whether it renews or not.
func (a Account) Running(now time.Time) bool { return a.Subscribed() && !a.Ended(now) }

// Paying is what the company's standing follows from. debt is the oldest that it owes; nil
// for none.
func (a Account) Paying(debt *Debt) Paying {
	return Paying{Plan: a.Plan, TrialEnds: a.TrialEnds, Ends: a.Ends(), Debt: debt}
}

// Terms are what a plan would cost the company. Enterprise has the price and limits that
// the operator offered it, and can't be chosen without an offer.
func (a Account) Terms(plan string) (Terms, error) {
	p, ok := PlanOf(plan)
	if !ok || plan == Trial {
		return Terms{}, apperror.Invalid("plan", "Choose a plan.")
	}
	if plan == Enterprise && a.Offer == nil {
		return Terms{}, apperror.Invalid("plan",
			"Enterprise is priced for each company. Ask for an offer on the Help page.")
	}
	return a.paidTerms(p), nil
}

// paidTerms are Terms for a plan that is paid for already. Should the Enterprise offer have
// been withdrawn meanwhile, the plan's own limits apply.
func (a Account) paidTerms(p Plan) Terms {
	t := Terms{Plan: p, Monthly: p.Monthly, Drivers: p.Drivers, Texts: p.Texts}
	if p.Code == Enterprise && a.Offer != nil {
		t.Monthly = a.Offer.Monthly
		if a.Offer.Drivers != nil {
			t.Drivers = *a.Offer.Drivers
		}
		if a.Offer.Texts != nil {
			t.Texts = *a.Offer.Texts
		}
	}
	return t
}

// on is the subscription on other terms.
func (s Subscription) on(t Terms) Subscription {
	s.Plan, s.Drivers, s.Texts = t.Plan.Code, t.Drivers, t.Texts
	return s
}

// billingDay is the company's billing day, worked out for one whose day wasn't recorded.
func (s Subscription) billingDay(zone *time.Location) int32 {
	if s.BillingDay != nil {
		return *s.BillingDay
	}
	return BillingDay(orZero(s.PeriodStart).In(zone), orZero(s.SubscribedAt).In(zone))
}

// NoPlace refuses another active driver to a company whose plan has no place left.
func (a Account) NoPlace() error {
	return apperror.Limit(fmt.Sprintf("Your %s plan allows %d active drivers. "+
		"Deactivate one, or move to a bigger plan on the Billing page.", PlanName(a.Plan), a.Drivers))
}

// MoreDays refuses a number of days that no trial is extended by, whoever's it is.
func MoreDays(days int) error {
	const most = 90
	if days < 1 || days > most {
		return apperror.Invalid("days", "Extend by 1 to 90 days.")
	}
	return nil
}

// ExtendTrial is when a company's free trial ends with more days (MoreDays), which count
// from now for a trial that has ended.
func (a Account) ExtendTrial(days int, now time.Time) (time.Time, error) {
	if !a.OnTrial() {
		return time.Time{}, apperror.Conflict(a.Name + " is not on a free trial.")
	}
	from := now
	if a.TrialEnds != nil && a.TrialEnds.After(from) {
		from = *a.TrialEnds
	}
	return from.AddDate(0, 0, days), nil
}
