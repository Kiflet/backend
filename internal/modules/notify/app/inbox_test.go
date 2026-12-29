package app

import (
	"errors"
	"fmt"
	"testing"

	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// TestOutcomeOf: what the office and the driver read of a report. The rest of
// the inbox is tested through the API (tests/integration).
func TestOutcomeOf(t *testing.T) {
	const load = "ET-20261028-7K3M9QX2PA"
	for name, tt := range map[string]struct {
		err  error
		want notify.Handled
		ok   bool
	}{
		"recorded": {nil, notify.Handled{
			Outcome: "recorded", Detail: "Arrived recorded on " + load + ".", Reply: "X2PA: Arrived recorded. Thank you.",
		}, true},
		"so already": {fmt.Errorf("move: %w", shipments.ErrSameStatus), notify.Handled{
			Outcome: "unchanged", Detail: load + " was already arrived.", Reply: "X2PA is already Arrived.",
		}, true},
		"refused": {apperror.Conflict("Set off first."), notify.Handled{
			Outcome: "refused", Detail: "Not applied to " + load + ": Set off first.", Reply: "X2PA: Set off first.",
		}, true},
		"a fault of ours": {errors.New("connection refused"), notify.Handled{}, false},
	} {
		if got, ok := outcomeOf(tt.err, load, shipments.StatusArrived); got != tt.want || ok != tt.ok {
			t.Errorf("%s: %+v, %v; want %+v, %v", name, got, ok, tt.want, tt.ok)
		}
	}
}

func TestCut(t *testing.T) {
	for in, want := range map[string]string{"": "", "abc": "abc", "abcd": "abc", "ሀሁ": "ሀሁ", "ሀሁሂሃ": "ሀሁሂ"} {
		if got := cut(in, 3); got != want {
			t.Errorf("cut(%q, 3) = %q, want %q", in, got, want)
		}
	}
}
