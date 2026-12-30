package app

import (
	"log/slog"
	"time"

	apihttp "github.com/kiflet/backend/internal/http"
	alertsapp "github.com/kiflet/backend/internal/modules/alerts/app"
	alertshttp "github.com/kiflet/backend/internal/modules/alerts/http"
	auditapp "github.com/kiflet/backend/internal/modules/audit/app"
	audithttp "github.com/kiflet/backend/internal/modules/audit/http"
	billingapp "github.com/kiflet/backend/internal/modules/billing/app"
	billingdomain "github.com/kiflet/backend/internal/modules/billing/domain"
	billinghttp "github.com/kiflet/backend/internal/modules/billing/http"
	customerapp "github.com/kiflet/backend/internal/modules/customer/app"
	customerhttp "github.com/kiflet/backend/internal/modules/customer/http"
	driversyncapp "github.com/kiflet/backend/internal/modules/driversync/app"
	driversynchttp "github.com/kiflet/backend/internal/modules/driversync/http"
	fleetapp "github.com/kiflet/backend/internal/modules/fleet/app"
	fleethttp "github.com/kiflet/backend/internal/modules/fleet/http"
	identityapp "github.com/kiflet/backend/internal/modules/identity/app"
	identityhttp "github.com/kiflet/backend/internal/modules/identity/http"
	integrationsapp "github.com/kiflet/backend/internal/modules/integrations/app"
	integrationshttp "github.com/kiflet/backend/internal/modules/integrations/http"
	messagingapp "github.com/kiflet/backend/internal/modules/messaging/app"
	messaginghttp "github.com/kiflet/backend/internal/modules/messaging/http"
	notifyapp "github.com/kiflet/backend/internal/modules/notify/app"
	notifydomain "github.com/kiflet/backend/internal/modules/notify/domain"
	notifyhttp "github.com/kiflet/backend/internal/modules/notify/http"
	proofapp "github.com/kiflet/backend/internal/modules/proof/app"
	proofhttp "github.com/kiflet/backend/internal/modules/proof/http"
	reportsapp "github.com/kiflet/backend/internal/modules/reports/app"
	reportshttp "github.com/kiflet/backend/internal/modules/reports/http"
	shipmentsapp "github.com/kiflet/backend/internal/modules/shipments/app"
	shipmentshttp "github.com/kiflet/backend/internal/modules/shipments/http"
	supportapp "github.com/kiflet/backend/internal/modules/support/app"
	supportdomain "github.com/kiflet/backend/internal/modules/support/domain"
	supporthttp "github.com/kiflet/backend/internal/modules/support/http"
	"github.com/kiflet/backend/internal/modules/tenancy"
	tenancyapp "github.com/kiflet/backend/internal/modules/tenancy/app"
	tenancyhttp "github.com/kiflet/backend/internal/modules/tenancy/http"
	trackingapp "github.com/kiflet/backend/internal/modules/tracking/app"
	trackinghttp "github.com/kiflet/backend/internal/modules/tracking/http"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/internal/platform/live"
	"github.com/kiflet/backend/internal/platform/work"
	"github.com/kiflet/backend/internal/service"
	"github.com/kiflet/backend/internal/web"
	"github.com/kiflet/backend/pkg/storage"
)

// modules are the ones of docs/architecture.md, section 4, that have moved
// out of internal/service.
type modules struct {
	audit     *auditapp.Log
	companies *tenancyapp.Companies
	sessions  *identityapp.Sessions
	codes     *identityapp.Codes
	access    *identityapp.Access
	accounts  *identityapp.Accounts
	users     identityapp.Users
	// plans say what each company may do on its plan.
	plans      *billingapp.Accounts
	shipments  shipmentsapp.Service
	moves      *shipmentsapp.Moves
	notes      *shipmentsapp.Notes
	feed       *driversyncapp.Feed
	phones     *driversyncapp.Phones
	uploads    *proofapp.Uploads
	proofs     *proofapp.Proofs
	broadcasts *messagingapp.Broadcasts
	keys       *integrationsapp.Keys
	webhooks   *integrationsapp.Webhooks
	pushes     *notifyapp.Pushes
	texts      *notifyapp.Texts
	emails     *notifyapp.Emails
	tickets    *supportapp.Tickets
	// These need the queue or the live updates, so New adds them.
	tracking trackingModule
	alerts   alertsModule
	billing  billingModule
}

