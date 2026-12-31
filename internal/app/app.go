// Package app assembles Kiflet from its settings: the providers, the modules, the web
// server and the background workers. The server command and the integration tests both
// build it here, so the tests run the wiring that production runs.
package app

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/http/server"
	alertsapp "github.com/kiflet/backend/internal/modules/alerts/app"
	billingapp "github.com/kiflet/backend/internal/modules/billing/app"
	dataapp "github.com/kiflet/backend/internal/modules/data/app"
	driversyncapp "github.com/kiflet/backend/internal/modules/driversync/app"
	fleetapp "github.com/kiflet/backend/internal/modules/fleet/app"
	identityapp "github.com/kiflet/backend/internal/modules/identity/app"
	identityhttp "github.com/kiflet/backend/internal/modules/identity/http"
	messaginghttp "github.com/kiflet/backend/internal/modules/messaging/http"
	proofapp "github.com/kiflet/backend/internal/modules/proof/app"
	reportsapp "github.com/kiflet/backend/internal/modules/reports/app"
	shipmentsapp "github.com/kiflet/backend/internal/modules/shipments/app"
	trackingapp "github.com/kiflet/backend/internal/modules/tracking/app"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/internal/platform/idempotency"
	"github.com/kiflet/backend/internal/platform/jobs"
	"github.com/kiflet/backend/internal/platform/live"
	"github.com/kiflet/backend/internal/platform/work"
	"github.com/kiflet/backend/pkg/console"
	"github.com/kiflet/backend/pkg/storage"
	"github.com/kiflet/backend/pkg/websocket"
)

// Options change how the app is put together. The zero value is
// production's.
type Options struct {
	// Console is where the stand-in providers print what they would have
	// sent. Nil prints to standard output.
	Console *console.Console
	// NoJobs leaves the periodic jobs out of Run. The integration tests
	// share one database and run a job only when a test calls for it.
	NoJobs bool
}

// App is Kiflet, assembled: the roles its settings name (config.Roles).
type App struct {
	// Jobs are what runs on time, for the tests, and Keeping and Replays what they do and
	// the API relies on: ending the keeping of customers' details, and remembering the
	// answers to keyed requests.
	Jobs    *jobs.Jobs
	Keeping *dataapp.Keeping
	Replays *idempotency.Keys
	// Dispatch books loads and gives them to drivers, for the demo data and the
	// load test's.
	Dispatch *shipmentsapp.Dispatch
	// Moves move them on.
	Moves *shipmentsapp.Moves
	// Proofs are the deliveries recorded, for the demo data.
	Proofs *proofapp.Proofs
	// Vehicles and Drivers are the fleet module's, for the demo data.
	Vehicles *fleetapp.Vehicles
	Drivers  *fleetapp.Drivers
	// Positions and Live are the tracking module's, for the tests.
	Positions *trackingapp.Positions
	Live      *trackingapp.Live
	// Alerts and Checks are the alerts module's, for the tests.
	Alerts *alertsapp.Alerts
	Checks *alertsapp.Checks
	// Plans, Operator, Ledger, Providers and Billing, which is what falls due, are the billing
	// module's, for the demo data and the tests.
	Plans     *billingapp.Plans
	Operator  *billingapp.Operator
	Ledger    *billingapp.Ledger
	Providers billingapp.Providers
	Billing   *billingapp.Jobs
	// DriverSync is the driversync module's, for the demo data and the tests.
	DriverSync *driversyncapp.Sync
	// Access, SignUp and Team are the identity module's: for the load test's
	// phones, and for the demo data's companies and people.
	Access *identityapp.Access
	SignUp *identityapp.SignUp
	Team   *identityapp.Team
	// Work gets queued texts, email and webhooks to their senders.
	Work  *work.Handoff
	web   *server.Server
	roles config.Roles
	// loops are the background work Run does.
	loops []loop
	conns *connections
}

// New builds the app. It refuses stand-in providers in production unless
// the settings allow them.
func New(cfg *config.Config, raw *pgxpool.Pool, log *slog.Logger, opts Options) (*App, error) {
	if err := refuseStandIns(cfg); err != nil {
		return nil, err
	}
	out := opts.Console
	if out == nil {
		out = console.New(os.Stdout, time.Now)
	}
	outside, err := newProviders(cfg, out, log)
	if err != nil {
		return nil, err
	}
	conns, err := connect(cfg, raw, log)
	if err != nil {
		return nil, err
	}
	hub := websocket.NewHub(time.Now, component(log, "live"))
	go hub.Run()

	// The bus writes every event to the outbox when RabbitMQ is there to
	// carry it on; without it nothing would read them.
	bus := events.New(conns.broker != nil, time.Now, log)
	queues := newQueues(cfg.Queues, conns.broker)
	handoff := newHandoff(cfg.Roles, queues, conns, log)
	mods := newModules(cfg, conns.pool, bus, handoff, outside, log)
	tell := tellLoop(cfg, conns.broker, bus, mods.pushes, component(log, "push"))
	carrier := newLive(cfg.Queues, conns, hub, component(log, "live"))
	updates := live.New(carrier, component(log, "live"))
	bus.After("shipment.*", shipmentsapp.NewLive(updates).Changed)
	mods.tracking = newTracking(conns.pool, mods, queues.positions, updates, log)
	mods.alerts = newAlerts(cfg, conns.pool, bus, mods, updates)
	mods.billing = newBilling(cfg, conns.pool, mods, updates, outside.payments, log)
	a, err := parts{
		cfg: cfg, conns: conns, bus: bus, hub: hub, mods: mods, files: outside.storage, log: log,
	}.assemble()
	if err != nil {
		return nil, err
	}
	a.Work = handoff
	w := workers{
		cfg: cfg, conns: conns, live: carrier, queues: queues, tracking: mods.tracking, work: handoff,
		tell: tell, texts: mods.texts, emails: mods.emails, webhooks: mods.webhooks, jobs: a.Jobs,
		noJobs: opts.NoJobs, log: log,
	}
	a.loops = w.loops()
	log.Info("roles", slog.String("roles", cfg.Roles.String()))
	return a, nil
}

