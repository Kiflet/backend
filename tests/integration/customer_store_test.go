//go:build integration

package integration

import (
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments"
	shipmentsapp "github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/platform/events"
)

// TestAnswersOfAnotherCompany (FR-038): what a receiver answers is written on the
// load of the company that it was found with, and on no other's, whose IDs change
// nothing. The connection is one that sees every company's rows.
func TestAnswersOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	ours, theirs := e.company("Asking Answers"), e.company("Asked Answers")
	us, them := uuid.MustParse(ours.tenant()), uuid.MustParse(theirs.tenant())
	id, _ := theirs.book("Addis Ababa", "Adama", "")
	load := uuid.MustParse(id)
	loads := shipmentsapp.New(events.New(false, time.Now, slog.New(slog.DiscardHandler)))
	kept := func() string {
		return scalar[string](t, `SELECT concat_ws(' ', customer_confirmed_at IS NOT NULL, customer_feedback) FROM shipments WHERE id = $1`, load)
	}
	report := func(company uuid.UUID) error {
		_, err := loads.SetCustomerFeedback(t.Context(), pool, shipments.CustomerFeedback{TenantID: company, ID: load, Feedback: new("Two bags torn")})
		return err
	}
	confirm := func(company uuid.UUID) error {
		_, err := loads.SetCustomerConfirmation(t.Context(), pool, shipments.CustomerConfirmation{TenantID: company, ID: load})
		return err
	}
	for _, c := range []struct {
		what   string
		answer func(company uuid.UUID) error
		before string
		after  string
	}{
		{"a problem", report, "f", "f Two bags torn"},
		{"a confirmation", confirm, "f Two bags torn", "t Two bags torn"},
	} {
		if err := c.answer(us); !errors.Is(err, shipments.ErrNoShipment) || kept() != c.before {
			t.Errorf("%s, as if it were ours: %v, and it has %q", c.what, err, kept())
		}
		if err := c.answer(them); err != nil || kept() != c.after {
			t.Errorf("%s, by themselves: %v, and it has %q", c.what, err, kept())
		}
	}
}
