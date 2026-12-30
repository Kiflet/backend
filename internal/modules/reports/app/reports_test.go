package app

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/reports/domain"
	"github.com/kiflet/backend/internal/modules/reports/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/database/databasetest"
)

var (
	addis   = time.FixedZone("EAT", 3*60*60)
	now     = time.Date(2026, 12, 30, 9, 30, 0, 0, addis)
	company = uuid.New()
	abebe   = uuid.New()
	errDown = errors.New("the connection was lost")
)

// names are the fleet module's: one driver, or an error.
type names struct{ err error }

func (n names) DriverNames(_ context.Context, _ database.Conn, tenantID uuid.UUID) ([]fleet.DriverName, error) {
	if tenantID != company {
		return nil, errors.New("another company's")
	}
	return []fleet.DriverName{{ID: abebe, Name: "Abebe", Active: true}}, n.err
}

// delivered plays a company with a delivery on 29 December.
func delivered() *databasetest.Postgres {
	p := databasetest.New()
	p.Finds["Summary"] = []any{store.SummaryRow{
		Created: 4, Delivered: 3, OnTime: 2, WithEta: 3, AvgTransitHours: 4, Issues: 1, Cancelled: 5, WithPod: 6,
	}}
	p.Finds["DeliveriesPerDay"] = []any{
		store.DeliveriesPerDayRow{Day: time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC), Delivered: 3, OnTime: 2},
	}
	p.Finds["ListDrivers"] = []any{store.ListDriversRow{
		DriverID: abebe, DriverName: "Abebe", Delivered: 3, OnTime: 2, WithEta: 3, AvgTransitHours: 4, Issues: 1,
	}}
	p.Finds["ListRoutes"] = []any{store.ListRoutesRow{
		OriginCity: "Adama", DestinationCity: "Hawassa", Delivered: 3, OnTime: 2, WithEta: 3, AvgTransitHours: 4,
	}}
	p.Finds["ListCustomers"] = []any{store.ListCustomersRow{
		CustomerName: "Hana", CustomerPhone: "0911223344", Shipments: 4, Delivered: 3, LastShipmentAt: now.UTC(),
	}}
	p.Finds["ListCancellations"] = []any{store.ListCancellationsRow{Reason: "customer_request", Total: 5, OnRoad: 1}}
	return p
}

func build(t *testing.T, p *databasetest.Postgres, n names, asked Asked) (Page, error) {
	t.Helper()
	return NewReports(p, n, func() time.Time { return now }).Build(t.Context(), company, asked)
}

func TestBuild(t *testing.T) {
	p := delivered()
	got, err := build(t, p, names{}, Asked{
		From: "2026-12-28", To: "2026-12-30", DriverID: abebe, Origin: "nazret", Destination: "Hawassa",
	})
	if err != nil {
		t.Fatal(err)
	}
	from, until := time.Date(2026, 12, 28, 0, 0, 0, 0, addis), time.Date(2026, 12, 31, 0, 0, 0, 0, addis)
	trips := domain.Trips{Delivered: 3, WithDueTime: 3, OnTime: 2, Hours: 4}
	want := domain.Report{
		Filter: domain.Filter{
			Period: domain.Period{From: from, Until: until}, DriverID: abebe, Origin: "Adama", Destination: "Hawassa",
		},
		Summary: domain.Summary{Trips: trips, Booked: 4, WithProof: 6, Issues: 1, Cancelled: 5},
		Days: []domain.Column{
			{Start: from}, {Start: from.AddDate(0, 0, 1), Delivered: 3, OnTime: 2}, {Start: from.AddDate(0, 0, 2)},
		},
		Drivers:       []domain.Driver{{Trips: trips, ID: abebe, Name: "Abebe", Issues: 1}},
		Routes:        []domain.Route{{Trips: trips, Origin: "Adama", Destination: "Hawassa"}},
		Customers:     []domain.Customer{{Name: "Hana", Phone: "0911223344", Booked: 4, Delivered: 3, LastBooked: now}},
		Cancellations: []domain.Cancellation{{Reason: "customer_request", Loads: 5, OnRoad: 1}},
	}
	if !reflect.DeepEqual(got.Report, want) {
		t.Errorf("the report:\n%+v\nwant\n%+v", got.Report, want)
	}
	if len(got.Choices) != 1 || len(got.Presets) != 6 {
		t.Errorf("to choose from: %+v, %+v", got.Choices, got.Presets)
	}

	// Every query is asked of the same loads.
	of := store.SummaryParams{
		TenantID: company, DateFrom: from, DateTo: until, DriverID: &abebe, Origin: new("Adama"), Destination: new("Hawassa"),
	}
	for name, asked := range map[string]store.SummaryParams{
		"Summary":           databasetest.Last[store.SummaryParams](t, p, "Summary"),
		"ListDrivers":       store.SummaryParams(databasetest.Last[store.ListDriversParams](t, p, "ListDrivers")),
		"ListRoutes":        store.SummaryParams(databasetest.Last[store.ListRoutesParams](t, p, "ListRoutes")),
		"ListCustomers":     store.SummaryParams(databasetest.Last[store.ListCustomersParams](t, p, "ListCustomers")),
		"ListCancellations": store.SummaryParams(databasetest.Last[store.ListCancellationsParams](t, p, "ListCancellations")),
	} {
		if !reflect.DeepEqual(asked, of) {
			t.Errorf("%s was asked of %+v, want %+v", name, asked, of)
		}
	}
	days := databasetest.Last[store.DeliveriesPerDayParams](t, p, "DeliveriesPerDay")
	if days.Tz != "EAT" || days.TenantID != company || !days.DateFrom.Equal(from) || !days.DateTo.Equal(until) ||
		*days.DriverID != abebe || *days.Origin != "Adama" || *days.Destination != "Hawassa" {
		t.Errorf("the days were asked of %+v", days)
	}
}

func TestBuildOfEveryone(t *testing.T) {
	p := delivered()
	got, err := build(t, p, names{}, Asked{})
	if err != nil || len(got.Days) != 30 {
		t.Fatalf("%d days, %v; want the last 30", len(got.Days), err)
	}
	if of := databasetest.Last[store.SummaryParams](t, p, "Summary"); of.DriverID != nil || of.Origin != nil || of.Destination != nil {
		t.Errorf("no filter, but asked of %+v", of)
	}
}

func TestBuildRefused(t *testing.T) {
	p := delivered()
	_, err := build(t, p, names{}, Asked{DriverID: uuid.New()})
	if refused, ok := apperror.As(err); !ok || refused.FieldMessages()["driver"] == "" || len(p.Ran) > 0 {
		t.Errorf("another company's driver: %v, and read %v", err, p.Ran)
	}
	if _, err := build(t, p, names{err: errDown}, Asked{}); !errors.Is(err, errDown) {
		t.Errorf("without the drivers: %v", err)
	}
	for _, query := range []string{
		"Summary", "DeliveriesPerDay", "ListDrivers", "ListRoutes", "ListCustomers", "ListCancellations",
	} {
		p := delivered()
		p.Fails[query] = errDown
		if _, err := build(t, p, names{}, Asked{}); !errors.Is(err, errDown) {
			t.Errorf("when %s fails: %v", query, err)
		}
	}
}
