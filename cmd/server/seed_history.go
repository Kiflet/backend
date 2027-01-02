package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"math/rand/v2"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	shipmentsdomain "github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/geo"
)

// finishedLoads is how many loads the last six weeks had.
const finishedLoads = 48

// history delivers six weeks of loads, so the reports and ETAs have history.
func (s *seeder) history(ctx context.Context) error {
	signature, err := demoSignature(s.rng)
	if err != nil {
		return err
	}
	finished := make([]uuid.UUID, 0, finishedLoads)
	for i := range finishedLoads {
		id, err := s.finished(ctx, i%len(s.drivers), signature)
		if err != nil {
			return err
		}
		finished = append(finished, id)
	}
	// Their texts were for the past; don't send them now.
	return s.exec(ctx, `DELETE FROM sms_messages WHERE shipment_id = ANY($1)`, finished)
}

// finished books a load, has it driven and delivered, and moves it back in time.
func (s *seeder) finished(ctx context.Context, driver int, signature string) (uuid.UUID, error) {
	route := pick(s.rng, demoRoutes)
	load, err := s.book(ctx, route, driver, shipmentsdomain.PriorityNormal)
	if err != nil {
		return uuid.Nil, fmt.Errorf("history shipment: %w", err)
	}
	for _, status := range []string{shipmentsdomain.StatusInTransit, shipmentsdomain.StatusArrived} {
		change := shipments.StatusChange{Status: status}
		if _, err := s.app.Moves.Change(ctx, s.driver(driver), load.ID, nil, change); err != nil {
			return uuid.Nil, fmt.Errorf("history %s: %w", status, err)
		}
	}
	from, to := ends(load)
	door := jitter(s.rng, to, 0.002)
	if err := s.app.Proofs.Record(ctx, s.driver(driver), proof.Recorded{
		Load: load.ID, ReceivedBy: pick(s.rng, demoRecipients), Signature: signature, Lat: &door.lat, Lng: &door.lng,
	}); err != nil {
		return uuid.Nil, fmt.Errorf("history pod: %w", err)
	}

	past := s.pastTrip(geo.EstimateTransit(from.lat, from.lng, to.lat, to.lng, nil))
	if err := backdate(ctx, s.pool, load.ID, past); err != nil {
		return uuid.Nil, err
	}
	// A position every five minutes on the road.
	took := past.delivered.Sub(past.picked)
	steps := max(6, int(took.Minutes()/5))
	trail := roadTrail(s.rng, trip{route: route, from: from, to: door, progress: 1, steps: steps})
	return load.ID, s.addTrail(ctx, load.ID, s.drivers[driver].ID, trail, past.picked, took)
}

// ends are where a load goes from and to.
func ends(load shipments.Shipment) (from, to point) {
	return point{*load.OriginLat, *load.OriginLng}, point{*load.DestinationLat, *load.DestinationLng}
}

// pastTrip is when a finished load was booked, picked up, due and delivered, and
// whether its customer said that it came.
type pastTrip struct {
	created, picked, eta, delivered time.Time
	confirmed                       bool
}

// pastTrip draws a trip of the last six weeks that should have taken so long. About one
// in five is late.
func (s *seeder) pastTrip(transit time.Duration) pastTrip {
	daysAgo, hoursAgo := 1+s.rng.IntN(44), s.rng.IntN(10)
	var t pastTrip
	t.created = s.now.Add(-time.Duration(daysAgo)*24*time.Hour - time.Duration(hoursAgo)*time.Hour)
	t.picked = t.created.Add(time.Duration(1+s.rng.IntN(4)) * time.Hour)
	t.eta = t.picked.Add(transit)
	t.delivered = t.picked.Add(time.Duration(float64(transit) * (0.72 + s.rng.Float64()*0.36)))
	t.confirmed = s.rng.IntN(3) > 0
	return t
}

