package proof

import (
	"testing"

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
