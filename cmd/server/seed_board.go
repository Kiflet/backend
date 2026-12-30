package main

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/driversync"
	driversyncapp "github.com/kiflet/backend/internal/modules/driversync/app"
	"github.com/kiflet/backend/internal/modules/shipments"
	shipmentsdomain "github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/tracking"
	"github.com/kiflet/backend/internal/platform/geo"
)

// boardLoad is a load on today's board: who drives it, what its driver has said, and
// how much of the way is behind it.
type boardLoad struct {
	route    demoRoute
	driver   int
	priority string
	said     []shipments.StatusChange
	progress float64
}

// demoBoard is today's.
func demoBoard() []boardLoad {
	const (
		normal = shipmentsdomain.PriorityNormal
		high   = shipmentsdomain.PriorityHigh
		urgent = shipmentsdomain.PriorityUrgent
	)
	var (
		left    = shipments.StatusChange{Status: shipmentsdomain.StatusInTransit}
		arrived = shipments.StatusChange{Status: shipmentsdomain.StatusArrived}
		delayed = shipments.StatusChange{Status: shipmentsdomain.StatusDelayed, Reason: "road_conditions"}
		stopped = shipments.StatusChange{Status: shipmentsdomain.StatusIssue, Reason: "breakdown"}
	)
	return []boardLoad{
		{demoRoute{"Addis Ababa", "Djibouti"}, 0, high, []shipments.StatusChange{left}, 0.45},
		{demoRoute{"Addis Ababa", "Hawassa"}, 1, normal, []shipments.StatusChange{left}, 0.7},
		{demoRoute{"Addis Ababa", "Mekelle"}, 2, normal, []shipments.StatusChange{left, delayed}, 0.3},
		{demoRoute{"Adama", "Addis Ababa"}, 3, normal, []shipments.StatusChange{left, arrived}, 1},
		{demoRoute{"Addis Ababa", "Dire Dawa"}, 4, urgent, []shipments.StatusChange{left, stopped}, 0.55},
		{demoRoute{"Addis Ababa", "Bahir Dar"}, 0, normal, nil, 0},
		{demoRoute{"Addis Ababa", "Jimma"}, 1, normal, nil, 0},
		{demoRoute{"Addis Ababa", "Adama"}, noDriver, high, nil, 0},
		{demoRoute{"Addis Ababa", "Gondar"}, noDriver, normal, nil, 0},
	}
}

// board books today's loads, and puts those that have left on the road.
func (s *seeder) board(ctx context.Context) error {
	for _, b := range demoBoard() {
		load, err := s.book(ctx, b.route, b.driver, b.priority)
		if err != nil {
			return fmt.Errorf("active shipment: %w", err)
		}
		if len(b.said) == 0 {
			continue
		}
		for _, change := range b.said {
			if _, err := s.app.Moves.Change(ctx, s.driver(b.driver), load.ID, nil, change); err != nil {
				return fmt.Errorf("active %s: %w", change.Status, err)
			}
		}
		if err := s.onTheRoad(ctx, b, load); err != nil {
			return err
		}
	}
	return nil
}

// onTheRoad has a load leave as long ago as it takes to get where it is, and its driver's
// phone send the positions since.
func (s *seeder) onTheRoad(ctx context.Context, b boardLoad, load shipments.Shipment) error {
	from, to := ends(load)
	hours := geo.EstimateTransit(from.lat, from.lng, to.lat, to.lng, nil).Hours() * b.progress
	start := s.now.Add(-time.Duration((hours + 0.5) * float64(time.Hour)))
	if err := rewriteHistory(ctx, s.pool,
		stmt{`UPDATE shipments
			SET picked_up_at = $2::timestamptz, created_at = $2::timestamptz - interval '3 hours'
			WHERE id = $1`, []any{load.ID, start}},
		stmt{`UPDATE shipment_events SET occurred_at = CASE
			    WHEN event_type IN ('created', 'assigned') THEN $2::timestamptz - interval '3 hours'
			    WHEN to_status = 'in_transit' THEN $2::timestamptz
			    ELSE occurred_at END
			WHERE shipment_id = $1`, []any{load.ID, start}},
		stmt{`UPDATE shipment_events SET created_at = occurred_at WHERE shipment_id = $1`, []any{load.ID}},
	); err != nil {
		return err
	}

	steps := max(6, int(hours*30)) // a position every two minutes
	fixes := s.fixes(load.ID, start,
		roadTrail(s.rng, trip{route: b.route, from: from, to: to, progress: b.progress, steps: steps}))
	battery := 40 + s.rng.IntN(55)
	if _, err := s.app.DriverSync.Sync(ctx, s.driver(b.driver), driversyncapp.Sent{
		PhoneTime: &s.now, Fixes: fixes, Phone: driversync.Device{
			ID: "seed-" + s.drivers[b.driver].ID.String(), App: driversync.App{Version: "1.0.0"}, Battery: &battery,
		},
	}); err != nil {
		return fmt.Errorf("seed sync: %w", err)
	}
	return nil
}

// fixes are a trail as the phone recorded it, from its start until three minutes ago.
func (s *seeder) fixes(load uuid.UUID, start time.Time, trail []point) []tracking.Fix {
	took := s.now.Sub(start) - 3*time.Minute
	fixes := make([]tracking.Fix, 0, len(trail))
	for i, p := range trail {
		speed := 45 + s.rng.Float64()*25
		fixes = append(fixes, tracking.Fix{
			ClientID: fmt.Sprintf("seed-%s-%d", load, i), ShipmentID: load, Lat: p.lat, Lng: p.lng, Speed: &speed,
			RecordedAt: start.Add(time.Duration(float64(took) * float64(i) / float64(len(trail)-1))),
		})
	}
	return fixes
}
