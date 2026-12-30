package domain

import (
	"testing"
	"time"
)

func TestStopRenewal(t *testing.T) {
	a := paying()
	a.NextPlan, a.NextCycle = new(Starter), new(Annual)
	sub, err := a.StopRenewal(nil, now)
	if err != nil || sub.NextPlan != nil || sub.NextCycle != nil || !sub.PeriodEnd.Equal(*a.PeriodEnd) {
		t.Errorf("it runs to the end of the period: %+v, %v", sub, err)
	}
	sameTime(t, "stopped", sub.StoppedAt, now)

	// With the renewal's invoice unpaid, it ends where that began.
	unpaid := &Invoice{Kind: ForRenewal, PeriodStart: new(day(2026, time.December, 9))}
	if sub, err = a.StopRenewal(unpaid, now); err != nil || !sub.Ended(now) {
		t.Errorf("an unpaid renewal: %+v, %v, want the plan over", sub, err)
	}
	sameTime(t, "it ends", sub.PeriodEnd, *unpaid.PeriodStart)

	_, err = trying().StopRenewal(nil, now)
	refused(t, "a trial", err, "conflict", "There's no subscription renewing to cancel.")
	a.StoppedAt = &now
	_, err = a.StopRenewal(nil, now)
	refused(t, "again", err, "conflict", "Renewal is already off: your plan ends on 31 Dec 2026.")
}

func TestResumeRenewal(t *testing.T) {
	a := paying()
	_, err := a.ResumeRenewal(now)
	refused(t, "one that renews", err, "conflict", "Your plan already renews.")
	a.StoppedAt = &now
	if sub, err := a.ResumeRenewal(now); err != nil || sub.StoppedAt != nil {
		t.Errorf("one that runs: %+v, %v", sub, err)
	}
	_, err = a.ResumeRenewal(*a.PeriodEnd)
	refused(t, "one that has ended", err, "conflict", "Your plan has ended. Choose a plan below to start again.")
}

func TestRenews(t *testing.T) {
	a := paying()
	same(t, "in the period", a.Renews(now), false)
	same(t, "at its end", a.Renews(*a.PeriodEnd), true)
	a.StoppedAt = &now
	same(t, "with renewal off", a.Renews(*a.PeriodEnd), false)
	same(t, "on a trial", trying().Renews(now), false)
}

func TestRenew(t *testing.T) {
	a := paying()
	later := a.PeriodEnd.Add(time.Minute)
	sub, d, err := a.Renew(20, later)
	if err != nil {
		t.Fatal(err)
	}
	sameTime(t, "it follows on", sub.PeriodStart, *a.PeriodEnd)
	sameTime(t, "to the billing day", sub.PeriodEnd, day(2027, time.January, 31))
	if d.Kind != ForRenewal || !d.Period.Start.Equal(*sub.PeriodStart) || !d.Due.Equal(later.AddDate(0, 0, 7)) {
		t.Errorf("its invoice: %+v", d)
	}
	same(t, "what it charges", d.Lines[0], Line{
		Description: "Business plan, billed monthly: 31 Dec 2026 to 31 Jan 2027", Quantity: 1, Unit: 900_000, Amount: 900_000,
	})
	same(t, "what it says", d.Intro, "Your Business plan renews for 31 Dec 2026 to 31 Jan 2027.")

	// After a suspension, the days gone by aren't billed.
	late := day(2027, time.January, 15)
	if sub, _, err = a.Renew(20, late); err != nil || *sub.BillingDay != 15 {
		t.Errorf("late: %+v, %v", sub, err)
	}
	sameTime(t, "late, it starts", sub.PeriodStart, late)
	sameTime(t, "and ends", sub.PeriodEnd, day(2027, time.February, 15))
}

