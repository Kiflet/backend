package app

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/alerts/domain"
	"github.com/kiflet/backend/internal/modules/alerts/store"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
)

// raiser raises alerts (Alerts).
type raiser interface {
	Raise(ctx context.Context, tx *database.Tx, alert domain.Alert) error
}

// Checks look for what nobody reports: a truck that stands still, a load that is late.
// The scheduler runs each of them every minute, for every company at once. What a company
// is told of, and when, is its rules', which the queries read.
type Checks struct{ ChecksDeps }

// ChecksDeps are what Checks needs of the rest of the app.
type ChecksDeps struct {
	DB     db
	Alerts raiser
	// Zone is where the companies are.
	Zone *time.Location
	Now  func() time.Time
}

// NewChecks makes Checks.
func NewChecks(d ChecksDeps) *Checks { return &Checks{d} }

// Drivers looks for drivers with a load on the road who haven't been heard from for as
// long as their company's rule says (FR-033).
func (c *Checks) Drivers(ctx context.Context) error {
	quiet, err := store.New(c.DB).ListStaleActiveDrivers(ctx)
	if err != nil {
		return fmt.Errorf("drivers who aren't in touch: %w", err)
	}
	now, found := c.Now(), make([]domain.Alert, len(quiet))
	for i, r := range quiet {
		load := foundLoad(r.ShipmentID, r.TenantID, r.DriverID, r.TrackingNumber, r.Episode)
		found[i] = domain.NotInTouch(load, r.DriverName, now.Sub(r.LastContact))
	}
	return c.raise(ctx, found, nil)
}

// ETAs looks for loads on the road that are past their time, once for each time they are
// given, and closes the alerts of those that aren't late any more.
func (c *Checks) ETAs(ctx context.Context) error {
	q := store.New(c.DB)
	if err := q.AcknowledgeStaleETAAlerts(ctx); err != nil {
		return fmt.Errorf("close the alerts about loads that aren't late: %w", err)
	}
	late, err := q.ListOverdueShipments(ctx)
	if err != nil {
		return fmt.Errorf("late loads: %w", err)
	}
	found := make([]domain.Alert, len(late))
	for i, r := range late {
		load := foundLoad(r.ID, r.TenantID, r.DriverID, r.TrackingNumber, r.Episode)
		found[i] = domain.Late(load, database.OrZero(r.EstimatedDelivery).In(c.Zone))
	}
	return c.raise(ctx, found, nil)
}

// Pickups looks for loads that still wait to be collected a while after they were to be,
// and closes the alerts of those that don't.
func (c *Checks) Pickups(ctx context.Context) error {
	q := store.New(c.DB)
	if err := q.AcknowledgeStalePickupAlerts(ctx); err != nil {
		return fmt.Errorf("close the alerts about loads that were collected: %w", err)
	}
	due := c.Now().Add(-domain.PickupGrace)
	waiting, err := q.ListPickupOverdue(ctx, &due)
	if err != nil {
		return fmt.Errorf("loads that weren't collected: %w", err)
	}
	found := make([]domain.Alert, len(waiting))
	for i, r := range waiting {
		load := foundLoad(r.ID, r.TenantID, r.DriverID, r.TrackingNumber, r.Episode)
		planned := database.OrZero(r.PlannedPickupAt).In(c.Zone)
		found[i] = domain.NotCollected(load, planned, r.Status == shipments.StatusAssigned)
	}
	return c.raise(ctx, found, nil)
}

// Routes looks for trucks that drive away from where their load goes, at most once a load
// every six hours (FR-033, "route deviation").
func (c *Checks) Routes(ctx context.Context) error {
	off, err := store.New(c.DB).ListRouteDeviations(ctx)
	if err != nil {
		return fmt.Errorf("trucks off the route: %w", err)
	}
	found := make([]domain.Alert, len(off))
	for i, r := range off {
		load := foundLoad(r.ID, r.TenantID, r.DriverID, r.TrackingNumber, r.Episode)
		found[i] = domain.OffTheRoute(load, r.DestinationCity, r.DistanceNow, r.DistanceBefore)
	}
	return c.raise(ctx, found, nil)
}

// Stops looks for trucks that stand still outside a town for longer than their company's
// rule allows, and closes the alerts of those that have moved on.
func (c *Checks) Stops(ctx context.Context) error {
	stops, err := store.New(c.DB).ListLongStops(ctx)
	if err != nil {
		return fmt.Errorf("long stops: %w", err)
	}
	now, still, found := c.Now(), []uuid.UUID{}, []domain.Alert{}
	for _, r := range stops {
		load := foundLoad(r.ID, r.TenantID, r.DriverID, r.TrackingNumber, r.Episode)
		if alert, outside := domain.StandingStill(load, r.Latitude, r.Longitude, now.Sub(r.StoppedSince)); outside {
			still, found = append(still, r.ID), append(found, alert)
		}
	}
	return c.raise(ctx, found, func(ctx context.Context, q *store.Queries) error {
		if err := q.AcknowledgeMovedStops(ctx, still); err != nil {
			return fmt.Errorf("close the alerts about trucks that moved on: %w", err)
		}
		return nil
	})
}

// Recording looks for trips that the driver's app has stopped recording, and closes the
// alerts of those that it records again.
func (c *Checks) Recording(ctx context.Context) error {
	stopped, err := store.New(c.DB).ListRecordingStopped(ctx)
	if err != nil {
		return fmt.Errorf("trips that aren't recorded: %w", err)
	}
	now, still, found := c.Now(), make([]uuid.UUID, len(stopped)), make([]domain.Alert, len(stopped))
	for i, r := range stopped {
		load := foundLoad(r.ID, r.TenantID, r.DriverID, r.TrackingNumber, r.Episode)
		still[i], found[i] = r.ID, domain.NotRecording(load, r.DriverName, r.LocationPermission, now.Sub(r.StoppedAt))
	}
	return c.raise(ctx, found, func(ctx context.Context, q *store.Queries) error {
		if err := q.AcknowledgeRecordingAgain(ctx, still); err != nil {
			return fmt.Errorf("close the alerts about trips that are recorded again: %w", err)
		}
		return nil
	})
}

// raise raises what a check found, in one transaction. settle, if there is one, closes
// first what the check found settled, and runs even when it found nothing else.
func (c *Checks) raise(
	ctx context.Context, found []domain.Alert, settle func(context.Context, *store.Queries) error,
) error {
	if len(found) == 0 && settle == nil {
		return nil
	}
	return c.DB.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		if settle != nil {
			if err := settle(ctx, store.New(tx)); err != nil {
				return err
			}
		}
		for _, alert := range found {
			if err := c.Alerts.Raise(ctx, tx, alert); err != nil {
				return err
			}
		}
		return nil
	})
}

func foundLoad(id, tenantID uuid.UUID, driver *uuid.UUID, number, episode string) domain.Found {
	return domain.Found{
		ID: id, TenantID: tenantID, DriverID: database.OrZero(driver), TrackingNumber: number, Episode: episode,
	}
}
