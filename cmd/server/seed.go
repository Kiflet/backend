package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log/slog"
	"math"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kiflet/backend/internal/app"
	billing "github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/driversync"
	driversyncapp "github.com/kiflet/backend/internal/modules/driversync/app"
	fleetapp "github.com/kiflet/backend/internal/modules/fleet/app"
	fleet "github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	identityapp "github.com/kiflet/backend/internal/modules/identity/app"
	identitydomain "github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	shipmentsapp "github.com/kiflet/backend/internal/modules/shipments/app"
	shipmentsdomain "github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/tracking"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/pkg/hash"
)

// Demo credentials printed at the end of seeding.
const (
	demoPassword  = "kiflet-demo"
	adminPassword = "kiflet-admin"
	demoPIN       = "2580"
)

type demoRoute struct{ from, to string }

var (
	demoRoutes = []demoRoute{
		{"Addis Ababa", "Adama"}, {"Addis Ababa", "Dire Dawa"}, {"Addis Ababa", "Djibouti"},
		{"Addis Ababa", "Hawassa"}, {"Addis Ababa", "Bahir Dar"}, {"Addis Ababa", "Mekelle"},
		{"Adama", "Addis Ababa"}, {"Addis Ababa", "Jimma"}, {"Addis Ababa", "Gondar"}, {"Dire Dawa", "Jijiga"},
	}
	demoCustomers = []struct{ name, phone string }{
		{"Merkato Cement Traders", "0911223344"}, {"Hawassa Agro PLC", "0916554433"},
		{"Dire Dawa Textile Share Co.", "0915667788"}, {"Bahir Dar Coffee Union", "0918112233"},
		{"Mekelle Steel Works", "0914998877"}, {"Adama Flour Mill", "0922334455"},
		{"Jimma Coffee Export", "0917445566"}, {"Gondar Malt Factory", "0918665544"},
		{"Sheba Construction PLC", "0911887766"},
	}
	// demoReceivers take delivery of every third demo shipment in place of
	// the customer who booked it.
	demoReceivers = []struct{ name, phone string }{
		{"Lakeside Hardware", "0913220011"}, {"Tana Wholesale", "0918330022"}, {"Harar Gate Stores", "0915440033"},
	}
	demoCargo = []struct {
		what   string
		pieces string
		kg     float64
		etb    float64
	}{
		{"Cement", "200 bags", 10000, 180000}, {"Green coffee", "120 sacks", 7200, 1450000},
		{"Steel rebar, 12 mm", "450 bars", 18000, 1900000}, {"Wheat flour", "300 bags", 15000, 420000},
		{"Textile rolls", "", 6000, 980000}, {"Fertilizer (urea)", "400 bags", 20000, 760000},
		{"Bottled water", "900 cases", 11000, 160000}, {"Ceramic floor tiles", "", 14000, 640000},
	}
	demoAddresses = map[string][]string{
		"Addis Ababa": {"Kality industrial zone, gate 3", "Merkato, near Anwar mosque", "Bole Lemi industrial park, shed 12", "Akaki, Mekanisa road warehouse"},
		"Adama":       {"Adama industrial zone, block B", "Franko area, Ras Hotel road"},
		"Dire Dawa":   {"Dire Dawa free trade zone, gate 1", "Sabiyan, near the railway station"},
		"Djibouti":    {"Port of Doraleh, container terminal", "PK12 logistics yard"},
		"Hawassa":     {"Hawassa industrial park, gate 2", "Piassa, next to the bus station"},
		"Bahir Dar":   {"Kebele 14 coffee warehouse", "Bahir Dar industrial village"},
		"Mekelle":     {"Mekelle industrial park", "Kedamay Weyane, steel depot"},
		"Jimma":       {"Jimma coffee auction centre", "Agaro road warehouse"},
		"Gondar":      {"Gondar malt factory, Azezo", "Piassa, Fasil road"},
		"Jijiga":      {"Jijiga main market depot", "Airport road warehouse"},
	}
	demoRecipients = []string{"Alemayehu Worku", "Meseret Tadesse", "Kebede Alemu", "Rahel Mekonnen", "Samuel Getachew", "Bethlehem Assefa", "Ahmed Mohammed", "Fikirte Desta"}
)

