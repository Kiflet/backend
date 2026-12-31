package main

// The demo company that `server seed` loads: its people and trucks here and in
// seed_company.go, six weeks of finished loads in seed_history.go, and the loads on the
// road today in seed_board.go.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kiflet/backend/internal/app"
	"github.com/kiflet/backend/internal/modules/identity"
	identitydomain "github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/shipments"
	shipmentsapp "github.com/kiflet/backend/internal/modules/shipments/app"
	shipmentsdomain "github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
)

// Demo credentials printed at the end of seeding.
const (
	demoPassword  = "kiflet-demo"
	adminPassword = "kiflet-admin"
	demoPIN       = "2580"
)

// demoRoute is a trip between two towns.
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
		"Addis Ababa": {
			"Kality industrial zone, gate 3", "Merkato, near Anwar mosque",
			"Bole Lemi industrial park, shed 12", "Akaki, Mekanisa road warehouse",
		},
		"Adama":     {"Adama industrial zone, block B", "Franko area, Ras Hotel road"},
		"Dire Dawa": {"Dire Dawa free trade zone, gate 1", "Sabiyan, near the railway station"},
		"Djibouti":  {"Port of Doraleh, container terminal", "PK12 logistics yard"},
		"Hawassa":   {"Hawassa industrial park, gate 2", "Piassa, next to the bus station"},
		"Bahir Dar": {"Kebele 14 coffee warehouse", "Bahir Dar industrial village"},
		"Mekelle":   {"Mekelle industrial park", "Kedamay Weyane, steel depot"},
		"Jimma":     {"Jimma coffee auction centre", "Agaro road warehouse"},
		"Gondar":    {"Gondar malt factory, Azezo", "Piassa, Fasil road"},
		"Jijiga":    {"Jijiga main market depot", "Airport road warehouse"},
	}
	demoRecipients = []string{
		"Alemayehu Worku", "Meseret Tadesse", "Kebede Alemu", "Rahel Mekonnen",
		"Samuel Getachew", "Bethlehem Assefa", "Ahmed Mohammed", "Fikirte Desta",
	}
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

// seeder makes the demo data, through the app as its people would, and then
// moves what is past into the past.
type seeder struct {
	app  *app.App
	pool *pgxpool.Pool
	// rng gives the same data on every seed.
	rng *rand.Rand
	now time.Time

	// office is the demo company's administrator, and drivers its drivers.
	office  identity.Actor
	drivers []identity.Account
	booked  int
}

// seedClient is where the seed signs in from.
var seedClient = identity.ClientInfo{IP: "127.0.0.1", UserAgent: "seed"}

func seed(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, log *slog.Logger) error {
	exists, err := hasAccount(ctx, pool, "demo@kiflet.et")
	if err != nil {
		return err
	}
	if exists {
		return errSeeded
	}
	a, err := app.New(cfg, pool, log, app.Options{})
	if err != nil {
		return err
	}
	s := &seeder{
		app: a, pool: pool, now: time.Now(),
		rng: rand.New(rand.NewPCG(2026, 10)), //nolint:gosec // G404: demo data, the same on every seed
	}
	for _, part := range []func(context.Context) error{s.company, s.fleet, s.history, s.board} {
		if err := part(ctx); err != nil {
			return err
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

// hasAccount says whether someone has an email address already.
func hasAccount(ctx context.Context, pool *pgxpool.Pool, email string) (bool, error) {
	var exists bool
	err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE email = $1)`, email).Scan(&exists)
	return exists, err
}

// exec runs a statement for what the app has no way to do, being only for a demo.
func (s *seeder) exec(ctx context.Context, sql string, args ...any) error {
	_, err := s.pool.Exec(ctx, sql, args...)
	return err
}

// driver is one of the company's drivers, acting from their phone.
func (s *seeder) driver(i int) identity.Actor {
	return onPhone(s.drivers[i], s.office.TenantID)
}

// onPhone is a driver of a company, acting from their phone.
func onPhone(u identity.Account, company uuid.UUID) identity.Actor {
	return identity.Actor{
		UserID: u.ID, TenantID: company, Name: u.Name, Role: identitydomain.RoleDriver, Source: identity.SourceApp,
	}
}

// pick draws one of a list.
func pick[T any](rng *rand.Rand, list []T) T { return list[rng.IntN(len(list))] }

// noDriver books a load that waits for one.
const noDriver = -1

// book books a load for one of the customers.
func (s *seeder) book(ctx context.Context, r demoRoute, driver int, priority string) (shipments.Shipment, error) {
	customer := pick(s.rng, demoCustomers)
	cargo := pick(s.rng, demoCargo)
	booking := shipmentsdomain.Booking{
		Priority:    priority,
		Origin:      shipmentsdomain.Place{Town: r.from, Address: pick(s.rng, demoAddresses[r.from])},
		Destination: shipmentsdomain.Place{Town: r.to, Address: pick(s.rng, demoAddresses[r.to])},
		Customer:    shipmentsdomain.Party{Name: customer.name, Phone: customer.phone},
		Cargo: shipmentsdomain.Cargo{
			Description: cargo.what, WeightKg: cargo.kg, Value: fmt.Sprintf("%.2f", cargo.etb), Counted: cargo.pieces,
		},
	}
	// Chosen by count, not by rng, so the rest of the demo data is
	// what it was before receivers existed.
	if s.booked++; s.booked%3 == 0 {
		to := demoReceivers[s.booked/3%len(demoReceivers)]
		booking.Receiver = shipmentsdomain.Party{Name: to.name, Phone: to.phone}
	}
	var crew shipmentsapp.Crew
	if driver != noDriver {
		crew.DriverID = s.drivers[driver].ID.String()
	}
	return s.app.Dispatch.Book(ctx, s.office, booking, crew)
}
