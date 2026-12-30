package domain

import (
	"fmt"
	"strings"
	"time"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// lateRenewal is how long after a period ended the next one still follows on from it,
// rather than starting when it is renewed.
const lateRenewal = 24 * time.Hour

// StopRenewal turns a company's renewal off. The plan runs to the end of the period that is
// paid for. A renewal invoice that isn't paid yet, if there is one, is cancelled with the
// period it was for, so nothing is owed for it and the plan ends at once.
func (a Account) StopRenewal(unpaid *Invoice, now time.Time) (Subscription, error) {
	if !a.Running(now) {
		return Subscription{}, apperror.Conflict("There's no subscription renewing to cancel.")
	}
	if a.StoppedAt != nil {
		return Subscription{}, apperror.Conflict(fmt.Sprintf("Renewal is already off: your plan ends on %s.",
			date(orZero(a.PeriodEnd), now.Location())))
	}
	sub := a.Subscription
	sub.NextPlan, sub.NextCycle, sub.StoppedAt = nil, nil, &now
	if unpaid != nil && unpaid.PeriodStart != nil {
		sub.PeriodStart, sub.PeriodEnd = unpaid.PeriodStart, unpaid.PeriodStart
	}
	return sub, nil
}

// ResumeRenewal turns renewal back on while the period still runs. Once it has ended, the
// company chooses a plan instead.
func (a Account) ResumeRenewal(now time.Time) (Subscription, error) {
	if !a.Subscribed() || a.StoppedAt == nil {
		return Subscription{}, apperror.Conflict("Your plan already renews.")
	}
	if a.Ended(now) {
		return Subscription{}, apperror.Conflict("Your plan has ended. Choose a plan below to start again.")
	}
	sub := a.Subscription
	sub.StoppedAt = nil
	return sub, nil
}

// Renews says whether the company's period is over and the next one starts.
func (a Account) Renews(now time.Time) bool {
	return a.Subscribed() && a.StoppedAt == nil && !a.PeriodEnd.After(now)
}

// Renew starts the next period: the subscription as it becomes, and the invoice for it. A
// change that waited for the end of the period is made, a smaller plan only if the active
// drivers fit in it.
func (a Account) Renew(activeDrivers int64, now time.Time) (Subscription, Draft, error) {
	plan, cycle, said := a.Plan, a.Cycle, ""
	if a.NextCycle != nil {
		cycle = *a.NextCycle
	}
	if a.NextPlan != nil {
		plan, said = a.changesTo(*a.NextPlan, activeDrivers)
	}
	terms, err := a.Terms(plan)
	if err != nil {
		return Subscription{}, Draft{}, fmt.Errorf("renew the %s plan: %w", plan, err)
	}
	zone := now.Location()
	// The next period follows on from the last, unless that ended more than a day ago: the
	// company was suspended (or the job wasn't running), and time already gone by isn't
	// billed.
	start, day := a.PeriodEnd.In(zone), a.billingDay(zone)
	if now.Sub(start) > lateRenewal {
		start, day = now, int32(now.Day())
	}
	period := Period{Start: start, End: PeriodEnd(start, cycle, day)}
	sub := a.on(terms)
	sub.Cycle, sub.BillingDay = cycle, &day
	sub.PeriodStart, sub.PeriodEnd = &period.Start, &period.End
	sub.NextPlan, sub.NextCycle = nil, nil

	from, to := date(period.Start, zone), date(period.End, zone)
	renews := fmt.Sprintf("Your %s plan renews for %s to %s.", terms.Plan.Name, from, to)
	return sub, Draft{
		Kind: ForRenewal, Plan: plan, Cycle: cycle, Period: &period, Due: now.AddDate(0, 0, DueDays),
		Lines: []Line{line(fmt.Sprintf("%s plan, billed %s: %s to %s", terms.Plan.Name, adverb(cycle), from, to),
			1, PeriodPrice(terms.Monthly, cycle))},
		Intro: strings.TrimSpace(said + " " + renews),
	}, nil
}

// changesTo is the plan that a company goes on with when it asked for another, and why, when
// it isn't that one.
func (a Account) changesTo(next string, activeDrivers int64) (plan, why string) {
	cancelled := "Your change to the " + PlanName(next) + " plan was cancelled: "
	terms, err := a.Terms(next)
	switch {
	case err != nil:
		return a.Plan, cancelled + "it is no longer available."
	case activeDrivers > int64(terms.Drivers):
		return a.Plan, cancelled +
			fmt.Sprintf("you have %d active drivers and it allows %d.", activeDrivers, terms.Drivers)
	default:
		return next, ""
	}
}

// Paid is what paying an invoice comes to: the subscription as it becomes, nil when it has
// nothing to do with it, and the period that the invoice pays for, nil when that was known
// already. at is when the money arrived.
func (a Account) Paid(i Invoice, at time.Time) (*Subscription, *Period) {
	sub := a.Subscription
	plan, _ := PlanOf(i.Plan)
	switch i.Kind {
	case ForPlan:
		start := at
		if a.OnTrial() && a.TrialEnds != nil && a.TrialEnds.After(at) {
			start = a.TrialEnds.In(at.Location())
		}
		sub = sub.on(a.paidTerms(plan))
		sub.Cycle, sub.SubscribedAt = i.Cycle, &start
		sub.NextPlan, sub.NextCycle, sub.StoppedAt = nil, nil, nil
		return sub.from(start)
	case ForUpgrade:
		sub = sub.on(a.paidTerms(plan))
		sub.NextPlan = nil
		return &sub, nil
	case ForRenewal:
		if at.Before(i.readOnlyAt()) {
			return &sub, nil
		}
		// Paid only once the company was read-only: the period starts again.
		return sub.from(at)
	default:
		return nil, nil
	}
}

// from is the subscription with a period that starts afresh.
func (s Subscription) from(start time.Time) (*Subscription, *Period) {
	day := int32(start.Day())
	p := Period{Start: start, End: PeriodEnd(start, s.Cycle, day)}
	s.BillingDay, s.PeriodStart, s.PeriodEnd = &day, &p.Start, &p.End
	return &s, &p
}
