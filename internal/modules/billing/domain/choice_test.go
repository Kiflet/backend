package domain

import (
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/apperror"
)

func at(a Account) Situation { return Situation{Account: a, ActiveDrivers: 5, Now: now} }

// choose is a choice that must be allowed.
func choose(t *testing.T, s Situation, plan, cycle string) Outcome {
	t.Helper()
	o, err := s.Choose(Choice{Plan: plan, Cycle: cycle})
	if err != nil {
		t.Fatalf("choosing %s, billed %s: %v", plan, cycle, err)
	}
	return o
}

func TestSubscribe(t *testing.T) {
	s := at(trying())
	o := choose(t, s, Business, Monthly)
	if o.Change != Subscribe || !o.Lapse || o.Save != nil || o.Waiting != nil || o.Message != "" {
		t.Errorf("a first plan: %+v", o)
	}
	d := o.Issue
	if d.Kind != ForPlan || d.Plan != Business || d.Cycle != Monthly || d.Period != nil ||
		!d.Due.Equal(now.AddDate(0, 0, 7)) {
		t.Errorf("its invoice: %+v", d)
	}
	same(t, "what it charges", d.Lines[0],
		Line{Description: "Business plan, billed monthly: one month from payment", Quantity: 1, Unit: 900_000, Amount: 900_000})
	same(t, "what it says", d.Intro, "Thank you for choosing the Business plan. It starts as soon as this invoice is "+
		"paid, and not before your free trial ends on 16 Dec 2026.")

	yearly := choose(t, s, Starter, Annual).Issue
	same(t, "a year", yearly.Lines[0], Line{
		Description: "Starter plan, billed annually: one year from payment (12 months for the price of 10)",
		Quantity:    1, Unit: 2_500_000, Amount: 2_500_000,
	})

	s.Account.TrialEnds = new(now.Add(-time.Hour))
	same(t, "after the trial", choose(t, s, Business, Monthly).Issue.Intro,
		"Thank you for choosing the Business plan. It starts as soon as this invoice is paid.")
}

// Choosing the same again shows the invoice that waits; anything else replaces it.
func TestSubscribeAgain(t *testing.T) {
	s := at(trying())
	s.Open = &Invoice{Kind: ForPlan, Plan: Business, Cycle: Monthly}
	if o := choose(t, s, Business, Monthly); o.Change != "" || o.Waiting != s.Open || o.Lapse || o.Issue != nil {
		t.Errorf("the same choice: %+v", o)
	}
	for _, c := range []Choice{{Business, Annual}, {Starter, Monthly}} {
		if o := choose(t, s, c.Plan, c.Cycle); o.Waiting != nil || !o.Lapse || o.Issue == nil {
			t.Errorf("another, %v: %+v", c, o)
		}
	}
}

// A subscription that has ended starts again, whatever is still owed.
func TestSubscribeAfterTheEnd(t *testing.T) {
	a := paying()
	a.StoppedAt, a.PeriodEnd = new(day(2026, time.December, 1)), new(day(2026, time.December, 5))
	s := at(a)
	s.Debt = &Debt{Number: "INV-1"}
	if o := choose(t, s, Business, Monthly); o.Change != Subscribe || o.Issue == nil {
		t.Errorf("the plan it had: %+v", o)
	}
}

func TestUpgrade(t *testing.T) {
	a := paying()
	a.Plan, a.Drivers, a.Texts, a.NextPlan = Starter, 10, 500, new(Starter)
	o := choose(t, at(a), Business, Monthly)
	if o.Change != Upgrade || !o.Lapse || o.Save.Plan != Starter || o.Save.NextPlan != nil {
		t.Errorf("an upgrade waits to be paid: %+v", o)
	}
	d := o.Issue
	// Two thirds of the period are left, of a difference of 6,500 birr.
	same(t, "what it charges", d.Lines[0], Line{
		Description: "Upgrade from Starter to Business for the rest of the period, 11 Dec 2026 to 31 Dec 2026",
		Quantity:    1, Unit: 433_333, Amount: 433_333,
	})
	if d.Kind != ForUpgrade || !d.Period.Start.Equal(now) || !d.Period.End.Equal(*a.PeriodEnd) ||
		!d.Due.Equal(now.AddDate(0, 0, 7)) {
		t.Errorf("its invoice: %+v", d)
	}
	same(t, "what it says", d.Intro, "Your upgrade to the Business plan applies as soon as this invoice is paid.")

	s := at(a)
	s.Open = &Invoice{Kind: ForUpgrade, Plan: Business}
	if o := choose(t, s, Business, Annual); o.Change != "" || o.Waiting != s.Open || *o.Save.NextCycle != Annual {
		t.Errorf("the same upgrade again, billed another way later: %+v", o)
	}

	// Near the end of the period, the invoice lapses with it.
	s = at(a)
	s.Now = a.PeriodEnd.AddDate(0, 0, -2)
	if d := choose(t, s, Business, Monthly).Issue; !d.Due.Equal(*a.PeriodEnd) {
		t.Errorf("due %s", d.Due)
	}
	// One that hasn't begun yet, as after a trial, is paid for whole.
	s.Now = a.PeriodStart.AddDate(0, 0, -3)
	if d := choose(t, s, Business, Monthly).Issue; !d.Period.Start.Equal(*a.PeriodStart) || d.Lines[0].Amount != 650_000 {
		t.Errorf("before the period: %+v", d)
	}
	// With nothing left to pay for, it happens now.
	s.Now = *a.PeriodEnd
	if o := choose(t, s, Business, Monthly); o.Issue != nil || o.Save.Plan != Business || o.Save.Drivers != 50 ||
		o.Message != "You're now on the Business plan." {
		t.Errorf("at the end: %+v", o)
	}
}

