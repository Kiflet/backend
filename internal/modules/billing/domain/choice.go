package domain

import (
	"fmt"
	"slices"
	"time"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// Choice is a plan, and how often to be billed for it.
type Choice struct {
	Plan  string
	Cycle string
}

// Change is what a choice of plan does.
type Change string

// The changes of plan. Switch is to another plan at the same price.
const (
	Subscribe Change = "subscribe"
	Keep      Change = "keep"
	Upgrade   Change = "upgrade"
	Switch    Change = "switch"
	Downgrade Change = "downgrade"
)

// Situation is what a choice is judged by.
type Situation struct {
	Account Account
	// ActiveDrivers is how many the company has.
	ActiveDrivers int64
	// Open is the invoice of an earlier choice that waits to be paid; nil for none.
	Open *Invoice
	// Debt is the oldest invoice that the company owes; nil for none.
	Debt *Debt
	Now  time.Time
}

// Outcome is what a choice comes to: an invoice to pay, or a change that is made now or
// waits for the end of the period.
type Outcome struct {
	// Change is what it did; "" when the same choice had been made and its invoice waits.
	Change Change
	// From and To are what the company pays for and what it chose.
	From, To Terms
	// Lapse is whether an earlier choice's open invoice no longer stands.
	Lapse bool
	// Issue is the invoice to pay for the choice, and Waiting the one that waits already.
	Issue   *Draft
	Waiting *Invoice
	// Save is the subscription as it becomes now; nil when it stays as it is.
	Save *Subscription
	// Message says what happens, when there is nothing to pay.
	Message string
}

// Choose says what a choice comes to. A company on a trial, or whose subscription has ended,
// pays for a first period. One that pays already and upgrades pays the difference over the
// rest of the period; a downgrade, or a change in how often it is billed, waits for the end
// of the period.
func (s Situation) Choose(c Choice) (Outcome, error) {
	if !slices.Contains(Cycles, c.Cycle) {
		return Outcome{}, apperror.Invalid("cycle", "Choose monthly or annual billing.")
	}
	a := s.Account
	next, err := a.Terms(c.Plan)
	if err != nil {
		return Outcome{}, err
	}
	fresh := !a.Running(s.Now)
	if !fresh && a.StoppedAt != nil {
		return Outcome{}, apperror.Conflict(fmt.Sprintf(
			"Your plan ends on %s and won't renew. Turn renewal back on first, then change your plan.", s.endsOn()))
	}
	if over := s.ActiveDrivers - int64(next.Drivers); over > 0 && (c.Plan != a.Plan || fresh) {
		return Outcome{}, apperror.Limit(fmt.Sprintf(
			"You have %d active drivers and the %s plan allows %d. Deactivate %d first.",
			s.ActiveDrivers, next.Plan.Name, next.Drivers, over))
	}
	if fresh {
		return s.subscribe(next, c.Cycle), nil
	}
	// A new plan waits until what is owed is paid. Keeping the plan, or changing only how
	// often it is billed, doesn't.
	if c.Plan != a.Plan && s.Debt != nil {
		return Outcome{}, apperror.Conflict(fmt.Sprintf("Pay invoice %s first, then change your plan.", s.Debt.Number))
	}
	cur, err := a.Terms(a.Plan)
	if err != nil {
		return Outcome{}, err
	}
	switch {
	case c.Plan == a.Plan:
		return s.keep(cur, c.Cycle)
	case next.Monthly > cur.Monthly:
		return s.upgrade(cur, next, c.Cycle), nil
	case next.Monthly == cur.Monthly:
		return s.swap(cur, next, c.Cycle), nil
	default:
		return s.downgrade(cur, next, c.Cycle), nil
	}
}

func (s Situation) endsOn() string { return date(orZero(s.Account.PeriodEnd), s.Now.Location()) }

// pending is the subscription with a change that waits for the end of the period: to a
// plan, nil for none, and to a cycle, unless that is the one it has.
func (s Situation) pending(plan *string, cycle string) *Subscription {
	sub := s.Account.Subscription
	sub.NextPlan, sub.NextCycle = plan, nil
	if cycle != sub.Cycle {
		sub.NextCycle = &cycle
	}
	return &sub
}

// subscribe starts a fresh subscription. Its period starts when the invoice is paid, or
// when the trial ends if that is later: paying early doesn't cut the trial short.
func (s Situation) subscribe(next Terms, cycle string) Outcome {
	if o := s.Open; o != nil && o.Kind == ForPlan && o.Plan == next.Plan.Code && o.Cycle == cycle {
		return Outcome{To: next, Waiting: o}
	}
	afterTrial := ""
	if ends := s.Account.TrialEnds; s.Account.OnTrial() && ends != nil && ends.After(s.Now) {
		afterTrial = ", and not before your free trial ends on " + date(*ends, s.Now.Location())
	}
	return Outcome{Change: Subscribe, To: next, Lapse: true, Issue: &Draft{
		Kind: ForPlan, Plan: next.Plan.Code, Cycle: cycle, Due: s.Now.AddDate(0, 0, DueDays),
		Lines: []Line{line(firstPeriod(next.Plan.Name, cycle), 1, PeriodPrice(next.Monthly, cycle))},
		Intro: fmt.Sprintf("Thank you for choosing the %s plan. It starts as soon as this invoice is paid%s.",
			next.Plan.Name, afterTrial),
	}}
}

// firstPeriod describes a first period, which starts when it is paid for.
func firstPeriod(plan, cycle string) string {
	if cycle == Annual {
		return plan + " plan, billed annually: one year from payment (12 months for the price of 10)"
	}
	return plan + " plan, billed monthly: one month from payment"
}

// keep stays on the plan: it changes how often it is billed, or takes back a change that
// hasn't happened yet.
func (s Situation) keep(cur Terms, cycle string) (Outcome, error) {
	a := s.Account
	out := Outcome{Change: Keep, From: cur, To: cur, Lapse: s.Open != nil, Save: s.pending(nil, cycle)}
	switch {
	case out.Save.NextCycle != nil:
		out.Message = fmt.Sprintf("From %s you'll be billed %s.", s.endsOn(), adverb(cycle))
	case a.NextPlan != nil || a.NextCycle != nil || s.Open != nil:
		out.Message = fmt.Sprintf("You'll stay on the %s plan, billed %s.", cur.Plan.Name, adverb(a.Cycle))
	default:
		return Outcome{}, apperror.Invalid("plan", "You're already on this plan.")
	}
	return out, nil
}

// upgrade moves to a dearer plan, once the difference for the rest of the period is paid.
func (s Situation) upgrade(cur, next Terms, cycle string) Outcome {
	a := s.Account
	out := Outcome{Change: Upgrade, From: cur, To: next, Save: s.pending(nil, cycle)}
	if o := s.Open; o != nil && o.Kind == ForUpgrade && o.Plan == next.Plan.Code {
		out.Change, out.Waiting = "", o
		return out
	}
	out.Lapse = true
	start, end := orZero(a.PeriodStart), orZero(a.PeriodEnd)
	amount := Prorate(PeriodPrice(next.Monthly-cur.Monthly, a.Cycle), start, end, s.Now)
	if amount == 0 {
		sub := out.Save.on(next)
		out.Save, out.Message = &sub, nowOn(next)
		return out
	}
	if start.Before(s.Now) {
		start = s.Now
	}
	// The difference was worked out for the period in progress, so the invoice lapses when
	// the period ends.
	due := s.Now.AddDate(0, 0, DueDays)
	if end.Before(due) {
		due = end
	}
	out.Issue = &Draft{
		Kind: ForUpgrade, Plan: next.Plan.Code, Cycle: a.Cycle, Due: due, Period: &Period{start, end},
		Lines: []Line{line(fmt.Sprintf("Upgrade from %s to %s for the rest of the period, %s to %s",
			cur.Plan.Name, next.Plan.Name, date(start, s.Now.Location()), s.endsOn()), 1, amount)},
		Intro: fmt.Sprintf("Your upgrade to the %s plan applies as soon as this invoice is paid.", next.Plan.Name),
	}
	return out
}

// swap moves to another plan at the same price, now.
func (s Situation) swap(cur, next Terms, cycle string) Outcome {
	sub := s.pending(nil, cycle).on(next)
	return Outcome{Change: Switch, From: cur, To: next, Lapse: true, Save: &sub, Message: nowOn(next)}
}

// downgrade moves to a cheaper plan at the end of the period.
func (s Situation) downgrade(cur, next Terms, cycle string) Outcome {
	return Outcome{
		Change: Downgrade, From: cur, To: next, Lapse: true, Save: s.pending(&next.Plan.Code, cycle),
		Message: fmt.Sprintf("Your plan changes to %s on %s. Until then, nothing changes.", next.Plan.Name, s.endsOn()),
	}
}

func nowOn(t Terms) string { return fmt.Sprintf("You're now on the %s plan.", t.Plan.Name) }

func adverb(cycle string) string {
	if cycle == Annual {
		return "annually"
	}
	return "monthly"
}
