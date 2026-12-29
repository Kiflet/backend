package app

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/geo"
)

// Trip is where a load goes, and when it leaves.
type Trip struct {
	From, To domain.Location
	Leaves   time.Time
}

// Arrival is when a load is expected at the end of its trip: as the company's
// own trips on the route went, when there are enough of them, or else by the
// distance.
func (s Service) Arrival(
	ctx context.Context, conn database.Conn, tenantID uuid.UUID, t Trip,
) (time.Time, error) {
	hours, err := s.hoursTaken(ctx, conn, tenantID, t.From.Town, t.To.Town)
	if err != nil {
		return time.Time{}, err
	}
	return domain.Arrival(t.From, t.To, hours, t.Leaves), nil
}

// hoursTaken are how long the company's last trips between two towns took. There
// are none for a place that is in no town.
func (Service) hoursTaken(
	ctx context.Context, conn database.Conn, tenantID uuid.UUID, from, to string,
) ([]float64, error) {
	if from == "" || to == "" {
		return nil, nil
	}
	hours, err := store.New(conn).RouteTransitHours(ctx, store.RouteTransitHoursParams{
		TenantID: tenantID, OriginCity: &from, DestinationCity: &to,
	})
	if err != nil {
		return nil, fmt.Errorf("the last trips from %s to %s: %w", from, to, err)
	}
	return hours, nil
}

// Estimate is how far and how long a trip between two towns is, for the booking
// form as it is filled in. It leaves at a time written as RFC 3339 has it; empty,
// or in the past, is now.
func (d *Dispatch) Estimate(
	ctx context.Context, tenantID uuid.UUID, from, to, leaves string,
) (domain.Estimate, error) {
	bad := map[string]string{}
	origin, ok := geo.Lookup(from)
	if !ok {
		bad["from"] = "Choose a town from the list."
	}
	destination, ok := geo.Lookup(to)
	if !ok {
		bad["to"] = "Choose a town from the list."
	}
	leaving := d.now()
	if leaves != "" {
		at, err := time.Parse(time.RFC3339, leaves)
		if err != nil {
			bad["pickup"] = "Write pickup as 2026-11-20T08:00:00+03:00."
		}
		if at.After(leaving) {
			leaving = at
		}
	}
	if len(bad) > 0 {
		return domain.Estimate{}, &apperror.Error{
			Kind: apperror.KindInvalid, Message: "The estimate needs two towns.", Fields: bad,
		}
	}
	hours, err := d.loads.hoursTaken(ctx, d.db, tenantID, origin.Name, destination.Name)
	if err != nil {
		return domain.Estimate{}, err
	}
	return domain.EstimateTrip(origin, destination, hours, leaving), nil
}
