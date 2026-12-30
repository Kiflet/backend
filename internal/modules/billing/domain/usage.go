package domain

import (
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/alerts"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/text"
)

// Month is a calendar month's texts, as a paying company is billed for them.
type Month struct {
	// Period is the part of the month that the company had its subscription for.
	Period
	// Included are the texts that the price covered.
	Included int32
	first    time.Time
}

// UnsettledMonths are the months before now's whose texts weren't settled yet, oldest
// first; none for a company on its trial, which isn't billed for texts.
func (a Account) UnsettledMonths(now time.Time) []Month {
	if a.TextsBilledTo == nil || a.OnTrial() || a.SubscribedAt == nil {
		return nil
	}
	var out []Month
	included, current := a.MonthTexts, MonthStart(now)
	for first := DayIn(*a.TextsBilledTo, now.Location()); first.Before(current); first = first.AddDate(0, 1, 0) {
		m := Month{Period: Period{Start: first, End: first.AddDate(0, 1, 0)}, Included: included, first: first}
		if a.SubscribedAt.After(m.Start) {
			m.Start = *a.SubscribedAt
		}
		if m.Start.Before(m.End) {
			out = append(out, m)
		}
		// The allowance that was kept is the first month's; the next ones start with the
		// plan's.
		included = a.Texts
	}
	return out
}

// Settled says whether a company's texts are settled up to now's month.
func (a Account) Settled(now time.Time) bool {
	return a.TextsBilledTo != nil && !DayIn(*a.TextsBilledTo, now.Location()).Before(MonthStart(now))
}

// Extra is the invoice for the texts that a company sent beyond a month's allowance; nil
// when it sent no more.
func (a Account) Extra(m Month, sent int64, now time.Time) *Draft {
	extra := sent - int64(m.Included)
	if extra <= 0 {
		return nil
	}
	month, included := m.first.Format("January 2006"), text.Number(int64(m.Included))
	return &Draft{
		Kind: ForTexts, Plan: a.Plan, Cycle: a.Cycle, Period: &m.Period, Due: now.AddDate(0, 0, DueDays),
		Texts: &Texts{Month: m.first.Format("2006-01"), Sent: sent, Included: m.Included, Extra: extra},
		Lines: []Line{line(fmt.Sprintf("Text messages beyond the %s included in %s, counted in SMS parts "+
			"(a long text is several)", included, month), extra, ExtraText)},
		Intro: fmt.Sprintf("In %s, %s sent %s text messages, %s more than the %s your plan includes.",
			month, a.Name, text.Number(sent), text.Number(extra), included),
	}
}

// TextsSince is when the texts began that count against what the company's plan includes: a
// trial's cover the whole trial, and others are the month's, on a plan that started this
// month those since it started.
func (a Account) TextsSince(now time.Time) time.Time {
	since := MonthStart(now)
	switch {
	case a.OnTrial():
		return a.CreatedAt
	case a.SubscribedAt != nil && a.SubscribedAt.After(since):
		return *a.SubscribedAt
	default:
		return since
	}
}

// TextAllowance is how many texts the company may send, so that an account can't be used to
// send spam at the platform's expense.
func (a Account) TextAllowance() notify.Allowance {
	if !a.OnTrial() {
		return notify.Allowance{PerHour: TextsPerHour}
	}
	trial, _ := PlanOf(Trial)
	return notify.Allowance{PerHour: TrialTextsPerHour, Trial: int64(trial.Texts), TrialSince: a.CreatedAt}
}

// Use is how much of its plan a company uses.
type Use struct {
	Company       uuid.UUID
	Plan          string
	ActiveDrivers int64
	// Drivers and Texts are what the plan allows, the texts this month's.
	Drivers int32
	Texts   int32
	// Sent are the texts sent this month.
	Sent int64
	// PeriodStart is the period's; nil on a trial.
	PeriodStart *time.Time
}

// near says whether at least 80% of what is allowed is used.
func near(used int64, allowed int32) bool { return allowed > 0 && used*5 >= int64(allowed)*4 }

// Alerts tell the office that it uses at least 80% of its driver places, once in a period,
// or of the month's texts, once a month.
func (u Use) Alerts(now time.Time) []alerts.Alert {
	var out []alerts.Alert
	if near(u.ActiveDrivers, u.Drivers) {
		period := "trial"
		if u.PeriodStart != nil {
			period = strconv.FormatInt(u.PeriodStart.Unix(), 10)
		}
		out = append(out, alerts.Alert{
			TenantID: u.Company, Type: alerts.DriverLimitNear, Severity: alerts.Info,
			Message: fmt.Sprintf("%d of the %d driver places on your %s plan are in use. "+
				"An administrator can move to a bigger plan on the Billing page.",
				u.ActiveDrivers, u.Drivers, PlanName(u.Plan)),
			Episode: fmt.Sprintf("%d/%s", u.Drivers, period),
		})
	}
	if near(u.Sent, u.Texts) {
		said := fmt.Sprintf("%s of the %s text messages included this month have been sent.",
			text.Number(u.Sent), text.Number(int64(u.Texts)))
		if u.Plan != Trial {
			said += fmt.Sprintf(" Texts keep going out beyond that, at %s each on next month's invoice.", Money(ExtraText))
		}
		out = append(out, alerts.Alert{
			TenantID: u.Company, Type: alerts.SMSQuotaNear, Severity: alerts.Info, Message: said,
			Episode: fmt.Sprintf("%s/%d", now.Format("2006-01"), u.Texts),
		})
	}
	return out
}
