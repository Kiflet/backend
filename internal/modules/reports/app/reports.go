// Package app is the reports module's use cases, on Postgres: they only read.
package app

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/reports/domain"
	"github.com/kiflet/backend/internal/modules/reports/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// readDB is database.Pool, as the reports read it.
type readDB interface {
	database.Conn
	FromCopy(ctx context.Context, read func(ctx context.Context) error) error
}

// drivers names the drivers of a company (fleet/app.Fleet).
type drivers interface {
	DriverNames(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]fleet.DriverName, error)
}

// Reports are how a company's deliveries went (FR-034).
type Reports struct {
	db      readDB
	drivers drivers
	today   func() time.Time
}

// NewReports makes Reports. today is the time where the companies are.
func NewReports(db readDB, d drivers, today func() time.Time) *Reports {
	return &Reports{db: db, drivers: d, today: today}
}

// Asked is what someone wants a report of, as they wrote it.
type Asked struct {
	// From and To are the first and the last day, as 2026-12-31 (domain.PeriodOf).
	From, To string
	// DriverID is zero for every driver.
	DriverID            uuid.UUID
	Origin, Destination string
}

// ErrNotYourDriver is a report asked of a driver who isn't the company's, or of no driver at all.
var ErrNotYourDriver = apperror.Invalid("driver", "Choose one of your drivers.")

// Page is a report, with what it can be narrowed to and the periods to offer.
type Page struct {
	domain.Report
	// Choices are the drivers of the company, those who left too.
	Choices []fleet.DriverName
	Presets []domain.Preset
}

// Build is a company's report, read from the copy of the database when there is one.
func (r *Reports) Build(ctx context.Context, tenantID uuid.UUID, asked Asked) (Page, error) {
	choices, err := r.drivers.DriverNames(ctx, r.db, tenantID)
	if err != nil {
		return Page{}, err
	}
	// A driver who isn't the company's is refused: a report of everyone's loads would pass for
	// theirs.
	isAsked := func(d fleet.DriverName) bool { return d.ID == asked.DriverID }
	if asked.DriverID != uuid.Nil && !slices.ContainsFunc(choices, isAsked) {
		return Page{}, ErrNotYourDriver
	}
	now := r.today()
	out := Page{Choices: choices, Presets: domain.Presets(now)}
	filter := domain.Filter{
		Period: domain.PeriodOf(asked.From, asked.To, now), DriverID: asked.DriverID,
		Origin: domain.Town(asked.Origin), Destination: domain.Town(asked.Destination),
	}
	err = r.db.FromCopy(ctx, func(ctx context.Context) (err error) {
		out.Report, err = r.read(ctx, tenantID, filter)
		return err
	})
	return out, err
}

// read asks every query of the same loads.
func (r *Reports) read(ctx context.Context, tenantID uuid.UUID, f domain.Filter) (domain.Report, error) {
	q, out := store.New(r.db), domain.Report{Filter: f}
	of := store.SummaryParams{
		TenantID: tenantID, DateFrom: f.From, DateTo: f.Until, DriverID: database.OrNull(f.DriverID),
		Origin: database.OrNull(f.Origin), Destination: database.OrNull(f.Destination),
	}
	summary, err := q.Summary(ctx, of)
	if err != nil {
		return out, fmt.Errorf("a report's summary: %w", err)
	}
	out.Summary = domain.Summary{
		Booked: summary.Created, WithProof: summary.WithPod, Issues: summary.Issues, Cancelled: summary.Cancelled,
		Trips: trips(summary.Delivered, summary.WithEta, summary.OnTime, summary.AvgTransitHours),
	}
	if out.Days, err = r.days(ctx, q, of); err != nil {
		return out, err
	}
	perDriver, err := q.ListDrivers(ctx, store.ListDriversParams(of))
	if err != nil {
		return out, fmt.Errorf("a report's drivers: %w", err)
	}
	for _, d := range perDriver {
		out.Drivers = append(out.Drivers, domain.Driver{
			ID: d.DriverID, Name: d.DriverName, Issues: d.Issues,
			Trips: trips(d.Delivered, d.WithEta, d.OnTime, d.AvgTransitHours),
		})
	}
	routes, err := q.ListRoutes(ctx, store.ListRoutesParams(of))
	if err != nil {
		return out, fmt.Errorf("a report's routes: %w", err)
	}
	for _, x := range routes {
		out.Routes = append(out.Routes, domain.Route{
			Origin: x.OriginCity, Destination: x.DestinationCity,
			Trips: trips(x.Delivered, x.WithEta, x.OnTime, x.AvgTransitHours),
		})
	}
	return r.readBooked(ctx, q, of, out)
}

// readBooked adds what is counted by booking and cancelling, not by delivery.
func (*Reports) readBooked(
	ctx context.Context, q *store.Queries, of store.SummaryParams, out domain.Report,
) (domain.Report, error) {
	customers, err := q.ListCustomers(ctx, store.ListCustomersParams(of))
	if err != nil {
		return out, fmt.Errorf("a report's customers: %w", err)
	}
	for _, c := range customers {
		out.Customers = append(out.Customers, domain.Customer{
			Name: c.CustomerName, Phone: c.CustomerPhone, Booked: c.Shipments, Delivered: c.Delivered,
			LastBooked: c.LastShipmentAt.In(of.DateFrom.Location()),
		})
	}
	cancelled, err := q.ListCancellations(ctx, store.ListCancellationsParams(of))
	if err != nil {
		return out, fmt.Errorf("a report's cancellations: %w", err)
	}
	for _, c := range cancelled {
		out.Cancellations = append(out.Cancellations, domain.Cancellation{
			Reason: c.Reason, Loads: c.Total, OnRoad: c.OnRoad,
		})
	}
	return out, nil
}

// days are the days of the chart, with those that nothing was delivered on, which Postgres
// has no row for.
func (*Reports) days(ctx context.Context, q *store.Queries, of store.SummaryParams) ([]domain.Column, error) {
	rows, err := q.DeliveriesPerDay(ctx, store.DeliveriesPerDayParams{
		Tz: of.DateFrom.Location().String(), TenantID: of.TenantID, DateFrom: of.DateFrom, DateTo: of.DateTo,
		DriverID: of.DriverID, Origin: of.Origin, Destination: of.Destination,
	})
	if err != nil {
		return nil, fmt.Errorf("a report's days: %w", err)
	}
	on := make(map[string]store.DeliveriesPerDayRow, len(rows))
	for _, row := range rows {
		on[row.Day.Format(time.DateOnly)] = row
	}
	var out []domain.Column
	for day := of.DateFrom; day.Before(of.DateTo); day = day.AddDate(0, 0, 1) {
		row := on[day.Format(time.DateOnly)]
		out = append(out, domain.Column{Start: day, Delivered: row.Delivered, OnTime: row.OnTime})
	}
	return out, nil
}

func trips(delivered, withDueTime, onTime int64, hours float64) domain.Trips {
	return domain.Trips{Delivered: delivered, WithDueTime: withDueTime, OnTime: onTime, Hours: hours}
}
