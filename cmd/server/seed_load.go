package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kiflet/backend/internal/app"
	fleetapp "github.com/kiflet/backend/internal/modules/fleet/app"
	"github.com/kiflet/backend/internal/modules/identity"
	identityapp "github.com/kiflet/backend/internal/modules/identity/app"
	identitydomain "github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/shipments"
	shipmentsapp "github.com/kiflet/backend/internal/modules/shipments/app"
	shipmentsdomain "github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/hash"
)

// loadPIN is every load-test driver's PIN.
const loadPIN = "4826"

// loadPhone is what tests/load/sync.js plays: a driver on the road, signed
// in on a phone.
type loadPhone struct {
	Token      string  `json:"token"`
	ShipmentID string  `json:"shipment_id"`
	Lat        float64 `json:"lat"`
	Lng        float64 `json:"lng"`
}

// The road the load test's trucks are on, Addis Ababa to Adama.
var loadFrom, loadTo = point{9.0108, 38.7613}, point{8.5400, 39.2700}

// seedLoad is `server seed-load`.
func seedLoad(ctx context.Context, cfg *config.Config, log *slog.Logger, args []string) error {
	return withMigrated(ctx, cfg, log, func(pool *pgxpool.Pool) error {
		return makeLoad(database.ForEveryCompany(ctx), cfg, pool, log, args)
	})
}

// loadSize is what `server seed-load` was asked for.
type loadSize struct {
	companies, drivers int
	out                string
}

// loadArgs reads the command's arguments. It refuses unless --on names the
// host of PUBLIC_URL, so it isn't run against the wrong site by mistake.
func loadArgs(publicURL string, args []string) (loadSize, error) {
	var size loadSize
	fs := flag.NewFlagSet("seed-load", flag.ContinueOnError)
	fs.IntVar(&size.companies, "companies", 60, "companies to make")
	fs.IntVar(&size.drivers, "drivers", 200, "drivers in each company")
	fs.StringVar(&size.out, "out", "-", "where to write the phones, - for standard output")
	on := fs.String("on", "", "the host of PUBLIC_URL, to confirm the site")
	if err := fs.Parse(args); err != nil {
		return loadSize{}, err
	}
	u, err := url.Parse(publicURL)
	if err != nil {
		return loadSize{}, fmt.Errorf("seed-load: PUBLIC_URL: %w", err)
	}
	if *on == "" || *on != u.Hostname() {
		return loadSize{}, fmt.Errorf("seed-load adds %d drivers to this site's data: confirm it with --on=%s",
			size.companies*size.drivers, u.Hostname())
	}
	if size.companies < 1 || size.drivers < 1 || size.companies > 9_000 || size.drivers > 999 {
		return loadSize{}, errors.New("seed-load: from 1 to 9000 companies of 1 to 999 drivers")
	}
	return size, nil
}

// makeLoad makes a load test's companies, drivers and shipments on the
// road, signs every driver in, and writes their tokens and shipments as
// JSON to --out for k6 (tests/load).
func makeLoad(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, log *slog.Logger, args []string) error {
	size, err := loadArgs(cfg.PublicURL, args)
	if err != nil {
		return err
	}
	exists, err := hasAccount(ctx, pool, "load-1@kiflet.test")
	if err != nil {
		return err
	}
	if exists {
		return errors.New("seed-load: the load test's companies are here already (load-1@kiflet.test)")
	}
	a, err := app.New(cfg, pool, log, app.Options{NoJobs: true})
	if err != nil {
		return err
	}
	defer a.Close()
	pin, err := hash.PIN(loadPIN)
	if err != nil {
		return err
	}
	// Made before the companies, so that a place that can't be written to is known first.
	out := os.Stdout
	if size.out != "-" {
		if out, err = os.Create(size.out); err != nil {
			return err
		}
	}
	phones, err := (&loader{app: a, pool: pool, log: log, pin: pin}).companies(ctx, size)
	if err == nil {
		err = json.NewEncoder(out).Encode(phones)
	}
	if out != os.Stdout {
		err = errors.Join(err, out.Close())
	}
	return err
}

// loader makes the load test's companies.
type loader struct {
	app  *app.App
	pool *pgxpool.Pool
	log  *slog.Logger
	// pin is every driver's, hashed.
	pin string
}