// parts are what the app is put together from, once the modules are there.
type parts struct {
	cfg   *config.Config
	conns *connections
	bus   events.Bus
	hub   *websocket.Hub
	mods  modules
	files storage.Storage
	log   *slog.Logger
}

// assemble makes what calls the modules but that no module calls: the operations of the API,
// the timed jobs and the web server.
func (p parts) assemble() (*App, error) {
	cfg, pool, mods, log := p.cfg, p.conns.pool, p.mods, p.log
	version, err := server.Version(cfg.HTTP.DevReload)
	if err != nil {
		return nil, err
	}
	data := newData(cfg, pool, mods, p.files, log)
	fleet := newFleet(cfg, pool, mods, data)
	loads := newShipments(cfg, pool, mods, p.files, log)
	notify := newNotify(cfg, pool, p.bus, mods, log)
	cookies := identityhttp.Cookies{Secure: cfg.SecureCookies()}
	people := newIdentity(cfg, pool, mods, data, cookies, log)
	phones, err := newDriverSync(cfg, pool, mods, version, log)
	if err != nil {
		return nil, err
	}
	keep := upkeep{
		mods: mods, papers: fleet.papers, keeping: data.keeping, outbox: events.NewOutbox(pool),
		keys: idempotency.New(pool, time.Now), conns: p.conns,
		keepCustomers: time.Duration(cfg.RetainShipmentDays) * day, now: time.Now, log: component(log, "jobs"),
	}
	timed := jobs.New(jobs.Deps{
		List: keep.jobs(), DB: pool, Direct: p.conns.direct, Now: time.Now, Log: keep.log,
	})
	self, err := newServer(cfg, mods, version, p.hub.ClientCount)
	if err != nil {
		return nil, err
	}
	running := health{server: self, system: reportsapp.NewSystem(reportsapp.SystemDeps{
		DB: pool, Jobs: timed, Events: keep.outbox, Questions: mods.tickets, Now: time.Now,
	})}
	served := apihttp.Operations(operations{
		alertsOperations: mods.alerts.operations, auditOperations: newAuditLog(cfg, pool, mods),
		billingOperations: mods.billing.operations, dataOperations: data.operations,
		driversyncOperations: phones.operations, customerOperations: newCustomers(cfg, pool, mods, log),
		fleetOperations: fleet.operations, identityOperations: people.operations, notifyOperations: notify.operations,
		integrationsOperations: mods.integrations(cfg.PublicURL),
		messagingOperations:    messaginghttp.New(mods.broadcasts, time.Now),
		proofOperations:        newProofs(cfg, mods, loads),
		reportsOperations:      newReports(cfg, pool, mods, loads, fleet, running),
		shipmentsOperations:    loads.operations, supportOperations: newSupport(cfg, mods),
		tenancyOperations:  newSettings(cfg, mods, notify.wording),
		trackingOperations: mods.tracking.operations(cfg, loads),
	}, apihttp.NewErrors(log))
	srv, err := server.New(server.Deps{
		Config: cfg, Database: pool, Hub: p.hub, Redis: p.conns.redis,
		Operations: served, Noted: phones.operations.Noted, Replays: apihttp.NewReplays(keep.keys, log),
		Sessions: mods.sessions, Cookies: cookies, Keys: mods.keys, Texts: notify.callbacks,
		Payments: mods.billing.callbacks, Simulator: mods.billing.simulator, Now: time.Now, Log: log,
	})
	if err != nil {
		return nil, err
	}
	watchDisk(cfg)
	return &App{
		Jobs: timed, Keeping: data.keeping, Replays: keep.keys,
		Dispatch: loads.dispatch, Moves: mods.moves, Proofs: mods.proofs,
		Vehicles: fleet.vehicles, Drivers: fleet.drivers, Positions: mods.tracking.positions, Live: mods.tracking.live,
		Alerts: mods.alerts.alerts, Checks: mods.alerts.checks,
		Plans: mods.billing.plans, Operator: mods.billing.operator, Ledger: mods.billing.ledger,
		Providers: mods.billing.providers, Billing: mods.billing.jobs,
		DriverSync: phones.sync, Access: mods.access, SignUp: people.signUp, Team: people.team,
		web: srv, roles: cfg.Roles, conns: p.conns,
	}, nil
}

// component is the log of one part of the app, which its lines name.
func component(log *slog.Logger, name string) *slog.Logger {
	return log.With(slog.String("component", name))
}

// Handler serves the driver app and the APIs; in a process without the web
// role, only /healthz, /readyz and /metrics.
func (a *App) Handler() http.Handler {
	if !a.roles.Has("web") {
		return a.web.OpsHandler()
	}
	return a.web.Handler()
}

// Run does the background work of the process's roles until ctx ends:
// passing live updates to its dashboards (web); sending texts, email and
// webhooks, and writing GPS fixes (worker); the periodic jobs (scheduler);
// publishing the event outbox (relay). It returns once each has finished
// what it had in hand. Texts and email taken but not started are handed
// back, for the next start to send at once.
func (a *App) Run(ctx context.Context) {
	// The queues and the timed jobs serve every company.
	ctx = database.ForEveryCompany(ctx)
	var wg sync.WaitGroup
	for _, run := range a.loops {
		wg.Go(func() { run(ctx) })
	}
	wg.Wait()
}

// Close lets go of what New connected to, once Run has returned.
func (a *App) Close() { a.conns.close() }