func TestRenewWithAChange(t *testing.T) {
	a := paying()
	a.NextPlan, a.NextCycle = new(Starter), new(Annual)
	sub, d, err := a.Renew(10, *a.PeriodEnd)
	if err != nil || sub.Plan != Starter || sub.Cycle != Annual || sub.Drivers != 10 || sub.Texts != 500 ||
		sub.NextPlan != nil || sub.NextCycle != nil || d.Plan != Starter || d.Lines[0].Amount != 2_500_000 {
		t.Errorf("the change is made: %+v, %+v, %v", sub, d, err)
	}
	sub, d, err = a.Renew(11, *a.PeriodEnd)
	if err != nil || sub.Plan != Business || sub.Cycle != Annual || sub.NextPlan != nil {
		t.Errorf("one that doesn't fit isn't: %+v, %v", sub, err)
	}
	same(t, "why", d.Intro, "Your change to the Starter plan was cancelled: you have 11 active drivers and it allows 10. "+
		"Your Business plan renews for 31 Dec 2026 to 31 Dec 2027.")
	a.NextPlan = new(Enterprise)
	_, d, err = a.Renew(10, *a.PeriodEnd)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "an offer withdrawn", d.Intro, "Your change to the Enterprise plan was cancelled: it is no longer available. "+
		"Your Business plan renews for 31 Dec 2026 to 31 Dec 2027.")
	a.Plan, a.NextPlan = "legacy", nil
	if _, _, err = a.Renew(10, *a.PeriodEnd); err == nil {
		t.Error("a plan that can't be paid for renews")
	}
}

func TestPaidForAPlan(t *testing.T) {
	a := trying()
	sub, period := a.Paid(Invoice{Kind: ForPlan, Plan: Business, Cycle: Annual}, now)
	if sub.Plan != Business || sub.Cycle != Annual || sub.Drivers != 50 || *sub.BillingDay != 16 {
		t.Errorf("a first plan: %+v", sub)
	}
	sameTime(t, "it starts after the trial", sub.PeriodStart, *a.TrialEnds)
	sameTime(t, "and that is when it subscribed", sub.SubscribedAt, *a.TrialEnds)
	sameTime(t, "for a year", &period.End, day(2027, time.December, 16))

	a = paying()
	a.StoppedAt, a.NextPlan, a.NextCycle = &now, new(Starter), new(Annual)
	sub, _ = a.Paid(Invoice{Kind: ForPlan, Plan: Starter, Cycle: Monthly}, now)
	if sub.StoppedAt != nil || sub.NextPlan != nil || sub.NextCycle != nil {
		t.Errorf("starting again leaves no change waiting: %+v", sub)
	}
	sameTime(t, "it starts when it is paid", sub.PeriodStart, now)
}

func TestPaidForTheRest(t *testing.T) {
	a := paying()
	a.Plan, a.NextPlan, a.NextCycle = Starter, new(Starter), new(Annual)
	sub, period := a.Paid(Invoice{Kind: ForUpgrade, Plan: Business}, now)
	if sub.Plan != Business || sub.Drivers != 50 || sub.NextPlan != nil || *sub.NextCycle != Annual ||
		!sub.PeriodEnd.Equal(*a.PeriodEnd) || period != nil {
		t.Errorf("an upgrade: %+v, %v", sub, period)
	}

	a = paying()
	renewal := Invoice{Kind: ForRenewal, DueAt: now.AddDate(0, 0, -6)}
	if sub, period = a.Paid(renewal, now); period != nil || !sub.PeriodEnd.Equal(*a.PeriodEnd) {
		t.Errorf("a renewal within the grace: %+v, %v", sub, period)
	}
	renewal.DueAt = now.AddDate(0, 0, -GraceDays)
	sub, period = a.Paid(renewal, now)
	if period == nil || *sub.BillingDay != 11 {
		t.Fatalf("one paid once the company was read-only: %+v, %v, want the period to start again", sub, period)
	}
	sameTime(t, "it starts again", sub.PeriodStart, now)
	sameTime(t, "for a month", &period.End, day(2027, time.January, 11))

	if sub, period = a.Paid(Invoice{Kind: ForTexts}, now); sub != nil || period != nil {
		t.Errorf("texts change nothing: %+v, %v", sub, period)
	}
}