// addTrail writes a finished trip's positions, spread evenly over the time it took.
func (s *seeder) addTrail(
	ctx context.Context, load, driver uuid.UUID, trail []point, start time.Time, took time.Duration,
) error {
	lats, lngs, ats := make([]float64, len(trail)), make([]float64, len(trail)), make([]time.Time, len(trail))
	for i, p := range trail {
		lats[i], lngs[i] = p.lat, p.lng
		ats[i] = start.Add(time.Duration(float64(took) * float64(i) / float64(len(trail)-1)))
	}
	if err := s.exec(ctx, `INSERT INTO tracking_events
		    (tenant_id, shipment_id, driver_id, client_id, latitude, longitude, speed_kph, recorded_at, synced_at)
		SELECT $1, $2, $3, gen_random_uuid(), p.lat, p.lng, 40 + random() * 30, p.at, p.at
		FROM unnest($4::float8[], $5::float8[], $6::timestamptz[]) AS p(lat, lng, at)`,
		s.office.TenantID, load, driver, lats, lngs, ats); err != nil {
		return fmt.Errorf("history trail: %w", err)
	}
	return nil
}

// backdate moves a finished shipment and its history into the past.
func backdate(ctx context.Context, pool *pgxpool.Pool, id uuid.UUID, t pastTrip) error {
	var confirmedAt *time.Time
	if t.confirmed {
		confirmedAt = new(t.delivered.Add(90 * time.Minute))
	}
	stmts := []stmt{
		{`UPDATE shipments SET created_at = $2::timestamptz, picked_up_at = $3, estimated_delivery = $4,
		     actual_delivery = $5::timestamptz, status_changed_at = $5::timestamptz, updated_at = $5::timestamptz,
		     customer_confirmed_at = $6, eta_manual = false,
		     tracking_number = 'ET-' || to_char($2::timestamptz AT TIME ZONE 'Africa/Addis_Ababa', 'YYYYMMDD')
		         || substr(tracking_number, 12)
		   WHERE id = $1`, []any{id, t.created, t.picked, t.eta, t.delivered, confirmedAt}},
		{`UPDATE shipment_events SET occurred_at = CASE
		     WHEN event_type IN ('created', 'assigned') THEN $2::timestamptz
		     WHEN to_status = 'in_transit' THEN $3::timestamptz
		     WHEN to_status = 'arrived' THEN $4::timestamptz - interval '25 minutes'
		     ELSE $4::timestamptz END
		   WHERE shipment_id = $1`, []any{id, t.created, t.picked, t.delivered}},
		{`UPDATE shipment_events SET created_at = occurred_at WHERE shipment_id = $1`, []any{id}},
		{`UPDATE proof_of_deliveries SET recorded_at = $2, synced_at = $2
		   WHERE shipment_id = $1`, []any{id, t.delivered}},
	}
	if confirmedAt != nil {
		stmts = append(stmts, stmt{`INSERT INTO shipment_events
			    (tenant_id, shipment_id, event_type, actor_name, source, occurred_at, created_at)
			SELECT tenant_id, id, 'customer_confirmed', customer_name, 'customer', $2, $2
			FROM shipments WHERE id = $1`, []any{id, *confirmedAt}})
	}
	if err := rewriteHistory(ctx, pool, stmts...); err != nil {
		return fmt.Errorf("backdate: %w", err)
	}
	return nil
}

// stmt is a statement with its arguments.
type stmt struct {
	sql  string
	args []any
}

// rewriteHistory moves demo shipments' timelines into the past. The timeline
// is append-only (the append_only trigger), so the statements run in a
// transaction allowed to change it.
func rewriteHistory(ctx context.Context, pool *pgxpool.Pool, stmts ...stmt) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after commit
	if _, err := tx.Exec(ctx, "SELECT set_config('kiflet.purge', 'on', true)"); err != nil {
		return err
	}
	for _, s := range stmts {
		if _, err := tx.Exec(ctx, s.sql, s.args...); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// demoSignature draws a plausible scribble as a PNG data URL.
func demoSignature(rng *rand.Rand) (string, error) {
	const w, h = 360, 120
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 0xff
	}
	ink := color.RGBA{20, 20, 30, 255}
	a, b := 2+rng.Float64()*2, 5+rng.Float64()*3
	for x := 20.0; x < w-20; x += 0.25 {
		y := h/2 + 28*math.Sin(x/w*math.Pi*a)*math.Cos(x/w*math.Pi*b)
		for dy := -1.0; dy <= 1; dy++ {
			img.Set(int(x), int(y+dy), ink)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}
