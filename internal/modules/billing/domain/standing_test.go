package domain

import (
	"errors"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/apperror"
)

func TestStanding(t *testing.T) {
	const day = 24 * time.Hour
	at := func(d time.Duration) *time.Time { return new(now.Add(d)) }
	owed := func(due time.Duration) *Debt { return &Debt{Number: "INV-2026-00007", DueAt: now.Add(due)} }
	for _, c := range []struct {
		name     string
		of       Paying
		state    State
		days     int
		readOnly bool
		action   string
	}{
		{"a trial with days left", Paying{Plan: Trial, TrialEnds: at(36 * time.Hour)}, Trialing, 2, false, ChoosePlan},
		{"one that ends within the hour", Paying{Plan: Trial, TrialEnds: at(time.Hour)}, Trialing, 1, false, ChoosePlan},
		{"one without an end", Paying{Plan: Trial}, Trialing, 0, false, ChoosePlan},
		{"one that has ended", Paying{Plan: Trial, TrialEnds: at(-time.Minute)}, TrialEnded, 0, true, ChoosePlan},
		{"one that ends now", Paying{Plan: Trial, TrialEnds: at(0)}, TrialEnded, 0, true, ChoosePlan},
		{"paid up", Paying{Plan: Starter, TrialEnds: at(-30 * day)}, Active, 0, false, ""},
		{"an invoice not yet due", Paying{Plan: Business, Debt: owed(3 * day)}, Due, 0, false, Pay},
		{"one that is overdue", Paying{Plan: Business, Debt: owed(-2 * day)}, PastDue, GraceDays - 2, false, Pay},
		{"grace that ends now", Paying{Plan: Business, Debt: owed(-GraceDays * day)}, ReadOnly, 0, true, Pay},
		{"one long unpaid", Paying{Plan: Business, Debt: owed(-40 * day)}, ReadOnly, 0, true, Pay},
		{"renewal off, still running", Paying{Plan: Starter, Ends: at(3 * day)}, Active, 0, false, ResumeRenewal},
		{
			"renewal off, and a debt", Paying{Plan: Starter, Ends: at(3 * day), Debt: owed(-2 * day)},
			PastDue, GraceDays - 2, false, Pay,
		},
		{"renewal off and ended", Paying{Plan: Starter, Ends: at(-time.Minute)}, Ended, 0, true, ChoosePlan},
		{
			"ended with a debt", Paying{Plan: Starter, Ends: at(-day), Debt: owed(-40 * day)},
			Ended, 0, true, ChoosePlan,
		},
	} {
		s := StandingOf(c.of, now)
		if s.State != c.state || s.DaysLeft != c.days || s.ReadOnly() != c.readOnly || s.Action() != c.action {
			t.Errorf("%s: %s with %d days left, read-only %v, to %q; want %s, %d, %v, %q", c.name,
				s.State, s.DaysLeft, s.ReadOnly(), s.Action(), c.state, c.days, c.readOnly, c.action)
		}
		if err := s.Refusal(); (err != nil) != c.readOnly {
			t.Errorf("%s: refused with %v", c.name, err)
		}
	}
	sameTime(t, "read-only from", StandingOf(Paying{Plan: Business, Debt: owed(-2 * day)}, now).ReadOnlyAt,
		now.Add((GraceDays-2)*day))
}

func TestRefusals(t *testing.T) {
	for state, said := range map[State]string{
		TrialEnded: "Your company's free trial has ended, so the account is read-only: shipments on the road carry on, " +
			"but booking or assigning shipments and adding drivers, vehicles or staff wait until an administrator " +
			"chooses a plan on the Billing page. Nothing has been deleted.",
		Ended: "Your company's subscription has ended, so the account is read-only: shipments on the road carry on, " +
			"but booking or assigning shipments and adding drivers, vehicles or staff wait until an administrator " +
			"chooses a plan on the Billing page. Nothing has been deleted.",
		ReadOnly: "Invoice INV-1 is unpaid, so your company's account is read-only: shipments on the road carry on, " +
			"but booking or assigning shipments and adding drivers, vehicles or staff wait until it is paid " +
			"on the Billing page.",
	} {
		refused(t, string(state), Standing{State: state, Debt: &Debt{Number: "INV-1"}}.Refusal(), "limit", said)
	}
}

// Whoever is signed in carries what their company's standing follows from.
func TestStandingFor(t *testing.T) {
	due := now.AddDate(0, 0, -20)
	p := &identity.Principal{TenantPlan: Business, DebtNumber: "INV-1", DebtDue: &due}
	if s := StandingFor(p, now); s.State != ReadOnly || s.Debt.Number != "INV-1" {
		t.Errorf("a debt: %+v", s)
	}
	p = &identity.Principal{TenantPlan: Business, SubscriptionEnds: &due}
	same(t, "an end", StandingFor(p, now).State, Ended)
	p = &identity.Principal{TenantPlan: Trial, TrialEnds: &due}
	same(t, "a trial", StandingFor(p, now).State, TrialEnded)
	same(t, "nothing owed", StandingFor(&identity.Principal{TenantPlan: Business}, now).State, Active)
}

func TestNoPlace(t *testing.T) {
	refused(t, "a full plan", paying().NoPlace(), "limit",
		"Your Business plan allows 50 active drivers. Deactivate one, or move to a bigger plan on the Billing page.")
}

func TestExtendTrial(t *testing.T) {
	a := trying()
	for _, days := range []int{0, -1, 91} {
		err := MoreDays(days)
		if e, ok := apperror.As(err); !ok || e.Field != "days" {
			t.Errorf("%d days: %v, want them refused", days, err)
		}
	}
	if err := errors.Join(MoreDays(1), MoreDays(90)); err != nil {
		t.Error(err)
	}
	got, err := a.ExtendTrial(90, now)
	if err != nil || !got.Equal(a.TrialEnds.AddDate(0, 0, 90)) {
		t.Errorf("one that runs is extended to %s, %v", got, err)
	}
	a.TrialEnds = new(now.AddDate(0, 0, -30))
	if got, err = a.ExtendTrial(1, now); err != nil || !got.Equal(now.AddDate(0, 0, 1)) {
		t.Errorf("one that has ended is extended to %s, %v, want from now", got, err)
	}
	_, err = paying().ExtendTrial(5, now)
	refused(t, "a company that pays", err, "conflict", "Abay Freight is not on a free trial.")
}
