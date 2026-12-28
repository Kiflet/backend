package app

import (
	"log/slog"
	"time"

	auditapp "github.com/kiflet/backend/internal/modules/audit/app"
	driversyncapp "github.com/kiflet/backend/internal/modules/driversync/app"
	fleetapp "github.com/kiflet/backend/internal/modules/fleet/app"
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
	fleet      fleetapp.Service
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
		fleet:      fleetapp.New(pool),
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