func TestDowngrade(t *testing.T) {
	o := choose(t, at(paying()), Starter, Annual)
	if o.Change != Downgrade || !o.Lapse || o.Issue != nil || *o.Save.NextPlan != Starter ||
		*o.Save.NextCycle != Annual || o.Save.Plan != Business || o.From.Plan.Code != Business || o.To.Plan.Code != Starter {
		t.Errorf("a downgrade waits for the end: %+v", o)
	}
	same(t, "what it says", o.Message, "Your plan changes to Starter on 31 Dec 2026. Until then, nothing changes.")
}

func TestSwitch(t *testing.T) {
	a := paying()
	a.Offer = &Offer{Monthly: 900_000, Drivers: new(int32(80)), Texts: new(int32(4000))}
	o := choose(t, at(a), Enterprise, Monthly)
	if o.Change != Switch || !o.Lapse || o.Issue != nil || o.Save.Plan != Enterprise || o.Save.Drivers != 80 ||
		o.Save.Texts != 4000 || o.Message != "You're now on the Enterprise plan." {
		t.Errorf("a plan at the same price: %+v", o)
	}
}

func TestKeep(t *testing.T) {
	a := paying()
	o := choose(t, at(a), Business, Annual)
	if o.Change != Keep || o.Lapse || *o.Save.NextCycle != Annual ||
		o.Message != "From 31 Dec 2026 you'll be billed annually." {
		t.Errorf("another cycle: %+v", o)
	}
	a.NextPlan = new(Starter)
	s := at(a)
	s.Open = &Invoice{Kind: ForUpgrade, Plan: Enterprise}
	s.Debt = &Debt{Number: "INV-1"} // which only a new plan waits for
	s.ActiveDrivers = 60            // as does having fewer drivers
	o = choose(t, s, Business, Monthly)
	if !o.Lapse || o.Save.NextPlan != nil || o.Message != "You'll stay on the Business plan, billed monthly." {
		t.Errorf("taking back a change: %+v", o)
	}
	a.NextPlan, a.Cycle, a.NextCycle = nil, Annual, new(Monthly)
	same(t, "taking back a cycle", choose(t, at(a), Business, Annual).Message,
		"You'll stay on the Business plan, billed annually.")
	_, err := at(paying()).Choose(Choice{Business, Monthly})
	refused(t, "nothing to change", err, "invalid", "You're already on this plan.")
}

func TestChoicesRefused(t *testing.T) {
	stopped := paying()
	stopped.StoppedAt = &now
	owing, full, lost := at(paying()), at(trying()), at(paying())
	owing.Debt = &Debt{Number: "INV-9"}
	full.ActiveDrivers = 12
	lost.Account.Plan = Enterprise // whose offer was withdrawn
	for _, c := range []struct {
		name     string
		in       Situation
		choice   Choice
		as, said string
	}{
		{"no such cycle", at(trying()), Choice{Business, "weekly"}, "invalid", "Choose monthly or annual billing."},
		{"the trial", at(trying()), Choice{Trial, Monthly}, "invalid", "Choose a plan."},
		{"no such plan", at(trying()), Choice{"gold", Monthly}, "invalid", "Choose a plan."},
		{
			"Enterprise without an offer", at(trying()), Choice{Enterprise, Monthly}, "invalid",
			"Enterprise is priced for each company. Ask for an offer on the Help page.",
		},
		{
			"renewal is off", at(stopped), Choice{Starter, Monthly}, "conflict",
			"Your plan ends on 31 Dec 2026 and won't renew. Turn renewal back on first, then change your plan.",
		},
		{
			"too many drivers", full, Choice{Starter, Monthly}, "limit",
			"You have 12 active drivers and the Starter plan allows 10. Deactivate 2 first.",
		},
		{"a debt", owing, Choice{Starter, Monthly}, "conflict", "Pay invoice INV-9 first, then change your plan."},
		{
			"what it pays now isn't known", lost, Choice{Business, Monthly}, "invalid",
			"Enterprise is priced for each company. Ask for an offer on the Help page.",
		},
	} {
		_, err := c.in.Choose(c.choice)
		refused(t, c.name, err, c.as, c.said)
	}
}

