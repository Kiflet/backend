package app

import (
	"log/slog"
	"time"

	apihttp "github.com/kiflet/backend/internal/http"
	auditapp "github.com/kiflet/backend/internal/modules/audit/app"
	driversyncapp "github.com/kiflet/backend/internal/modules/driversync/app"
	fleetapp "github.com/kiflet/backend/internal/modules/fleet/app"
	fleethttp "github.com/kiflet/backend/internal/modules/fleet/http"
	"github.com/kiflet/backend/internal/modules/identity"
	identityapp "github.com/kiflet/backend/internal/modules/identity/app"
	notifyapp "github.com/kiflet/backend/internal/modules/notify/app"
	notifydomain "github.com/kiflet/backend/internal/modules/notify/domain"
	notifyhttp "github.com/kiflet/backend/internal/modules/notify/http"
	proofapp "github.com/kiflet/backend/internal/modules/proof/app"
	shipmentsapp "github.com/kiflet/backend/internal/modules/shipments/app"
	tenancyapp "github.com/kiflet/backend/internal/modules/tenancy/app"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/internal/platform/work"
	"github.com/kiflet/backend/internal/service"
)

// modules are the ones of docs/architecture.md, section 4, that have moved
// out of internal/service.
type modules struct {
	audit      *auditapp.Service
	tenancy    tenancyapp.Service
	sessions   *identityapp.Sessions
	codes      *identityapp.Codes
	links      identityapp.Links
	signups    identityapp.Signups
	users      identityapp.Users
	shipments  shipmentsapp.Service
	driversync *driversyncapp.Service
	uploads    *proofapp.Uploads
	pushes     *notifyapp.Pushes
	texts      *notifyapp.Texts
	emails     *notifyapp.Emails
}

func newModules(
	cfg *config.Config, pool *database.Pool, bus events.Bus, handoff *work.Handoff, outside providers, log *slog.Logger,
) modules {
	m := modules{
		audit:      auditapp.New(pool, log),
		tenancy:    tenancyapp.New(),
		sessions:   identityapp.NewSessions(pool, nil, cfg.Support.Email),
		codes:      identityapp.NewCodes(pool, cfg.Secret, nil),
		links:      identityapp.NewLinks(pool),
		signups:    identityapp.NewSignups(pool),
		users:      identityapp.NewUsers(pool),
		shipments:  shipmentsapp.New(bus),
		driversync: driversyncapp.New(pool, bus),
		uploads:    proofapp.NewUploads(pool, outside.storage, cfg.Secret, cfg.PublicURL),
	}
	m.pushes = notifyapp.NewPushes(notifyapp.PushesDeps{
		DB: pool, Sender: outside.push, Sessions: m.sessions, Drivers: m.users, Loads: m.shipments,
		Location: cfg.Timezone, Now: time.Now, Log: component(log, "push"),
	})
	m.texts = notifyapp.NewTexts(notifyapp.TextsDeps{
		DB: pool, Provider: outside.sms, Work: handoff, Allowances: service.TextAllowances{Companies: m.tenancy},
		Now: time.Now, Log: log,
	})
	m.emails = notifyapp.NewEmails(notifyapp.EmailsDeps{
		DB: pool, Sender: outside.mail, Work: handoff, AppName: cfg.AppName, Now: time.Now, Log: log,
	})
	return m
}

// fleetModule is the fleet module's use cases and its operations.
type fleetModule struct {
	vehicles   *fleetapp.Vehicles
	papers     *fleetapp.Papers
	operations *fleethttp.Handler
}

// newFleet makes the fleet module. It needs alerts, billing, texts and
// shipments, which are still in internal/service, so it is made after them.
func newFleet(cfg *config.Config, pool *database.Pool, mods modules, services service.ForFleet) fleetModule {
	today := func() time.Time { return time.Now().In(cfg.Timezone) }
	f := fleetModule{
		vehicles: fleetapp.NewVehicles(fleetapp.VehiclesDeps{
			DB: pool, Audit: mods.audit, Alerts: services, Standing: services, Loads: services, Today: today,
		}),
		papers: fleetapp.NewPapers(fleetapp.PapersDeps{
			DB: pool, Audit: mods.audit, Alerts: services, People: mods.users, Companies: mods.tenancy, Texts: services,
			Today: today,
		}),
	}
	f.operations = fleethttp.New(fleethttp.Deps{
		Vehicles: f.vehicles, Papers: f.papers, Today: today,
		ReadOnly: func(p *identity.Principal) bool { return service.StandingOf(p, time.Now()).ReadOnly() },
	})
	return f
}

// notifyModule is the notify module's operations, the SMS provider's calls and
// the words of the texts about loads.
type notifyModule struct {
	wording    notifydomain.Wording
	operations *notifyhttp.Handler
	callbacks  *notifyhttp.Callbacks
}

// newNotify makes what of the notify module needs shipments, which are still in
// internal/service: the texts from drivers. It subscribes the texts about a
// load to what happens to it, after internal/service's own subscribers.
func newNotify(
	cfg *config.Config, pool *database.Pool, bus events.Bus, mods modules, services service.ForNotify, log *slog.Logger,
) notifyModule {
	wording := notifydomain.Wording{
		Site: cfg.PublicURL, Number: cfg.SMS.Number, Location: cfg.Timezone, Now: time.Now,
	}
	loadTexts := notifyapp.NewLoadTexts(notifyapp.LoadTextsDeps{
		Texts: mods.texts, Drivers: mods.users, Companies: mods.tenancy, Wording: wording,
	})
	bus.Within("shipment.*", loadTexts.Changed)
	inbox := notifyapp.NewInbox(notifyapp.InboxDeps{
		DB: pool, Texts: mods.texts, People: mods.users, Loads: mods.shipments, Reports: services,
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

// operations are the API's operations that the modules implement.
type operations struct {
	apihttp.NotMoved
	*fleetOperations
	*notifyOperations
}

// These name the modules' Handlers, since each module's type has that name.
type (
	fleetOperations  = fleethttp.Handler
	notifyOperations = notifyhttp.Handler
)

// settings are what the business services need of the deployment's.
func settings(cfg *config.Config) service.Settings {
	return service.Settings{
		AppName:         cfg.AppName,
		BaseURL:         cfg.PublicURL,
		Location:        cfg.Timezone,
		Secret:          cfg.Secret,
		SMSNumber:       cfg.SMS.Number,
		SupportEmail:    cfg.Support.Email,
		BankDetails:     cfg.Payments.BankDetails,
		RetainShipments: time.Duration(cfg.RetainShipmentDays) * 24 * time.Hour,
		CodesPerDay:     cfg.SMS.CodesPerDay,
		PrivateWebhooks: cfg.PrivateWebhooks,
	}
}