// errSeeded is the seed refusing a database that has its data already.
var errSeeded = errors.New("demo data is already loaded (demo@kiflet.et exists)")

// seedDemo is `server seed`. With --if-empty, a database already seeded is
// left as it is, so a stack that seeds on start can be started again.
func seedDemo(ctx context.Context, cfg *config.Config, log *slog.Logger, args []string) error {
	return withMigrated(ctx, cfg, log, func(pool *pgxpool.Pool) error {
		err := seed(database.ForEveryCompany(ctx), cfg, pool, log)
		if errors.Is(err, errSeeded) && slices.Contains(args, "--if-empty") {
			log.InfoContext(ctx, "demo data already loaded; left as it is")
			return nil
		}
		return err
	})
}

func seed(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, log *slog.Logger) error {
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE email = 'demo@kiflet.et')`).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return errSeeded
	}
	a, err := app.New(cfg, pool, log, app.Options{})
	if err != nil {
		return err
	}
	ci := identity.ClientInfo{IP: "127.0.0.1", UserAgent: "seed"}
	rng := rand.New(rand.NewPCG(2026, 10)) //nolint:gosec // G404: demo data, the same on every seed
	now := time.Now()

	// The platform operator's own account.
	plat, err := a.SignUp.Register(ctx, identitydomain.SignUp{
		Company: "Kiflet Platform", City: "Addis Ababa", Password: adminPassword,
		Admin: identitydomain.Details{Name: "Platform Admin", Email: "admin@kiflet.et", Phone: "0911000001"},
	}, ci)
	if err != nil {
		return fmt.Errorf("platform tenant: %w", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET role = $2 WHERE id = $1`, plat.Principal.UserID, identitydomain.RolePlatformAdmin); err != nil {
		return err
	}
	// The platform's own account never pays: Enterprise limits, no period.
	if _, err := pool.Exec(ctx, `UPDATE tenants SET plan = 'enterprise', max_drivers = 500, sms_quota = 10000, sms_month_quota = 10000, trial_ends_at = NULL WHERE id = $1`, plat.Principal.TenantID); err != nil {
		return err
	}
	operator := plat.Principal
	operator.Role = identitydomain.RolePlatformAdmin

	// The demo company.
	res, err := a.SignUp.Register(ctx, identitydomain.SignUp{
		Company: "Abay Freight PLC", City: "Addis Ababa", Password: demoPassword,
		Admin: identitydomain.Details{Name: "Selam Tesfaye", Email: "demo@kiflet.et", Phone: "0911000002"},
	}, ci)
	if err != nil {
		return fmt.Errorf("demo tenant: %w", err)
	}
	admin := res.Principal
	tenantID := admin.TenantID
	if _, err := pool.Exec(ctx, `UPDATE tenants SET contact_phone = '0911000002', tin = '0012345678' WHERE id = $1`, tenantID); err != nil {
		return err
	}
	// The demo company pays for the Business plan the way a customer does:
	// it chooses the plan, and the platform operator records its bank
	// transfer. Its trial is over, so the paid month starts now.
	invoice, err := a.Plans.ChoosePlan(ctx, admin, billing.Business, billing.Monthly, ci)
	if err != nil {
		return fmt.Errorf("demo plan: %w", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE tenants SET trial_ends_at = NOW() - INTERVAL '1 minute' WHERE id = $1`, tenantID); err != nil {
		return err
	}
	paid := operator.Actor(identity.SourceDashboard, ci.IP, ci.UserAgent)
	if err := a.Operator.MarkPaid(ctx, paid, invoice, "CBE-DEMO-0001", "Demo data"); err != nil {
		return fmt.Errorf("demo payment: %w", err)
	}
	disp, err := a.Team.Invite(ctx, admin.Actor(identity.SourceDashboard, ci.IP, ci.UserAgent), identitydomain.Details{
		Name: "Dawit Bekele", Email: "dispatch@kiflet.et", Phone: "0911000003", Role: identitydomain.RoleDispatcher,
	})
	if err != nil {
		return fmt.Errorf("dispatcher: %w", err)
	}
	pw, err := hash.Password(demoPassword)
	if err != nil {
		return err
	}
	if err := identityapp.NewUsers(pool).SetPassword(ctx, pool, disp.ID, pw); err != nil {
		return err
	}
	// The demo dispatcher's address counts as confirmed, like the admin's.
	if _, err := pool.Exec(ctx, `UPDATE users SET email_verified_at = NOW() WHERE id = $1`, disp.ID); err != nil {
		return err
	}
	// Nobody needs the setup's emails: the demo addresses are confirmed, and
	// the first invoice is paid.
	if _, err := pool.Exec(ctx, `DELETE FROM emails WHERE tenant_id = $1 AND purpose IN ('email_verification', 'invoice', 'receipt')`, tenantID); err != nil {
		return err
	}

	// Papers' dates, so many days from now: one of each runs out soon.
	in := func(days int) string { return time.Now().AddDate(0, 0, days).Format("2006-01-02") }
	vehicles := []fleet.Details{
		{Plate: "3-A12345 AA", Type: "heavy_truck", CapacityKg: 25000, InService: true, InsuredUntil: in(210), InspectionDue: in(120)},
		{Plate: "3-B54321 AA", Type: "trailer", CapacityKg: 40000, InService: true, InsuredUntil: in(95), InspectionDue: in(260)},
		{Plate: "2-C77881 OR", Type: "medium_truck", CapacityKg: 12000, InService: true, InsuredUntil: in(300), InspectionDue: in(75)},
		{Plate: "3-A99012 AA", Type: "light_truck", CapacityKg: 6000, InService: true, InsuredUntil: in(150), InspectionDue: in(190)},
		{Plate: "3-B33210 AA", Type: "refrigerated", CapacityKg: 8000, InService: true, InsuredUntil: in(240), InspectionDue: in(6)},
	}
	var vehicleIDs []uuid.UUID
	for _, v := range vehicles {
		vh, err := a.Vehicles.Create(ctx, admin.Actor(identity.SourceDashboard, ci.IP, ci.UserAgent), v)
		if err != nil {
			return fmt.Errorf("vehicle %s: %w", v.Plate, err)
		}
		vehicleIDs = append(vehicleIDs, vh.ID)
	}

	pinHash, err := hash.PIN(demoPIN)
	if err != nil {
		return err
	}
	driverInputs := []struct {
		name, phone string
		licence     int
	}{
		{"Abebe Kebede", "0912345601", 900}, {"Tigist Haile", "0912345602", 420}, {"Mulugeta Alemu", "0912345603", 610},
		{"Hana Girma", "0912345604", 1100}, {"Yonas Tadesse", "0912345605", 14},
	}
	var drivers []identity.Account
	for i, d := range driverInputs {
		acct, err := a.Drivers.Add(ctx, admin.Actor(identity.SourceDashboard, ci.IP, ci.UserAgent), fleetapp.DriverDetails{
			Name: d.name, Phone: d.phone, VehicleID: vehicleIDs[i].String(), LicenceUntil: in(d.licence),
		})
		if err != nil {
			return fmt.Errorf("driver %s: %w", d.name, err)
		}
		if err := identityapp.NewUsers(pool).SetPIN(ctx, pool, acct.ID, pinHash); err != nil {
			return err
		}
		drivers = append(drivers, acct.Account)
	}

	officeActor := admin.Actor(identity.SourceDashboard, ci.IP, ci.UserAgent)
	driverActor := func(u identity.Account) identity.Actor {
		return identity.Actor{UserID: u.ID, TenantID: tenantID, Name: u.Name, Role: identitydomain.RoleDriver, Source: identity.SourceApp}
	}
	pick := func(list []string) string { return list[rng.IntN(len(list))] }

	booked := 0
	book := func(r demoRoute, driver int, priority string) (shipments.Shipment, error) {
		c := demoCustomers[rng.IntN(len(demoCustomers))]
		cargo := demoCargo[rng.IntN(len(demoCargo))]
		in := shipmentsdomain.Booking{
			Priority:    priority,
			Origin:      shipmentsdomain.Place{Town: r.from, Address: pick(demoAddresses[r.from])},
			Destination: shipmentsdomain.Place{Town: r.to, Address: pick(demoAddresses[r.to])},
			Customer:    shipmentsdomain.Party{Name: c.name, Phone: c.phone},
			Cargo: shipmentsdomain.Cargo{
				Description: cargo.what, WeightKg: cargo.kg, Value: fmt.Sprintf("%.2f", cargo.etb), Counted: cargo.pieces,
			},
		}
		// Chosen by count, not by rng, so the rest of the demo data is
		// what it was before receivers existed.
		if booked++; booked%3 == 0 {
			to := demoReceivers[booked/3%len(demoReceivers)]
			in.Receiver = shipmentsdomain.Party{Name: to.name, Phone: to.phone}
		}
		var crew shipmentsapp.Crew
		if driver >= 0 {
			crew.DriverID = drivers[driver].ID.String()
		}
		return a.Dispatch.Book(ctx, officeActor, in, crew)
	}
	signature, err := demoSignature(rng)
	if err != nil {
		return err
	}

	// Six weeks of finished work, so the reports and ETAs have history.
	var history []uuid.UUID
	for i := range 48 {
		r := demoRoutes[rng.IntN(len(demoRoutes))]
		dr := i % len(drivers)
		sh, err := book(r, dr, shipmentsdomain.PriorityNormal)
		if err != nil {
			return fmt.Errorf("history shipment: %w", err)
		}
		driver := driverActor(drivers[dr])
		for _, st := range []string{shipmentsdomain.StatusInTransit, shipmentsdomain.StatusArrived} {
			if _, err := a.Moves.Change(ctx, driver, sh.ID, nil, shipments.StatusChange{Status: st}); err != nil {
				return fmt.Errorf("history %s: %w", st, err)
			}
		}
		lat, lng := jitter(rng, *sh.DestinationLat, *sh.DestinationLng, 0.002)
		if err := a.Proofs.Record(ctx, driver, proof.Recorded{
			Load: sh.ID, ReceivedBy: demoRecipients[rng.IntN(len(demoRecipients))], Signature: signature, Lat: &lat, Lng: &lng,
		}); err != nil {
			return fmt.Errorf("history pod: %w", err)
		}

		// Move it back in time.
		transit := geo.EstimateTransit(*sh.OriginLat, *sh.OriginLng, *sh.DestinationLat, *sh.DestinationLng, nil)
		created := now.Add(-time.Duration(1+rng.IntN(44))*24*time.Hour - time.Duration(rng.IntN(10))*time.Hour)
		picked := created.Add(time.Duration(1+rng.IntN(4)) * time.Hour)
		eta := picked.Add(transit)
		factor := 0.72 + rng.Float64()*0.36 // about one in five runs late
		delivered := picked.Add(time.Duration(float64(transit) * factor))
		if err := backdate(ctx, pool, sh.ID, created, picked, eta, delivered, rng.IntN(3) > 0); err != nil {
			return err
		}
		// The trip's GPS trail, a position every five minutes on the road.
		steps := max(6, int(delivered.Sub(picked).Minutes()/5))
		trail := roadTrail(rng, r, *sh.OriginLat, *sh.OriginLng, lat, lng, 1, steps)
		lats, lngs, ats := make([]float64, len(trail)), make([]float64, len(trail)), make([]time.Time, len(trail))
		for k, pt := range trail {
			lats[k], lngs[k] = pt[0], pt[1]
			ats[k] = picked.Add(time.Duration(float64(delivered.Sub(picked)) * float64(k) / float64(steps)))
		}
		if _, err := pool.Exec(ctx, `INSERT INTO tracking_events (tenant_id, shipment_id, driver_id, client_id, latitude, longitude, speed_kph, recorded_at, synced_at)
		    SELECT $1, $2, $3, gen_random_uuid(), p.lat, p.lng, 40 + random() * 30, p.at, p.at
		    FROM unnest($4::float8[], $5::float8[], $6::timestamptz[]) AS p(lat, lng, at)`,
			tenantID, sh.ID, drivers[dr].ID, lats, lngs, ats); err != nil {
			return fmt.Errorf("history trail: %w", err)
		}
		history = append(history, sh.ID)
	}
	// Their texts were for the past; don't send them now.
	if _, err := pool.Exec(ctx, `DELETE FROM sms_messages WHERE shipment_id = ANY($1)`, history); err != nil {
		return err
	}

	// Today's board.
	type active struct {
		route    demoRoute
		driver   int
		priority string
		status   []string
		reason   string
		progress float64
	}
	board := []active{
		{demoRoute{"Addis Ababa", "Djibouti"}, 0, shipmentsdomain.PriorityHigh, []string{shipmentsdomain.StatusInTransit}, "", 0.45},
		{demoRoute{"Addis Ababa", "Hawassa"}, 1, shipmentsdomain.PriorityNormal, []string{shipmentsdomain.StatusInTransit}, "", 0.7},
		{demoRoute{"Addis Ababa", "Mekelle"}, 2, shipmentsdomain.PriorityNormal, []string{shipmentsdomain.StatusInTransit, shipmentsdomain.StatusDelayed}, "road_conditions", 0.3},
		{demoRoute{"Adama", "Addis Ababa"}, 3, shipmentsdomain.PriorityNormal, []string{shipmentsdomain.StatusInTransit, shipmentsdomain.StatusArrived}, "", 1},
		{demoRoute{"Addis Ababa", "Dire Dawa"}, 4, shipmentsdomain.PriorityUrgent, []string{shipmentsdomain.StatusInTransit, shipmentsdomain.StatusIssue}, "breakdown", 0.55},
		{demoRoute{"Addis Ababa", "Bahir Dar"}, 0, shipmentsdomain.PriorityNormal, nil, "", 0},
		{demoRoute{"Addis Ababa", "Jimma"}, 1, shipmentsdomain.PriorityNormal, nil, "", 0},
		{demoRoute{"Addis Ababa", "Adama"}, -1, shipmentsdomain.PriorityHigh, nil, "", 0},
		{demoRoute{"Addis Ababa", "Gondar"}, -1, shipmentsdomain.PriorityNormal, nil, "", 0},
	}
	for _, b := range board {
		sh, err := book(b.route, b.driver, b.priority)
		if err != nil {
			return fmt.Errorf("active shipment: %w", err)
		}
		if b.driver < 0 {
			continue
		}
		u := drivers[b.driver]
		for _, st := range b.status {
			reason := ""
			if st == shipmentsdomain.StatusDelayed || st == shipmentsdomain.StatusIssue {
				reason = b.reason
			}
			if _, err := a.Moves.Change(ctx, driverActor(u), sh.ID, nil, shipments.StatusChange{Status: st, Reason: reason}); err != nil {
				return fmt.Errorf("active %s: %w", st, err)
			}
		}
		if len(b.status) == 0 {
			continue
		}
		// A trail of GPS points from the pickup to where the truck is now.
		hours := geo.EstimateTransit(*sh.OriginLat, *sh.OriginLng, *sh.DestinationLat, *sh.DestinationLng, nil).Hours() * b.progress
		start := now.Add(-time.Duration((hours + 0.5) * float64(time.Hour)))
		if err := rewriteHistory(ctx, pool,
			stmt{`UPDATE shipments SET picked_up_at = $2::timestamptz, created_at = $2::timestamptz - interval '3 hours' WHERE id = $1`, []any{sh.ID, start}},
			stmt{`UPDATE shipment_events SET occurred_at = CASE
			    WHEN event_type IN ('created', 'assigned') THEN $2::timestamptz - interval '3 hours'
			    WHEN to_status = 'in_transit' THEN $2::timestamptz
			    ELSE occurred_at END
			  WHERE shipment_id = $1`, []any{sh.ID, start}},
			stmt{`UPDATE shipment_events SET created_at = occurred_at WHERE shipment_id = $1`, []any{sh.ID}},
		); err != nil {
			return err
		}
		var trail []tracking.Fix
		steps := max(6, int(hours*30)) // a position every two minutes
		for i, pt := range roadTrail(rng, b.route, *sh.OriginLat, *sh.OriginLng, *sh.DestinationLat, *sh.DestinationLng, b.progress, steps) {
			lat, lng := pt[0], pt[1]
			at := start.Add(time.Duration(float64(now.Sub(start)-3*time.Minute) * float64(i) / float64(steps)))
			speed := 45 + rng.Float64()*25
			trail = append(trail, tracking.Fix{
				ClientID: fmt.Sprintf("seed-%s-%d", sh.ID.String(), i), ShipmentID: sh.ID,
				Lat: lat, Lng: lng, Speed: &speed, RecordedAt: at,
			})
		}
		battery := 40 + rng.IntN(55)
		if _, err := a.DriverSync.Sync(ctx, driverActor(u), driversyncapp.Sent{
			PhoneTime: &now, Fixes: trail, Phone: driversync.Device{
				ID: "seed-" + u.ID.String(), App: driversync.App{Version: "1.0.0"}, Battery: &battery,
			},
		}); err != nil {
			return fmt.Errorf("seed sync: %w", err)
		}
	}

	log.InfoContext(ctx, "demo data loaded")
	fmt.Printf(`
Demo data is loaded.

  Dashboard          %[1]s/login
    administrator    demo@kiflet.et      / %[2]s
    dispatcher       dispatch@kiflet.et  / %[2]s
    platform admin   admin@kiflet.et     / %[3]s

  Driver app         %[1]s/driver/
    drivers          0912345601 … 0912345605, PIN %[4]s

  Public tracking    %[1]s/track
`, cfg.PublicURL, demoPassword, adminPassword, demoPIN)
	return nil
}

// backdate moves a finished shipment and its history into the past.
func backdate(ctx context.Context, pool *pgxpool.Pool, id uuid.UUID, created, picked, eta, delivered time.Time, confirmed bool) error {
	var confirmedAt *time.Time
	if confirmed {
		t := delivered.Add(90 * time.Minute)
		confirmedAt = &t
	}
	stmts := []stmt{
		{`UPDATE shipments SET created_at = $2::timestamptz, picked_up_at = $3, estimated_delivery = $4, actual_delivery = $5::timestamptz,
		     status_changed_at = $5::timestamptz, updated_at = $5::timestamptz, customer_confirmed_at = $6, eta_manual = false,
		     tracking_number = 'ET-' || to_char($2::timestamptz AT TIME ZONE 'Africa/Addis_Ababa', 'YYYYMMDD') || substr(tracking_number, 12)
		   WHERE id = $1`, []any{id, created, picked, eta, delivered, confirmedAt}},
		{`UPDATE shipment_events SET occurred_at = CASE
		     WHEN event_type IN ('created', 'assigned') THEN $2::timestamptz
		     WHEN to_status = 'in_transit' THEN $3::timestamptz
		     WHEN to_status = 'arrived' THEN $4::timestamptz - interval '25 minutes'
		     ELSE $4::timestamptz END
		   WHERE shipment_id = $1`, []any{id, created, picked, delivered}},
		{`UPDATE shipment_events SET created_at = occurred_at WHERE shipment_id = $1`, []any{id}},
		{`UPDATE proof_of_deliveries SET recorded_at = $2, synced_at = $2 WHERE shipment_id = $1`, []any{id, delivered}},
	}
	if err := rewriteHistory(ctx, pool, stmts...); err != nil {
		return fmt.Errorf("backdate: %w", err)
	}
	if confirmed {
		_, err := pool.Exec(ctx, `INSERT INTO shipment_events (tenant_id, shipment_id, event_type, actor_name, source, occurred_at, created_at)
			SELECT tenant_id, id, 'customer_confirmed', customer_name, 'customer', $2, $2 FROM shipments WHERE id = $1`, id, *confirmedAt)
		if err != nil {
			return fmt.Errorf("backdate confirmation: %w", err)
		}
	}
	return nil
}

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

func jitter(rng *rand.Rand, lat, lng, deg float64) (float64, float64) {
	return lat + (rng.Float64()*2-1)*deg, lng + (rng.Float64()*2-1)*deg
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
