package domain

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/geo"
)

// SignUp is the form a company signs up with, as it was typed.
type SignUp struct {
	Company string
	City    string
	// Admin is whoever signs the company up. Their role isn't asked.
	Admin    Details
	Password string
	// Plan is the plan to pay for straight away, or empty to start with the
	// free trial, and Cycle how often.
	Plan  string
	Cycle string
}

// Plans are the plans a company can sign up to, which are billing's.
type Plans struct {
	// Trial is the free trial's code, for so many days and drivers.
	Trial        string
	TrialDays    int
	TrialDrivers int32
	// Offered are the codes of the plans there are to choose from, the trial
	// among them.
	Offered []string
	// Cycles are how often one can pay. The first is taken when none is chosen.
	Cycles []string
}

// NewCompany is a company that can be made.
type NewCompany struct {
	Name  string
	City  string
	Admin Contact
	Plan  string
	Cycle string
}

// homeTown is a company's town when it names none.
const homeTown = "Addis Ababa"

// Check tidies the form, or says what is wrong with each field.
func (s SignUp) Check(plans Plans) (NewCompany, error) {
	var bad apperror.Problems
	c := NewCompany{
		Name: strings.Join(strings.Fields(s.Company), " "), City: homeTown,
		Plan: cmp.Or(s.Plan, plans.Trial), Cycle: cmp.Or(s.Cycle, plans.Cycles[0]),
	}
	switch n := utf8.RuneCountInString(c.Name); {
	case n < 2:
		bad.Add("company", "Enter your company's name.")
	case n > maxName:
		bad.Add("company", "That name is too long.")
	}
	if strings.TrimSpace(s.City) != "" {
		if town, ok := geo.Lookup(s.City); ok {
			c.City = town.Name
		} else {
			bad.Add("city", "Pick your base town from the list.")
		}
	}
	c.Admin = s.Admin.check(&bad, true)
	if strings.TrimSpace(s.Admin.Email) == "" {
		bad.Add("email", "Enter your email address.")
	}
	if err := CheckPassword(s.Password); err != nil {
		bad.Add("password", err.Error())
	}
	if !slices.Contains(plans.Offered, c.Plan) {
		bad.Add("plan", "Choose the free trial or a plan.")
	}
	if !slices.Contains(plans.Cycles, c.Cycle) {
		bad.Add("cycle", "Choose monthly or annual billing.")
	}
	return c, bad.Err()
}
