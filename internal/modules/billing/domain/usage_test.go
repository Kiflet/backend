package domain

import (
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/alerts"
	"github.com/kiflet/backend/internal/modules/notify"
)

func TestUnsettledMonths(t *testing.T) {
	a := paying()
	february := day(2027, time.February, 3)
	first := func(y int, m time.Month) time.Time { return time.Date(y, m, 1, 0, 0, 0, 0, addis) }
	if got := a.UnsettledMonths(now); got != nil {
		t.Errorf("this month isn't over: %+v", got)
	}
	a.MonthTexts, a.Texts = 500, 3000 // it moved to a bigger plan in December
	got := a.UnsettledMonths(february)
	if len(got) != 2 || !got[0].Start.Equal(first(2026, time.December)) || !got[0].End.Equal(first(2027, time.January)) ||
		got[0].Included != 500 || got[1].Included != 3000 || !got[1].End.Equal(first(2027, time.February)) {
		t.Errorf("two months: %+v", got)
	}
	a.SubscribedAt = new(day(2026, time.December, 20))
	if got = a.UnsettledMonths(february); !got[0].Start.Equal(*a.SubscribedAt) {
		t.Errorf("the month it subscribed in counts from %s", got[0].Start)
	}
	a.SubscribedAt = new(day(2027, time.January, 5))
	if got = a.UnsettledMonths(february); len(got) != 1 || !got[0].Start.Equal(*a.SubscribedAt) {
		t.Errorf("months before it subscribed: %+v", got)
	}
	never := paying()
	never.TextsBilledTo = nil
	platform := paying()
	platform.SubscribedAt = nil
	for name, a := range map[string]Account{"a trial": trying(), "no month settled": never, "the platform": platform} {
		if got := a.UnsettledMonths(february); got != nil {
			t.Errorf("%s: %+v, want nothing billed", name, got)
		}
	}
}

func TestSettled(t *testing.T) {
	a := paying()
	same(t, "this month", a.Settled(now), true)
	same(t, "in January", a.Settled(day(2027, time.January, 1)), false)
	a.TextsBilledTo = nil
	same(t, "never", a.Settled(now), false)
}

func TestExtra(t *testing.T) {
	a, january := paying(), day(2027, time.January, 1)
	month := a.UnsettledMonths(january)[0]
	if d := a.Extra(month, 3000, january); d != nil {
		t.Errorf("no more than the allowance is billed: %+v", d)
	}
	d := a.Extra(month, 3120, january)
	if d == nil || d.Kind != ForTexts || !d.Period.Start.Equal(month.Start) || !d.Due.Equal(january.AddDate(0, 0, 7)) {
		t.Fatalf("120 more: %+v", d)
	}
	same(t, "what was counted", *d.Texts, Texts{Month: "2026-12", Sent: 3120, Included: 3000, Extra: 120})
	same(t, "what it charges", d.Lines[0], Line{
		Description: "Text messages beyond the 3,000 included in December 2026, counted in SMS parts (a long text is several)",
		Quantity:    120, Unit: 50, Amount: 6000,
	})
	same(t, "what it says", d.Intro, "In December 2026, Abay Freight sent 3,120 text messages, 120 more than the 3,000 "+
		"your plan includes.")
}

func TestTextsSince(t *testing.T) {
	a := paying()
	first := time.Date(2026, time.December, 1, 0, 0, 0, 0, addis)
	sameTime(t, "a month's", new(a.TextsSince(now)), first)
	a.SubscribedAt = new(day(2026, time.December, 5))
	sameTime(t, "a plan's that started this month", new(a.TextsSince(now)), *a.SubscribedAt)
	a = trying()
	sameTime(t, "a trial's", new(a.TextsSince(now)), a.CreatedAt)
}

func TestTextAllowance(t *testing.T) {
	same(t, "one that pays", paying().TextAllowance(), notify.Allowance{PerHour: 1000})
	a := trying()
	same(t, "a trial", a.TextAllowance(), notify.Allowance{PerHour: 100, Trial: 500, TrialSince: a.CreatedAt})
}

func TestUseAlerts(t *testing.T) {
	u := Use{Plan: Business, ActiveDrivers: 39, Drivers: 50, Sent: 2399, Texts: 3000, PeriodStart: &now}
	if got := u.Alerts(now); got != nil {
		t.Errorf("under 80%%: %+v", got)
	}
	u.ActiveDrivers, u.Sent = 40, 2400
	got := u.Alerts(now)
	if len(got) != 2 {
		t.Fatalf("at 80%%: %+v", got)
	}
	same(t, "drivers", got[0], alerts.Alert{
		Type: alerts.DriverLimitNear, Severity: alerts.Info, Episode: "50/1796970600",
		Message: "40 of the 50 driver places on your Business plan are in use. " +
			"An administrator can move to a bigger plan on the Billing page.",
	})
	same(t, "texts", got[1], alerts.Alert{
		Type: alerts.SMSQuotaNear, Severity: alerts.Info, Episode: "2026-12/3000",
		Message: "2,400 of the 3,000 text messages included this month have been sent. " +
			"Texts keep going out beyond that, at ETB 0.50 each on next month's invoice.",
	})
	u = Use{Plan: Trial, ActiveDrivers: 8, Drivers: 10, Sent: 450, Texts: 500}
	got = u.Alerts(now)
	same(t, "a trial's episode", got[0].Episode, "10/trial")
	same(t, "a trial's texts", got[1].Message, "450 of the 500 text messages included this month have been sent.")
	if got = (Use{Plan: "legacy"}).Alerts(now); got != nil {
		t.Errorf("a plan that allows none: %+v", got)
	}
}
