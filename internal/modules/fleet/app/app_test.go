package app

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// What these use cases store is tested on Postgres, through the API
// (tests/integration). Here is what they refuse before they ask it anything:
// none is given a database, so one that asked would panic.

// TestOnlyWhoManagesTheFleet: a dispatcher and a driver change nothing.
func TestOnlyWhoManagesTheFleet(t *testing.T) {
	vehicles, papers, drivers := NewVehicles(VehiclesDeps{}), NewPapers(PapersDeps{}), NewDrivers(DriversDeps{})
	for _, role := range []string{"dispatcher", "driver", ""} {
		by := identity.Actor{Role: role, TenantID: uuid.New()}
		for name, do := range map[string]func() error{
			"create": func() error {
				_, err := vehicles.Create(t.Context(), by, domain.Details{Plate: "3-A1 AA"})
				return err
			},
			"update": func() error {
				return vehicles.Update(t.Context(), by, VehicleChange{ID: uuid.New(), Apply: func(*domain.Details) {}})
			},
			"remind": func() error { return papers.RemindDriver(t.Context(), by, uuid.New()) },
			"add a driver": func() error {
				_, err := drivers.Add(t.Context(), by, DriverDetails{})
				return err
			},
			"change a driver":     func() error { return drivers.Change(t.Context(), by, DriverChange{}) },
			"deactivate a driver": func() error { return drivers.SetActive(t.Context(), by, uuid.New(), false) },
		} {
			if err := do(); !errors.Is(err, identity.ErrNotAllowed) {
				t.Errorf("%s as %q: %v, want %v", name, role, err, identity.ErrNotAllowed)
			}
		}
	}
}

// inDebt is the standing of a company that hasn't paid.
type inDebt struct{ err error }

func (s inDebt) RequireWritable(context.Context, database.Conn, uuid.UUID) error { return s.err }

func TestCreateRefuses(t *testing.T) {
	owes := errors.New("the account is read-only")
	vehicles := NewVehicles(VehiclesDeps{Standing: inDebt{owes}})
	by := identity.Actor{Role: "admin", TenantID: uuid.New()}

	if _, err := vehicles.Create(t.Context(), by, domain.Details{Plate: "3-A1 AA"}); !errors.Is(err, owes) {
		t.Errorf("a company in debt: %v, want %v", err, owes)
	}
	// What is wrong with the vehicle is said first.
	_, err := vehicles.Create(t.Context(), by, domain.Details{})
	if e, ok := apperror.As(err); !ok || e.Field != "plate" {
		t.Errorf("no plate: %v", err)
	}
}

func TestPlateTaken(t *testing.T) {
	if e, ok := apperror.As(plateTaken(&pgconn.PgError{Code: uniqueViolation})); !ok || e.Field != "plate" {
		t.Errorf("a second of the same plate: %v", e)
	}
	other := errors.New("connection refused")
	if err := plateTaken(other); !errors.Is(err, other) {
		t.Errorf("anything else stays as it is: %v", err)
	}
}

func TestRenewalText(t *testing.T) {
	for state, want := range map[domain.PaperState]string{
		domain.PaperDue:    "Abay: your driving licence runs out on 2 Dec 2026. Please renew it and show the office the new one.",
		domain.PaperLapsed: "Abay: your driving licence ran out on 2 Dec 2026. Please renew it and show the office the new one.",
	} {
		if got := renewalText("Abay", state, "2 Dec 2026"); got != want {
			t.Errorf("%s: %q, want %q", state, got, want)
		}
	}
}
