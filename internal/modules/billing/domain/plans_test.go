package domain

import (
	"testing"
	"time"
)

func TestPeriodPrice(t *testing.T) {
	same(t, "a month", PeriodPrice(250_000, Monthly), 250_000)
	same(t, "a year, which costs ten months", PeriodPrice(250_000, Annual), 2_500_000)
}

func TestRecurring(t *testing.T) {
	for _, c := range []struct {
		name        string
		plan, cycle string
		offered     *int64
		want        int64
	}{
		{"a plan by the month", Starter, Monthly, nil, 250_000},
		{"by the year", Business, Annual, nil, 750_000},
		{"Enterprise, as offered", Enterprise, Monthly, new(int64(5_000_000)), 5_000_000},
		{"Enterprise by the year", Enterprise, Annual, new(int64(6_000_000)), 5_000_000},
		{"an offer that wasn't taken up", Starter, Monthly, new(int64(5_000_000)), 250_000},
		{"a plan no longer sold", "legacy", Monthly, nil, 0},
	} {
		same(t, c.name, Recurring(c.plan, c.cycle, c.offered), c.want)
	}
}

func TestPlanNames(t *testing.T) {
	same(t, "a plan", PlanName(Business), "Business")
	same(t, "one no longer sold, which keeps its code", PlanName("legacy"), "legacy")
	var codes []string
	for _, p := range AtSignUp() {
		codes = append(codes, p.Code)
	}
	if len(codes) != 3 || codes[0] != Trial || codes[1] != Starter || codes[2] != Business {
		t.Errorf("at sign-up: %v, want the trial and the plans that a company can pay for by itself", codes)
	}
}

func TestVAT(t *testing.T) {
	for subtotal, want := range map[int64]int64{
		0:         0,
		250_000:   37_500,
		50:        8,       // 7.5 rounds up
		3:         0,       // 0.45 rounds down
		1_234_567: 185_185, // 185,185.05
	} {
		same(t, "the VAT on "+Money(subtotal), VAT(subtotal), want)
	}
}

func TestProrate(t *testing.T) {
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 30)
	for _, c := range []struct {
		name string
		now  time.Time
		want int64
	}{
		{"before the period", start.Add(-48 * time.Hour), 650_000},
		{"at its start", start, 650_000},
		{"a third in", start.AddDate(0, 0, 10), 433_333},
		{"half way", start.AddDate(0, 0, 15), 325_000},
		{"its last day", end.Add(-24 * time.Hour), 21_667},
		{"at its end", end, 0},
		{"after it", end.Add(time.Hour), 0},
	} {
		same(t, c.name, Prorate(650_000, start, end, c.now), c.want)
	}
	same(t, "a period that is over before it starts", Prorate(650_000, end, start, start), 0)
}