// companies makes them all, eight at a time, and returns their drivers' phones.
func (l *loader) companies(ctx context.Context, size loadSize) ([]loadPhone, error) {
	var (
		mu     sync.Mutex
		phones []loadPhone
		errs   []error
		wg     sync.WaitGroup
		slots  = make(chan struct{}, 8)
		start  = time.Now()
	)
	for n := 1; n <= size.companies && ctx.Err() == nil; n++ {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			made, err := l.company(ctx, n, size.drivers)
			mu.Lock()
			defer mu.Unlock()
			phones = append(phones, made...)
			if err != nil {
				errs = append(errs, fmt.Errorf("company %d: %w", n, err))
			}
			l.log.InfoContext(ctx, "load test company",
				slog.Int("company", n), slog.Int("phones", len(phones)), slog.Duration("took", time.Since(start)))
		})
	}
	wg.Wait()
	return phones, errors.Join(append(errs, ctx.Err())...)
}

// loadClient is where the load test's people sign in from.
var loadClient = identity.ClientInfo{IP: "127.0.0.1", UserAgent: "seed-load"}

// company makes one on the Enterprise plan, with its drivers each on the road
// and signed in.
func (l *loader) company(ctx context.Context, n, drivers int) ([]loadPhone, error) {
	res, err := l.app.SignUp.Register(ctx, identitydomain.SignUp{
		Company: fmt.Sprintf("Load Freight %d", n), City: "Addis Ababa", Password: "load-test-password-1",
		Admin: identitydomain.Details{
			Name: "Load Admin", Email: fmt.Sprintf("load-%d@kiflet.test", n), Phone: loadPhoneNumber(n, 0),
		},
	}, loadClient)
	if err != nil {
		return nil, err
	}
	office := res.Principal.Actor(identity.SourceDashboard, loadClient.IP, loadClient.UserAgent)
	if _, err := l.pool.Exec(ctx, `UPDATE tenants
		SET plan = 'enterprise', max_drivers = $2, sms_quota = 1000000, sms_month_quota = 1000000, trial_ends_at = NULL
		WHERE id = $1`, office.TenantID, drivers); err != nil {
		return nil, err
	}
	phones := make([]loadPhone, 0, drivers)
	for d := 1; d <= drivers; d++ {
		// Somewhere along the road, so that the trucks spread out.
		at := loadFrom.between(loadTo, float64(d)/float64(drivers+1))
		phone, err := l.driver(ctx, office, n, d, at)
		if err != nil {
			return phones, fmt.Errorf("driver %d: %w", d, err)
		}
		phones = append(phones, phone)
	}
	return phones, nil
}

// driver adds a company's driver with a load on the road, and signs them in.
func (l *loader) driver(ctx context.Context, office identity.Actor, company, n int, at point) (loadPhone, error) {
	number := loadPhoneNumber(company, n)
	added, err := l.app.Drivers.Add(ctx, office, fleetapp.DriverDetails{
		Name: fmt.Sprintf("Load Driver %d-%d", company, n), Phone: number,
	})
	if err != nil {
		return loadPhone{}, err
	}
	if err := identityapp.NewUsers(l.pool).SetPIN(ctx, l.pool, added.ID, l.pin); err != nil {
		return loadPhone{}, err
	}
	load, err := l.app.Dispatch.Book(ctx, office, shipmentsdomain.Booking{
		Origin: shipmentsdomain.Place{
			Town: "Addis Ababa", Address: "Merkato", Pin: &shipmentsdomain.Pin{Lat: loadFrom.lat, Lng: loadFrom.lng},
		},
		Destination: shipmentsdomain.Place{
			Town: "Adama", Address: "Main road", Pin: &shipmentsdomain.Pin{Lat: loadTo.lat, Lng: loadTo.lng},
		},
		Customer: shipmentsdomain.Party{Name: "Load Customer", Phone: loadPhoneNumber(company, 0)},
		Cargo:    shipmentsdomain.Cargo{Description: "Teff", WeightKg: 1000},
	}, shipmentsapp.Crew{DriverID: added.ID.String()})
	if err != nil {
		return loadPhone{}, fmt.Errorf("shipment: %w", err)
	}
	left := shipments.StatusChange{Status: shipmentsdomain.StatusInTransit}
	if _, err := l.app.Moves.Change(ctx, onPhone(added.Account, office.TenantID), load.ID, nil, left); err != nil {
		return loadPhone{}, fmt.Errorf("depart: %w", err)
	}
	login, err := l.app.Access.SignInDriver(ctx, number, loadPIN, loadClient)
	if err != nil {
		return loadPhone{}, fmt.Errorf("sign in: %w", err)
	}
	return loadPhone{Token: login.Token, ShipmentID: load.ID.String(), Lat: at.lat, Lng: at.lng}, nil
}

// loadPhoneNumber is a load-test number: 098, the company, the driver (0 is
// the company's admin). Their texts go wherever the site's SMS provider
// sends them: the sandbox, on staging.
func loadPhoneNumber(company, driver int) string {
	return fmt.Sprintf("098%04d%03d", company, driver)
}
