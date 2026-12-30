package domain

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/apperror"
)

var (
	addis = time.FixedZone("EAT", 3*60*60)
	// now is a third of the way through paying's period.
	now  = day(2026, time.December, 11)
	kind = map[string]apperror.Kind{
		"invalid": apperror.KindInvalid, "conflict": apperror.KindConflict, "limit": apperror.KindLimit,
	}
)

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 9, 30, 0, 0, addis) }

// paying is a company on the Business plan, billed monthly, whose period is December.
func paying() Account {
	return Account{
		ID: uuid.New(), Name: "Abay Freight", Active: true, CreatedAt: day(2026, time.October, 1),
		Subscription: Subscription{
			Plan: Business, Cycle: Monthly, Drivers: 50, Texts: 3000,
			PeriodStart: new(day(2026, time.December, 1)), PeriodEnd: new(day(2026, time.December, 31)),
			SubscribedAt: new(day(2026, time.November, 1)), BillingDay: new(int32(31)),
		},
		TextsBilledTo: new(StoredDay(day(2026, time.December, 1))), MonthTexts: 3000,
	}
}

// trying is a company on its trial, which ends in five days.
func trying() Account {
	return Account{
		ID: uuid.New(), Name: "Awash Movers", Active: true, CreatedAt: day(2026, time.December, 2),
		TrialEnds:    new(now.AddDate(0, 0, 5)),
		Subscription: Subscription{Plan: Trial, Cycle: Monthly, Drivers: 10, Texts: 500},
	}
}

// refused checks that err is refused as a kind, saying so.
func refused(t *testing.T, name string, err error, as, said string) {
	t.Helper()
	e, ok := apperror.As(err)
	if !ok || e.Kind != kind[as] || e.Message != said {
		t.Errorf("%s: %v, want it refused as %s: %q", name, err, as, said)
	}
}

func same[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
}

func sameTime(t *testing.T, what string, got *time.Time, want time.Time) {
	t.Helper()
	if got == nil || !got.Equal(want) {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
}