func TestOffers(t *testing.T) {
	type shown struct {
		plan          string
		current, next bool
		change        Change
		blocked       string
	}
	look := func(s Situation) []shown {
		var out []shown
		for _, o := range s.Offers() {
			out = append(out, shown{o.Plan.Code, o.Current, o.Next, o.Change, o.Blocked})
		}
		return out
	}
	stopped := paying()
	stopped.StoppedAt = &now
	owing, crowded, next, offered := at(paying()), at(trying()), at(paying()), at(paying())
	owing.Debt = &Debt{Number: "INV-9"}
	crowded.ActiveDrivers = 12
	next.Account.NextPlan, next.Debt = new(Starter), &Debt{Number: "INV-9"}
	offered.Account.Offer = &Offer{Monthly: 5_000_000, Drivers: new(int32(200))}
	for _, c := range []struct {
		name string
		in   Situation
		want [3]shown
	}{
		{"on a trial", at(trying()), [3]shown{
			{plan: Starter, change: Subscribe}, {plan: Business, change: Subscribe}, {plan: Enterprise},
		}},
		{"paying", at(paying()), [3]shown{
			{plan: Starter, change: Downgrade}, {plan: Business, current: true}, {plan: Enterprise},
		}},
		{"offered Enterprise", offered, [3]shown{
			{plan: Starter, change: Downgrade}, {plan: Business, current: true}, {plan: Enterprise, change: Upgrade},
		}},
		{"with renewal off", at(stopped), [3]shown{
			{plan: Starter, change: Downgrade, blocked: "Turn renewal back on first."},
			{plan: Business, current: true}, {plan: Enterprise},
		}},
		{"with a debt", owing, [3]shown{
			{plan: Starter, change: Downgrade, blocked: "Pay invoice INV-9 first."},
			{plan: Business, current: true}, {plan: Enterprise},
		}},
		{"which it changes to already", next, [3]shown{
			{plan: Starter, next: true, change: Downgrade}, {plan: Business, current: true}, {plan: Enterprise},
		}},
		{"with too many drivers", crowded, [3]shown{
			{
				plan: Starter, change: Subscribe,
				blocked: "You have 12 active drivers; this plan allows 10. Deactivate some first.",
			},
			{plan: Business, change: Subscribe}, {plan: Enterprise},
		}},
	} {
		if got := look(c.in); len(got) != 3 || [3]shown(got) != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
	e := offered.Offers()[2]
	if e.Drivers() != 200 || e.Texts() != 10_000 || e.Terms.Monthly != 5_000_000 {
		t.Errorf("Enterprise as offered: %d drivers, %d texts, %+v", e.Drivers(), e.Texts(), e.Terms)
	}
	if e = at(paying()).Offers()[2]; e.Drivers() != 500 || e.Texts() != 10_000 || e.Terms != nil {
		t.Errorf("Enterprise without an offer: %d drivers, %d texts, %+v", e.Drivers(), e.Texts(), e.Terms)
	}
	same(t, "a plan at the same price", at(paying()).changeTo(Terms{Monthly: 900_000}), Switch)
	lost := at(paying())
	lost.Account.Plan = Enterprise
	same(t, "from terms that were withdrawn", lost.changeTo(Terms{Monthly: 1}), Upgrade)
}

func TestNewOffer(t *testing.T) {
	o, err := NewOffer(5_000_000, 200, 0)
	if err != nil || o.Monthly != 5_000_000 || *o.Drivers != 200 || *o.Texts != 0 {
		t.Errorf("an offer: %+v, %v", o, err)
	}
	for _, c := range []struct {
		monthly        int64
		drivers, texts int
		field, said    string
	}{
		{0, 200, 100, "monthly_santim", "Enter a monthly price in whole birr."},
		{-100, 200, 100, "monthly_santim", "Enter a monthly price in whole birr."},
		{150, 200, 100, "monthly_santim", "Enter a monthly price in whole birr."},
		{1_000_000_100, 200, 100, "monthly_santim", "Enter a monthly price in birr."},
		{100, 0, 100, "drivers", "Allow between 1 and 10,000 drivers."},
		{100, 10_001, 100, "drivers", "Allow between 1 and 10,000 drivers."},
		{100, 1, -1, "texts", "Include between 0 and 1,000,000 texts a month."},
		{100, 1, 1_000_001, "texts", "Include between 0 and 1,000,000 texts a month."},
	} {
		_, err := NewOffer(c.monthly, c.drivers, c.texts)
		if e, ok := apperror.As(err); !ok || e.Field != c.field || e.Message != c.said {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

func TestOffered(t *testing.T) {
	terms := Offer{Monthly: 5_000_000, Drivers: new(int32(200)), Texts: new(int32(4000))}
	a, sub := paying().Offered(terms)
	if sub != nil || *a.Offer != terms || a.Drivers != 50 {
		t.Errorf("before it takes them up: %+v, %+v", a, sub)
	}
	a = paying()
	a.Plan = Enterprise
	if a, sub = a.Offered(terms); sub == nil || sub.Drivers != 200 || sub.Texts != 4000 || a.Drivers != 200 {
		t.Errorf("once it has: %+v, %+v", a, sub)
	}
}