func newModules(
	cfg *config.Config, pool *database.Pool, bus events.Bus, handoff *work.Handoff, outside providers, log *slog.Logger,
) modules {
	auditLog := auditapp.NewLog(log)
	m := modules{
		audit:     auditLog,
		companies: tenancyapp.NewCompanies(tenancyapp.CompaniesDeps{DB: pool, Audit: auditLog}),
		sessions: identityapp.NewSessions(identityapp.SessionsDeps{
			DB: pool, Now: time.Now, SupportEmail: cfg.Support.Email, Log: log,
		}),
		users:     identityapp.NewUsers(pool),
		shipments: shipmentsapp.New(bus),
		feed:      driversyncapp.NewFeed(pool, bus, time.Now),
		phones:    driversyncapp.NewPhones(pool, time.Now),
		uploads: proofapp.NewUploads(proofapp.UploadsDeps{
			DB: pool, Files: outside.storage, Secret: cfg.Secret, Site: cfg.PublicURL, Now: time.Now,
		}),
	}
	m.plans = billingapp.NewAccounts(m.users, time.Now)
	m.pushes = notifyapp.NewPushes(notifyapp.PushesDeps{
		DB: pool, Sender: outside.push, Sessions: m.sessions, Drivers: m.users, Loads: m.shipments,
		Location: cfg.Timezone, Now: time.Now, Log: component(log, "push"),
	})
	m.texts = notifyapp.NewTexts(notifyapp.TextsDeps{
		DB: pool, Provider: outside.sms, Work: handoff, Allowances: m.plans,
		Now: time.Now, Log: log,
	})
	m.moves = shipmentsapp.NewMoves(shipmentsapp.MovesDeps{
		DB: pool, Loads: m.shipments, Companies: m.companies, Now: time.Now, Zone: cfg.Timezone,
	})
	m.proofs = proofapp.NewProofs(proofapp.ProofsDeps{
		DB: pool, Loads: m.shipments, Moves: m.moves, Companies: m.companies, Uploads: m.uploads,
		Files: outside.storage, Audit: auditLog, Now: time.Now, Log: component(log, "proof"),
	})
	m.notes = shipmentsapp.NewNotes(shipmentsapp.NotesDeps{
		DB: pool, Loads: m.shipments, Companies: m.companies, People: m.users, Phones: m.phones, Texts: m.texts,
		Now: time.Now,
	})
	m.broadcasts = messagingapp.NewBroadcasts(messagingapp.Deps{
		DB: pool, Companies: m.companies, Texts: m.texts, Bus: bus, Audit: auditLog, Now: time.Now,
	})
	m.keys = integrationsapp.NewKeys(integrationsapp.KeysDeps{
		DB: pool, Companies: m.companies, Audit: auditLog, SupportEmail: cfg.Support.Email,
		Log: component(log, "api keys"),
	})
	m.webhooks = integrationsapp.NewWebhooks(integrationsapp.WebhooksDeps{
		DB: pool, Companies: m.companies, Audit: auditLog, Work: handoff, Log: component(log, "webhooks"),
		Product: cfg.AppName, Site: cfg.PublicURL, Anywhere: cfg.PrivateWebhooks, Now: time.Now,
	})
	bus.Within("shipment.*", m.webhooks.Follow)
	m.emails = notifyapp.NewEmails(notifyapp.EmailsDeps{
		DB: pool, Sender: outside.mail, Work: handoff, AppName: cfg.AppName, Now: time.Now, Log: log,
	})
	m.tickets = supportapp.NewTickets(pool, m.emails, supportdomain.Words{Product: cfg.AppName, Site: cfg.PublicURL})
	m.codes = identityapp.NewCodes(identityapp.CodesDeps{
		DB: pool, Texts: m.texts, Secret: cfg.Secret, PerDay: cfg.SMS.CodesPerDay, Now: time.Now, Log: log,
	})
	m.access = identityapp.NewAccess(identityapp.AccessDeps{
		DB: pool, Sessions: m.sessions, Codes: m.codes, Companies: m.companies, Audit: auditLog,
		Texts: m.texts, Emails: m.emails, Now: time.Now,
		Names: names(cfg),
	})
	m.accounts = identityapp.NewAccounts(pool, m.access)
	return m
}

