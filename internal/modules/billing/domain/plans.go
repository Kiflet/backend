// Package domain is the billing module's rules: what the plans cost and allow, what a
// choice of plan comes to, when a period ends, what an invoice asks for, and when a company
// that hasn't paid can't take on new work. It knows nothing of the database, of a request or
// of a payment provider.
//
// Amounts are in santim, hundredths of a birr, and exclude VAT unless they say otherwise.
// The rules that count days take the time where the companies are: its location is theirs.
package domain

import "time"

// The plans. Each sets how many drivers can be active and how many texts a month are
// included; every plan has the whole product.
const (
	Trial      = "trial"
	Starter    = "starter"
	Business   = "business"
	Enterprise = "enterprise"
)

// How often a company is billed. A year costs ten months.
const (
	Monthly = "monthly"
	Annual  = "annual"
)

// Cycles are the ways to be billed.
var Cycles = []string{Monthly, Annual}

// The terms of every plan.
const (
	VATPercent = 15
	// yearCosts is how many months' price a year is.
	yearCosts = 10
	// ExtraText is the price of a text beyond the month's allowance. A paying company's
	// texts are never blocked by the allowance: a customer missing a delivery update costs
	// the company more than the text.
	ExtraText = 50
	// TextsPerHour and TrialTextsPerHour cap the texts, in SMS parts, that a company may
	// send in an hour, far above what dispatching needs, so that an account can't be used to
	// send spam at the platform's expense. A trial also stops at its plan's texts for the
	// whole trial.
	TextsPerHour      = 1000
	TrialTextsPerHour = 100
	// TrialDays is how long the free trial is.
	TrialDays = 14
	// DueDays is how long an invoice waits for payment. GraceDays later, an unpaid debt
	// makes the company read-only.
	DueDays   = 7
	GraceDays = 7
)

// Plan is what a company can pay for.
type Plan struct {
	Code string
	Name string
	// Drivers is how many can be active.
	Drivers int32
	// Texts are how many a calendar month are covered by the price.
	Texts int32
	// Monthly is the list price: zero for the trial, and for Enterprise, which is priced
	// for each company.
	Monthly int64
	// SelfServe plans can be chosen and paid for on the billing page.
	SelfServe bool
}

// Plans in ascending order. A trial has the Starter plan's limits.
var Plans = []Plan{
	{Code: Trial, Name: "Free trial", Drivers: 10, Texts: 500},
	{Code: Starter, Name: "Starter", Drivers: 10, Texts: 500, Monthly: 250_000, SelfServe: true},
	{Code: Business, Name: "Business", Drivers: 50, Texts: 3000, Monthly: 900_000, SelfServe: true},
	{Code: Enterprise, Name: "Enterprise", Drivers: 500, Texts: 10000},
}

// PlanOf finds a plan, and says whether there is one.
func PlanOf(code string) (Plan, bool) {
	for _, p := range Plans {
		if p.Code == code {
			return p, true
		}
	}
	return Plan{}, false
}

// PlanName is what people call a plan.
func PlanName(code string) string {
	if p, ok := PlanOf(code); ok {
		return p.Name
	}
	return code
}

// AtSignUp are what a company can choose as it signs up: the free trial, and the plans
// that it can pay for by itself.
func AtSignUp() []Plan {
	var out []Plan
	for _, p := range Plans {
		if p.SelfServe || p.Code == Trial {
			out = append(out, p)
		}
	}
	return out
}

// PeriodPrice is the price of one period, given the monthly one.
func PeriodPrice(monthly int64, cycle string) int64 {
	if cycle == Annual {
		return monthly * yearCosts
	}
	return monthly
}

// Recurring is what a company brings in each month: a plan's list price, or the one offered
// for Enterprise, and a twelfth of a year's when it is billed annually.
func Recurring(plan, cycle string, offered *int64) int64 {
	const monthsInYear = 12
	p, _ := PlanOf(plan)
	monthly := p.Monthly
	if plan == Enterprise && offered != nil {
		monthly = *offered
	}
	if cycle == Annual {
		return monthly * yearCosts / monthsInYear
	}
	return monthly
}

// VAT is the tax on a subtotal, rounded to the santim.
func VAT(subtotal int64) int64 { return (subtotal*VATPercent + 50) / 100 }

// Prorate is the share of an amount for what remains, at now, of the period from start to
// end, rounded to the santim.
func Prorate(amount int64, start, end, now time.Time) int64 {
	// In seconds, the product stays well inside an int64 for any real price.
	whole, left := int64(end.Sub(start)/time.Second), int64(end.Sub(now)/time.Second)
	if whole <= 0 || left <= 0 {
		return 0
	}
	return (amount*min(left, whole) + whole/2) / whole
}
