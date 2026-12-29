package domain

import (
	"maps"
	"strings"
	"testing"

	"github.com/kiflet/backend/internal/platform/apperror"
)

const (
	aName    = "Selam Tadesse"
	aPhone   = "0911234567" // as it is kept
	anEmail  = "selam@example.et"
	typedAs  = "+251 911 23 45 67"
	typedToo = " Selam@Example.et "
)

// faults are the fields that a refusal names.
func faults(err error) []string {
	e, ok := apperror.As(err)
	if !ok {
		return nil
	}
	if len(e.Fields) == 0 {
		return []string{e.Field}
	}
	var out []string
	for f := range maps.Keys(e.Fields) {
		out = append(out, f)
	}
	return out
}

// sameFaults says whether err names those fields, and no other.
func sameFaults(err error, want string) bool {
	got := faults(err)
	fields := strings.Fields(want)
	if len(got) != len(fields) {
		return false
	}
	for _, f := range fields {
		if !strings.Contains(" "+strings.Join(got, " ")+" ", " "+f+" ") {
			return false
		}
	}
	return true
}

// says is a contact in words, with - for what they haven't got.
func says(c Contact) string {
	out := c.Name
	for _, p := range []*string{c.Phone, c.Email} {
		if p == nil {
			out += " -"
		} else {
			out += " " + *p
		}
	}
	return out
}

func TestCheckDriver(t *testing.T) {
	for name, c := range map[string]struct {
		typed   Details
		is      string
		refused string
	}{
		"tidied":         {Details{Name: "  Selam   Tadesse ", Phone: typedAs, Email: typedToo}, aName + " " + aPhone + " " + anEmail, ""},
		"no email":       {Details{Name: aName, Phone: aPhone}, aName + " " + aPhone + " -", ""},
		"nothing at all": {Details{}, "", "full_name phone"},
		"no phone":       {Details{Name: aName, Email: anEmail}, "", "phone"},
		"a wrong phone":  {Details{Name: aName, Phone: "12"}, "", "phone"},
		"all wrong":      {Details{Name: " ", Phone: "12", Email: "selam"}, "", "full_name phone email"},
		"a long name":    {Details{Name: strings.Repeat("ሰ", 121), Phone: aPhone}, "", "full_name"},
		"as long as may be": {
			Details{Name: strings.Repeat("ሰ", 120), Phone: aPhone}, strings.Repeat("ሰ", 120) + " " + aPhone + " -", "",
		},
		"a name with the address": {Details{Name: aName, Phone: aPhone, Email: "Selam <selam@example.et>"}, "", "email"},
		"an address without a dot": {
			Details{Name: aName, Phone: aPhone, Email: "selam@example"}, "", "email",
		},
	} {
		got, err := c.typed.CheckDriver()
		if !sameFaults(err, c.refused) || err == nil && says(got) != c.is {
			t.Errorf("%s: %s, %v", name, says(got), err)
		}
	}
}

func TestCheckStaff(t *testing.T) {
	for name, c := range map[string]struct {
		typed   Details
		has     string
		refused string
	}{
		"by email":                  {Details{Name: aName, Email: anEmail, Role: RoleDispatcher}, "", ""},
		"by phone":                  {Details{Name: aName, Phone: aPhone, Role: RoleAdmin}, "", ""},
		"by neither":                {Details{Name: aName, Role: RoleFleetManager}, "", "email"},
		"a driver's role":           {Details{Name: aName, Email: anEmail, Role: RoleDriver}, "", "role"},
		"the operator's role":       {Details{Name: aName, Email: anEmail, Role: RolePlatformAdmin}, RoleAdmin, "role"},
		"the operator, as they are": {Details{Name: aName, Email: anEmail, Role: RolePlatformAdmin}, RolePlatformAdmin, ""},
		"someone new, and no role":  {Details{Name: aName, Email: anEmail}, "", "role"},
		"nothing at all":            {Details{}, RoleAdmin, "full_name email role"},
	} {
		if _, err := c.typed.CheckStaff(c.has); !sameFaults(err, c.refused) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSignInAs(t *testing.T) {
	for want, c := range map[string]Contact{
		anEmail: {Email: new(anEmail), Phone: new(aPhone)}, aPhone: {Phone: new(aPhone)}, "": {Name: aName},
	} {
		if got := c.SignInAs(); got != want {
			t.Errorf("%s signs in as %q, want %q", says(c), got, want)
		}
	}
}