// forServices are the modules that internal/service calls.
func (m modules) forServices() service.Deps {
	return service.Deps{
		Audit: m.audit, Companies: m.companies, Sessions: m.sessions, Codes: m.codes, Access: m.access, Users: m.users,
		Feed: m.feed, Phones: m.phones,
		Pushes: m.pushes, Texts: m.texts, Emails: m.emails, Proofs: m.proofs, Uploads: m.uploads, Tickets: m.tickets,
		Partitions: m.tracking.partitions, Broadcasts: m.broadcasts, Webhooks: m.webhooks,
		Alerts: m.alerts.alerts, Checks: m.alerts.checks, Billing: m.billing.jobs,
	}
}

// forWeb is what the web server needs of the modules, but for what is made after them.
func (m modules) forWeb() web.Modules {
	return web.Modules{
		Keys:     m.keys,
		Payments: m.billing.callbacks, Simulator: m.billing.simulator,
		Sessions: m.sessions, Access: m.access,
	}
}

// integrations are the operations of the API about a company's keys and webhooks.
func (m modules) integrations(site string) *integrationsOperations {
	return integrationshttp.New(integrationshttp.Deps{
		Keys: m.keys, Webhooks: m.webhooks, Messages: m.webhooks, Site: site,
	})
}

// names are what the identity module's texts and email call the product.
func names(cfg *config.Config) identityapp.Names {
	return identityapp.Names{App: cfg.AppName, Site: cfg.PublicURL, SupportEmail: cfg.Support.Email}
}

// fleetModule is the fleet module's use cases and its operations.
type fleetModule struct {
	vehicles   *fleetapp.Vehicles
	drivers    *fleetapp.Drivers
	papers     *fleetapp.Papers
	operations *fleethttp.Handler
}

// newFleet makes the fleet module. It needs what removes a person's details, still in
// internal/service, so it is made after that.
func newFleet(cfg *config.Config, pool *database.Pool, mods modules, svc *service.Services) fleetModule {
	today := func() time.Time { return time.Now().In(cfg.Timezone) }
	carried := shipmentsapp.NewCarried(pool)
	f := fleetModule{
		vehicles: fleetapp.NewVehicles(fleetapp.VehiclesDeps{
			DB: pool, Audit: mods.audit, Alerts: mods.alerts.alerts, Standing: mods.plans, Loads: carried,
			Today: today,
		}),
		drivers: fleetapp.NewDrivers(fleetapp.DriversDeps{
			DB: pool, Accounts: mods.accounts, Access: mods.access, Details: svc.Data, People: mods.users,
			Companies: mods.companies, Places: mods.plans, Work: carried, Trail: mods.tracking.fleet,
			Phones: mods.phones, Alerts: mods.alerts.alerts, Texts: mods.texts, Audit: mods.audit,
			Site: cfg.PublicURL, Today: today,
		}),
		papers: fleetapp.NewPapers(fleetapp.PapersDeps{
			DB: pool, Audit: mods.audit, Alerts: mods.alerts.alerts, People: mods.users,
			Companies: mods.companies, Texts: mods.texts, Today: today,
		}),
	}
	f.operations = fleethttp.New(fleethttp.Deps{
		Vehicles: f.vehicles, Drivers: f.drivers, Directory: f.drivers, Crew: f.drivers, Papers: f.papers,
		Site: cfg.PublicURL, Today: today,
		ReadOnly: readOnly,
	})
	return f
}

// shipmentsModule is what the office does with its loads, and its operations.
type shipmentsModule struct {
	dispatch   *shipmentsapp.Dispatch
	operations *shipmentshttp.Handler
}

