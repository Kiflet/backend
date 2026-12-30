package app

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
)

// people are counted by the identity module (identity/app.Users).
type people interface {
	drivers
	CountStaff(ctx context.Context, conn database.Conn, tenantID uuid.UUID) (int64, error)
}

// vehicles are counted by the fleet module (fleet/app.Fleet).
type vehicles interface {
	CountInService(ctx context.Context, conn database.Conn, tenantID uuid.UUID) (int64, error)
}

// loads are counted by the shipments module (shipments/app.Service).
type loads interface {
	CountCreatedSince(ctx context.Context, conn database.Conn, p shipments.CreatedSince) (int64, error)
	CountDeliveredSince(ctx context.Context, conn database.Conn, p shipments.DeliveredSince) (int64, error)
}

// texts are counted by the notify module (notify/app.Texts).
type texts interface {
	PartsSentSince(ctx context.Context, conn database.Conn, tenantID uuid.UUID, since time.Time) (int64, error)
}

// Usage says how much a company uses of what its plan includes.
type Usage struct{ UsageDeps }

// UsageDeps are what Usage needs of the rest of the app.
type UsageDeps struct {
	DB       database.Conn
	People   people
	Vehicles vehicles
	Loads    loads
	Texts    texts
	// Today is the time where the companies are.
	Today func() time.Time
}

// NewUsage makes Usage.
func NewUsage(d UsageDeps) *Usage { return &Usage{d} }

// Used is what a company uses this calendar month.
type Used struct {
	Drivers   int64
	Vehicles  int64
	Staff     int64
	Booked    int64
	Delivered int64
	// Texts are those that count against the month's allowance (domain.Account.TextsSince).
	Texts int64
	// DriversAllowed and TextsAllowed are the plan's.
	DriversAllowed int32
	TextsAllowed   int32
}

// Of is what a company uses.
func (u *Usage) Of(ctx context.Context, company uuid.UUID) (Used, error) {
	a, err := read(ctx, u.DB, company)
	if err != nil {
		return Used{}, err
	}
	now := u.Today()
	month, texts := domain.MonthStart(now), a.TextsSince(now)
	out := Used{DriversAllowed: a.Drivers, TextsAllowed: a.MonthTexts}
	for _, one := range []struct {
		to    *int64
		count func() (int64, error)
	}{
		{&out.Drivers, func() (int64, error) { return u.People.CountDrivers(ctx, u.DB, company) }},
		{&out.Vehicles, func() (int64, error) { return u.Vehicles.CountInService(ctx, u.DB, company) }},
		{&out.Staff, func() (int64, error) { return u.People.CountStaff(ctx, u.DB, company) }},
		{&out.Booked, func() (int64, error) {
			return u.Loads.CountCreatedSince(ctx, u.DB, shipments.CreatedSince{TenantID: company, CreatedAt: month})
		}},
		{&out.Delivered, func() (int64, error) {
			return u.Loads.CountDeliveredSince(ctx, u.DB, shipments.DeliveredSince{
				TenantID: company, ActualDelivery: &month,
			})
		}},
		{&out.Texts, func() (int64, error) { return u.Texts.PartsSentSince(ctx, u.DB, company, texts) }},
	} {
		if *one.to, err = one.count(); err != nil {
			return Used{}, wrap(err, "what a company uses")
		}
	}
	return out, nil
}
