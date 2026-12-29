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
	proofapp "github.com/kiflet/backend/internal/modules/proof/app"
	shipmentsapp "github.com/kiflet/backend/internal/modules/shipments/app"
	tenancyapp "github.com/kiflet/backend/internal/modules/tenancy/app"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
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
}

func newModules(
	cfg *config.Config, pool *database.Pool, bus events.Bus, outside providers, log *slog.Logger,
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
	m.pushes = notifyapp.NewPushes(notifyapp.Deps{
		Pool: pool, Sender: outside.push, Sessions: m.sessions, Users: m.users, Loads: m.shipments,
		Location: cfg.Timezone, Log: component(log, "push"),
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

// operations are the API's operations that the modules implement.
type operations struct {
	apihttp.NotMoved
	*fleetOperations
}

// fleetOperations names the module's Handler, since each module's type has
// that name.
type fleetOperations = fleethttp.Handler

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
