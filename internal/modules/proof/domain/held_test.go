package domain

import (
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/text"
)

func TestWhyHeld(t *testing.T) {
	seen := map[string]bool{}
	for _, audience := range []string{text.Office, text.Driver} {
		for _, code := range HeldCodes {
			why := WhyHeld(audience, code)
			if why == "" || why == code || seen[why] {
				t.Errorf("to the %s, %s is %q", audience, code, why)
			}
			seen[why] = true
		}
		if got := WhyHeld(audience, "eaten"); got != WhyHeld(audience, HeldChanged) {
			t.Errorf("to the %s, a reason without words is %q", audience, got)
		}
	}
}

func TestHoldFor(t *testing.T) {
	driver, another := uuid.New(), uuid.New()
	for name, c := range map[string]struct {
		load Load
		want string
	}{
		"still theirs":                    {Load{Driver: &driver}, ""},
		"cancelled":                       {Load{Cancelled: true, Driver: &driver}, HeldCancelled},
		"cancelled and another's":         {Load{Cancelled: true, Driver: &another, Proved: true}, HeldCancelled},
		"another's":                       {Load{Driver: &another}, HeldReassigned},
		"another's, who has delivered it": {Load{Driver: &another, Proved: true}, HeldReassigned},
		"no one's":                        {Load{}, HeldUnassigned},
		"theirs, and proved":              {Load{Driver: &driver, Proved: true}, HeldDuplicate},
	} {
		if got := c.load.HoldFor(driver); got != c.want {
			t.Errorf("a load that is %s: held for %q, want %q", name, got, c.want)
		}
	}
}