// newShipments makes the part of the shipments module that needs where the trucks are.
func newShipments(
	cfg *config.Config, pool *database.Pool, mods modules, files storage.Storage, log *slog.Logger,
) shipmentsModule {
	d := shipmentsapp.NewDispatch(shipmentsapp.DispatchDeps{
		DB: pool, Loads: mods.shipments, Companies: mods.companies, Standing: mods.plans, Fleet: fleetapp.Fleet{},
		Audit: mods.audit, Now: time.Now, Zone: cfg.Timezone,
	})
	board := shipmentsapp.NewBoard(shipmentsapp.BoardDeps{
		DB: pool, Loads: mods.shipments, Fleet: fleetapp.Fleet{},
		Today: func() time.Time { return time.Now().In(cfg.Timezone) },
	})
	papers := shipmentsapp.NewPapers(shipmentsapp.PapersDeps{
		DB: pool, Loads: mods.shipments, Standing: mods.plans, Files: files, Audit: mods.audit, Log: log,
	})
	page := shipmentsapp.NewPage(shipmentsapp.PageDeps{
		DB: pool, Companies: mods.companies, People: mods.users, Phones: mods.phones,
		Fleet: fleetapp.Fleet{}, Papers: papers, Deliveries: mods.proofs, Trail: mods.tracking.trips,
	})
	return shipmentsModule{dispatch: d, operations: shipmentshttp.New(shipmentshttp.Deps{
		Board: board, Views: shipmentsapp.NewViews(pool), Positions: mods.tracking.fleet,
		Bookings: d, Imports: d, Assignments: d, Moves: mods.moves, Notes: mods.notes, Papers: papers, Page: page,
		ReadOnly: readOnly, Site: cfg.PublicURL, Now: time.Now, Zone: cfg.Timezone,
	})}
}

// trackingModule is where the trucks are and have been.
type trackingModule struct {
	positions  *trackingapp.Positions
	live       *trackingapp.Live
	trips      *trackingapp.Trips
	fleet      *trackingapp.Map
	partitions *trackingapp.Partitions
}

// newTracking makes the tracking module. queue is nil when the app works without
// RabbitMQ.
func newTracking(
	pool *database.Pool, mods modules, queue trackingapp.Queue, updates *live.Updates, log *slog.Logger,
) trackingModule {
	moved := trackingapp.NewLive(updates)
	return trackingModule{
		live: moved,
		positions: trackingapp.NewPositions(trackingapp.PositionsDeps{
			DB: pool, Queue: queue, Live: moved, Now: time.Now, Log: component(log, "tracking"),
		}),
		trips:      trackingapp.NewTrips(pool, time.Now),
		fleet:      trackingapp.NewMap(pool, mods.companies),
		partitions: trackingapp.NewPartitions(pool),
	}
}

// alertsModule is what the companies' offices are told of, and its operations.
type alertsModule struct {
	alerts     *alertsapp.Alerts
	checks     *alertsapp.Checks
	inbox      *alertsapp.Inbox
	operations *alertshttp.Handler
}

// newAlerts makes the alerts module, and has it told of what happens to loads and of
// companies that are out of texts.
func newAlerts(
	cfg *config.Config, pool *database.Pool, bus events.Bus, mods modules, updates *live.Updates,
) alertsModule {
	raised := alertsapp.New(alertsapp.Deps{
		DB: pool, Deliveries: mods.proofs, Texts: mods.texts, Emails: mods.emails, Dashboards: updates,
		Product: cfg.AppName, Site: cfg.PublicURL, Zone: cfg.Timezone, Now: time.Now,
	})
	bus.Within("shipment.*", raised.Follow)
	mods.texts.WhenPaused(raised.TextsPaused)
	inbox := alertsapp.NewInbox(pool, cfg.Timezone, time.Now)
	return alertsModule{
		alerts: raised, inbox: inbox,
		checks: alertsapp.NewChecks(alertsapp.ChecksDeps{
			DB: pool, Alerts: raised, Zone: cfg.Timezone, Now: time.Now,
		}),
		operations: alertshttp.New(inbox, alertsapp.NewSettings(pool, mods.companies, mods.audit)),
	}
}

// operations are the module's, which find a load as the office does.
func (t trackingModule) operations(cfg *config.Config, loads shipmentsModule) *trackinghttp.Handler {
	return trackinghttp.New(trackinghttp.Deps{
		Loads: loads.dispatch, Trips: t.trips, Map: t.fleet, Now: time.Now, Zone: cfg.Timezone,
	})
}

// driversyncModule is the driver app's sync, and its operations.
type driversyncModule struct {
	sync       *driversyncapp.Sync
	operations *driversynchttp.Handler
}

