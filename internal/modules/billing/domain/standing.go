package domain

import (
	"fmt"
	"time"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// State is where a company is with paying.
type State string

// The states of a company's standing.
const (
	Trialing   State = "trialing"
	TrialEnded State = "trial_ended"
	Active     State = "active"
	Due        State = "due"
	PastDue    State = "past_due"
	ReadOnly   State = "read_only"
	Ended      State = "ended"
)

// Debt is the oldest invoice that a company owes: a renewal's or a usage one.
type Debt struct {
	Number string
	DueAt  time.Time
}

// Paying is what a company's standing follows from.
type Paying struct {
	Plan      string
	TrialEnds *time.Time
	// Ends is when its subscription ends, if its renewal was turned off.
	Ends *time.Time
	Debt *Debt
}

// Standing is where a company is with paying for the product. Three states make it
// read-only: a trial that has ended, a debt still unpaid GraceDays after it was due, and a
// subscription whose renewal was turned off and whose last period is over.
type Standing struct {
	State State
	// TrialEnds is when a trial ends or ended.
	TrialEnds *time.Time
	// Ends is when a subscription that won't renew ends or ended.
	Ends *time.Time
	// Debt is what the company owes, and ReadOnlyAt when that makes it read-only.
	Debt       *Debt
	ReadOnlyAt *time.Time
	// DaysLeft counts whole days, rounded up, until the trial ends or, when a debt is
	// overdue, until the company becomes read-only.
	DaysLeft int
}

// StandingOf works out a company's standing.
func StandingOf(p Paying, now time.Time) Standing {
	if p.Plan == Trial {
		return trialStanding(p.TrialEnds, now)
	}
	s := Standing{State: Active, Ends: p.Ends}
	if p.Ends != nil && !now.Before(*p.Ends) {
		s.State = Ended
		return s
	}
	if p.Debt == nil {
		return s
	}
	readOnlyAt := p.Debt.DueAt.AddDate(0, 0, GraceDays)
	s.Debt, s.ReadOnlyAt = p.Debt, &readOnlyAt
	switch {
	case now.Before(p.Debt.DueAt):
		s.State = Due
	case now.Before(readOnlyAt):
		s.State, s.DaysLeft = PastDue, daysUntil(now, readOnlyAt)
	default:
		s.State = ReadOnly
	}
	return s
}

// StandingFor is the standing of the company that someone signed in works for.
func StandingFor(p *identity.Principal, now time.Time) Standing {
	paying := Paying{Plan: p.TenantPlan, TrialEnds: p.TrialEnds, Ends: p.SubscriptionEnds}
	if p.DebtNumber != "" && p.DebtDue != nil {
		paying.Debt = &Debt{Number: p.DebtNumber, DueAt: *p.DebtDue}
	}
	return StandingOf(paying, now)
}

func trialStanding(ends *time.Time, now time.Time) Standing {
	s := Standing{State: Trialing, TrialEnds: ends}
	switch {
	case ends == nil:
	case now.Before(*ends):
		s.DaysLeft = daysUntil(now, *ends)
	default:
		s.State = TrialEnded
	}
	return s
}

// ReadOnly says whether booking and adding to the fleet are blocked.
func (s Standing) ReadOnly() bool {
	return s.State == TrialEnded || s.State == ReadOnly || s.State == Ended
}

// What puts a company's standing right.
const (
	ChoosePlan    = "choose_plan"
	Pay           = "pay"
	ResumeRenewal = "resume_renewal"
)

// Action is what puts the standing right; "" when nothing needs doing.
func (s Standing) Action() string {
	switch s.State {
	case Trialing, TrialEnded, Ended:
		return ChoosePlan
	case Due, PastDue, ReadOnly:
		return Pay
	case Active:
		if s.Ends != nil {
			return ResumeRenewal
		}
	}
	return ""
}

// Refusal refuses what read-only mode blocks: booking and assigning shipments, and adding
// drivers, vehicles and staff. Work already on the road is never blocked, and neither is
// paying.
func (s Standing) Refusal() error {
	const blocked = "so %s account is read-only: shipments on the road carry on, but booking or assigning " +
		"shipments and adding drivers, vehicles or staff wait until %s on the Billing page."
	const choose = "an administrator chooses a plan"
	switch s.State {
	case TrialEnded:
		return apperror.Limit("Your company's free trial has ended, " +
			fmt.Sprintf(blocked, "the", choose) + " Nothing has been deleted.")
	case Ended:
		return apperror.Limit("Your company's subscription has ended, " +
			fmt.Sprintf(blocked, "the", choose) + " Nothing has been deleted.")
	case ReadOnly:
		return apperror.Limit("Invoice " + s.Debt.Number + " is unpaid, " +
			fmt.Sprintf(blocked, "your company's", "it is paid"))
	case Trialing, Active, Due, PastDue:
	}
	return nil
}
