package domain

import (
	"strings"
	"testing"
)

var plans = Plans{
	Trial: "trial", TrialDays: 14, TrialDrivers: 10,
	Offered: []string{"trial", "starter"}, Cycles: []string{"monthly", "annual"},
}

func form(change func(*SignUp)) SignUp {
	f := SignUp{
		Company: "Gondar Express", Password: "correct-horse-1",
		Admin: Details{Name: aName, Phone: aPhone, Email: anEmail},
	}
	change(&f)
	return f
}

func TestSigningUp(t *testing.T) {
	for name, c := range map[string]struct {
		form SignUp
		// is the company, its town, plan and cycle.
		is      string
		refused string
	}{
		"as little as may be": {form(func(*SignUp) {}), "Gondar Express, Addis Ababa, trial, monthly", ""},
		"tidied": {
			form(func(f *SignUp) {
				f.Company, f.City, f.Plan, f.Cycle = "  Gondar   Express ", "gondar", "starter", "annual"
			}),
			"Gondar Express, Gondar, starter, annual", "",
		},
		"nothing at all":   {SignUp{}, "", "company full_name phone email password"},
		"a name too short": {form(func(f *SignUp) { f.Company = " G " }), "", "company"},
		"a name too long":  {form(func(f *SignUp) { f.Company = strings.Repeat("G", 121) }), "", "company"},
		"a town we don't know, a plan to ask for, a cycle there isn't": {
			form(func(f *SignUp) { f.City, f.Plan, f.Cycle = "Atlantis", "enterprise", "weekly" }), "", "city plan cycle",
		},
		"a short password": {form(func(f *SignUp) { f.Password = "short" }), "", "password"},
	} {
		got, err := c.form.Check(plans)
		if !sameFaults(err, c.refused) {
			t.Errorf("%s: %v", name, err)
		}
		if err != nil {
			continue
		}
		if is := strings.Join([]string{got.Name, got.City, got.Plan, got.Cycle}, ", "); is != c.is || says(got.Admin) != aName+" "+aPhone+" "+anEmail {
			t.Errorf("%s: %s, by %s", name, is, says(got.Admin))
		}
	}
}