// newDriverSync makes the part of the driversync module that calls the others. version is
// the server's.
func newDriverSync(
	cfg *config.Config, pool *database.Pool, mods modules, version string, log *slog.Logger,
) (driversyncModule, error) {
	s := driversyncapp.NewSync(driversyncapp.SyncDeps{
		DB: pool, Phones: mods.phones, Moves: mods.moves, Notes: mods.notes, Proofs: mods.proofs,
		Positions: mods.tracking.positions, Loads: mods.shipments, Fleet: fleetapp.Fleet{}, People: mods.users,
		Companies: mods.companies, Broadcasts: mods.broadcasts, Alerts: mods.alerts.alerts, SMSNumber: cfg.SMS.Number,
		Now: time.Now, Log: component(log, "driversync"),
	})
	phone := cfg.DriverApp
	ops, err := driversynchttp.New(driversynchttp.Deps{
		Syncs: s, Reports: mods.phones, Now: time.Now,
		Setup: driversynchttp.Setup{
			AppName: cfg.AppName, Version: version,
			SMSNumber: cfg.SMS.Number, SMSCommands: notifydomain.ReportTemplates(),
			TileURL: phone.Map.TileURL, TileCredit: phone.Map.TileAttribution,
			MapStyle: phone.Map.StyleURL, MapStyleDark: phone.Map.StyleDarkURL,
			MinimumVersion: phone.Minimum, RecommendedVersion: phone.Recommended,
		},
	})
	return driversyncModule{sync: s, operations: ops}, err
}

// newProofs makes the proof module's operations.
func newProofs(cfg *config.Config, mods modules, loads shipmentsModule) *proofhttp.Handler {
	return proofhttp.New(proofhttp.Deps{
		Loads: loads.dispatch, Proofs: mods.proofs, Uploads: mods.uploads, Site: cfg.PublicURL,
	})
}

// newCustomers makes the customer module's operations.
func newCustomers(
	cfg *config.Config, pool *database.Pool, mods modules, log *slog.Logger,
) *customerhttp.Handler {
	return customerhttp.New(customerhttp.Deps{
		Tracking: customerapp.NewTracking(customerapp.TrackingDeps{
			DB: pool, Loads: mods.shipments, Companies: mods.companies, Trail: mods.tracking.trips,
			Now: time.Now, Log: log,
		}),
		Lookups: customerapp.NewLookups(customerapp.LookupsDeps{
			DB: pool, Loads: mods.shipments, Codes: mods.codes, Secret: cfg.Secret, AppName: cfg.AppName, Now: time.Now,
		}),
		Confirmations: customerapp.NewConfirmations(customerapp.ConfirmationsDeps{
			DB: pool, Loads: mods.shipments, Companies: mods.companies, Proofs: mods.proofs, Now: time.Now, Log: log,
		}),
		SecureCookies: cfg.SecureCookies(),
	})
}

// notifyModule is the notify module's operations, the SMS provider's calls and
// the words of the texts about loads.
type notifyModule struct {
	wording    notifydomain.Wording
	operations *notifyhttp.Handler
	callbacks  *notifyhttp.Callbacks
}

// newNotify makes what of the notify module needs shipments: the texts from
// drivers. It subscribes the texts about a load to what happens to it, after
// internal/service's own subscribers.
func newNotify(
	cfg *config.Config, pool *database.Pool, bus events.Bus, mods modules, log *slog.Logger,
) notifyModule {
	wording := notifydomain.Wording{
		Site: cfg.PublicURL, Number: cfg.SMS.Number, Location: cfg.Timezone, Now: time.Now,
	}
	loadTexts := notifyapp.NewLoadTexts(notifyapp.LoadTextsDeps{
		Texts: mods.texts, Drivers: mods.users, Companies: mods.companies, Wording: wording,
	})
	bus.Within("shipment.*", loadTexts.Changed)
	inbox := notifyapp.NewInbox(notifyapp.InboxDeps{
		DB: pool, Texts: mods.texts, People: mods.users, Loads: mods.shipments, Moves: mods.moves,
		Now: time.Now, Log: log,
	})
	standIn := cfg.SMS.Provider == config.Mock
	return notifyModule{
		wording: wording,
		operations: notifyhttp.New(notifyhttp.Deps{
			Log: mods.texts, Inbox: inbox, Phones: mods.pushes, Number: cfg.SMS.Number, StandIn: standIn,
		}),
		callbacks: notifyhttp.NewCallbacks(notifyhttp.CallbacksDeps{
			Reports: mods.texts, Inbox: inbox, Secret: cfg.SMS.InboundSecret, StandIn: standIn, Log: log,
		}),
	}
}

// newSupport makes the support module's operations.
func newSupport(cfg *config.Config, mods modules) *supporthttp.Handler {
	return supporthttp.New(mods.tickets, api.Support{
		Phone: cfg.Support.Phone, Telegram: cfg.Support.Telegram, Email: cfg.Support.Email, Hours: cfg.Support.Hours,
		DriverAppUrl: cfg.PublicURL + "/driver", SmsNumber: cfg.SMS.Number,
	})
}

// newReports makes the reports module's operations.
func newReports(
	cfg *config.Config, pool *database.Pool, mods modules, loads shipmentsModule, fleet fleetModule,
) *reportshttp.Handler {
	today := func() time.Time { return time.Now().In(cfg.Timezone) }
	return reportshttp.New(reportshttp.Deps{
		Reports: reportsapp.NewReports(pool, fleetapp.Fleet{}, today),
		Loads:   loads.operations, Crew: fleet.operations, Alerts: mods.alerts.operations,
		DriverApp: cfg.PublicURL + "/driver",
	})
}

// newAuditLog makes the audit module's operations, which name people and
// companies.
func newAuditLog(cfg *config.Config, pool *database.Pool, mods modules) *audithttp.Handler {
	return audithttp.New(audithttp.Deps{
		Log:  auditapp.NewReader(auditapp.ReaderDeps{DB: pool, People: mods.users, Companies: mods.companies}),
		Zone: cfg.Timezone,
	})
}

// newSettings makes the tenancy module's operations. The settings page shows
// what the notify module's texts say.
func newSettings(cfg *config.Config, mods modules, wording notifydomain.Wording) *tenancyhttp.Handler {
	return tenancyhttp.New(tenancyhttp.Deps{
		Companies: mods.companies,
		Previews: func(c tenancy.Company) []tenancyhttp.Preview {
			var out []tenancyhttp.Preview
			for _, p := range wording.Previews(c) {
				out = append(out, tenancyhttp.Preview{
					Text: string(p.Text), Language: p.Language, Body: p.Body, Characters: p.Characters, Parts: p.Parts,
				})
			}
			return out
		},
		PlanName:  billingdomain.PlanName,
		DriverApp: cfg.PublicURL + "/driver",
		KeptDays:  cfg.RetainShipmentDays,
	})
}

// operations are the API's operations that the modules implement.
type operations struct {
	apihttp.NotMoved
	*alertsOperations
	*auditOperations
	*billingOperations
	*customerOperations
	*driversyncOperations
	*fleetOperations
	*identityOperations
	*integrationsOperations
	*messagingOperations
	*notifyOperations
	*proofOperations
	*reportsOperations
	*shipmentsOperations
	*supportOperations
	*tenancyOperations
	*trackingOperations
}

// These name the modules' Handlers, since each module's type has that name.
type (
	alertsOperations       = alertshttp.Handler
	auditOperations        = audithttp.Handler
	billingOperations      = billinghttp.Handler
	customerOperations     = customerhttp.Handler
	driversyncOperations   = driversynchttp.Handler
	fleetOperations        = fleethttp.Handler
	identityOperations     = identityhttp.Handler
	integrationsOperations = integrationshttp.Handler
	messagingOperations    = messaginghttp.Handler
	notifyOperations       = notifyhttp.Handler
	proofOperations        = proofhttp.Handler
	reportsOperations      = reportshttp.Handler
	shipmentsOperations    = shipmentshttp.Handler
	supportOperations      = supporthttp.Handler
	tenancyOperations      = tenancyhttp.Handler
	trackingOperations     = trackinghttp.Handler
)

// settings are what the business services need of the deployment's.
func settings(cfg *config.Config) service.Settings {
	return service.Settings{
		AppName:         cfg.AppName,
		BaseURL:         cfg.PublicURL,
		Location:        cfg.Timezone,
		Secret:          cfg.Secret,
		RetainShipments: time.Duration(cfg.RetainShipmentDays) * 24 * time.Hour,
	}
}
