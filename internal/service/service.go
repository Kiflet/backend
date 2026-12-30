// Package service holds the business rules: what may happen to a shipment,
// who may do it, and what follows from it (history, alerts, SMS, live
// updates). Handlers translate HTTP into calls here and render the result.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/kiflet/backend/internal/modules/messaging"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	trackingapp "github.com/kiflet/backend/internal/modules/tracking/app"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/internal/platform/idempotency"
	"github.com/kiflet/backend/internal/platform/live"
	"github.com/kiflet/backend/internal/platform/work"
	"github.com/kiflet/backend/pkg/payments"
	"github.com/kiflet/backend/pkg/storage"
)

// Settings are the deployment-wide values the business layer needs.
type Settings struct {
	// AppName is the product name used in SMS and page titles.
	AppName string
	// BaseURL is the public origin, without a trailing slash, used to build
	// links sent by SMS.
	BaseURL string
	// Location is the operating time zone for "today", reports and SMS times.
	Location *time.Location
	// Secret keys the HMAC that protects the lookup cookies.
	Secret []byte
	// SMSNumber is the number or short code drivers text status updates to.
	SMSNumber string
	// SupportEmail is where companies write to the platform operator.
	SupportEmail string
	// BankDetails tells companies where to send a bank transfer; empty when
	// transfers aren't accepted.
	BankDetails string
	// RetainShipments is how long a finished shipment keeps its customer
	// and delivery details (FR-041). Zero means a year.
	RetainShipments time.Duration
	// PrivateWebhooks lets webhooks go to private and loopback addresses
	// and over plain HTTP, for development and tests. Off, they reach only
	// the public internet over HTTPS.
	PrivateWebhooks bool
}

// Positions takes in the drivers' positions (tracking/app.Positions).
type Positions interface {
	Take(ctx context.Context, by identity.Actor, sent trackingapp.Sent) int
}

// Partitions keep the positions one table a day (tracking/app.Partitions).
type Partitions interface {
	Make(ctx context.Context, daysAhead int, keep time.Duration) (int, error)
	Drop(ctx context.Context, before time.Time) (int, error)
}

// Broadcasts are the messages to every driver on the road (messaging/app.Broadcasts).
type Broadcasts interface {
	ForDriver(ctx context.Context, conn database.Conn, q messaging.DriverQuery) ([]messaging.Message, error)
	DeleteOld(ctx context.Context) error
}

// Deps is everything the services share.
type Deps struct {
	Pool *database.Pool
	// Direct opens connections past PgBouncer, for the scheduler's lock.
	Direct *database.Direct
	// Audit, Companies and the identity module's parts are modules
	// (internal/modules).
	Audit     AuditLog
	Companies Companies
	Sessions  Sessions
	Codes     Codes
	Access    Access
	Users     People
	Fleet     Fleet
	Shipments Shipments
	// Bus carries the events modules publish to the modules that react:
	// the one the modules were made with. The services subscribe to it.
	Bus events.Bus
	// Moves and Notes are the shipments module's too, which the driver's app
	// and a proof of delivery call.
	Moves Moves
	Notes Notes
	// Feed is the driversync module's change feed, which the sync reads.
	Feed driversync.Feed
	// Devices are the same module's: the drivers' phones.
	Devices driversync.Devices
	// Pushes, Texts and Emails are the notify module's.
	Pushes Pushes
	Texts  Texts
	Emails Emails
	// Proofs and Uploads are the proof module's.
	Proofs  Proofs
	Uploads Uploads
	// Positions and Partitions are the tracking module's.
	Positions  Positions
	Partitions Partitions
	// Broadcasts are the messaging module's.
	Broadcasts Broadcasts
	Log        *slog.Logger
	// Live tells the companies' dashboards that something changed.
	Live *live.Updates
	// Work gets queued webhooks to their sender.
	Work    *work.Handoff
	Storage storage.Storage
	// Payments are the mobile-money providers, in the order offered.
	Payments []payments.Provider
	Settings Settings
	// Now is the clock, replaceable in tests.
	Now func() time.Time
}

// Services is the business layer.
type Services struct {
	Shipments *ShipmentService
	// Fleet is the fleet module: vehicles and drivers.
	Fleet Fleet
	// ForFleet is what that module needs of the services.
	ForFleet ForFleet
	// ForIdentity is what the identity module needs of them.
	ForIdentity ForIdentity
	Tenants     *TenantService
	Alerts      *AlertService
	Reports     *ReportService
	Sync        *SyncService
	Media       *MediaService
	Jobs        *Jobs
	Billing     *BillingService
	Data        *DataService
	Support     *SupportService
	Health      *HealthService
	API         *APIService
	Webhooks    *WebhookService
	// Idempotency remembers the first answer to a keyed create.
	Idempotency *idempotency.Keys
}

// New wires the services together.
func New(d Deps) *Services {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Settings.Location == nil {
		d.Settings.Location = time.UTC
	}
	if d.Settings.RetainShipments <= 0 {
		d.Settings.RetainShipments = 365 * 24 * time.Hour
	}
	c := &core{pool: d.Pool, direct: d.Direct, q: db.New(d.Pool), log: d.Log, live: d.Live, now: d.Now, cfg: d.Settings, auditLog: d.Audit, companies: d.Companies, sessions: d.Sessions, codes: d.Codes, access: d.Access, users: d.Users, fleet: d.Fleet, shipmentData: d.Shipments, moves: d.Moves, notes: d.Notes, feed: d.Feed, devices: d.Devices, pushes: d.Pushes, texts: d.Texts, emails: d.Emails, proofs: d.Proofs, uploads: d.Uploads,
		positions: d.Positions, partitions: d.Partitions, broadcasts: d.Broadcasts, bus: d.Bus, work: d.Work}

	s := &Services{}
	s.Idempotency = idempotency.New(d.Pool, d.Now)
	c.texts.WhenPaused(c.textsPaused)
	s.Webhooks = newWebhookService(c)
	c.webhooks = s.Webhooks
	c.bus.Within("shipment.*", c.webhooksFor)
	c.bus.Within("shipment.*", c.alertsFor)
	c.bus.After("shipment.*", c.liveShipment)
	s.Alerts = &AlertService{core: c}
	c.alerts = s.Alerts
	s.Media = &MediaService{core: c, store: d.Storage}
	s.Shipments = &ShipmentService{core: c}
	s.Fleet, s.ForFleet = d.Fleet, ForFleet{core: c}
	s.Billing = &BillingService{core: c, providers: d.Payments}
	s.ForIdentity = ForIdentity{billing: s.Billing}
	s.Tenants = &TenantService{core: c}
	s.Reports = &ReportService{core: c}
	s.Sync = &SyncService{core: c}
	s.Data = &DataService{core: c, media: s.Media}
	s.Support = &SupportService{core: c}
	s.Health = &HealthService{core: c}
	s.API = &APIService{core: c}
	s.Jobs = &Jobs{core: c, billing: s.Billing, data: s.Data, keys: s.Idempotency}
	return s
}

// core is the state every service embeds.
type core struct {
	pool     *database.Pool
	direct   *database.Direct
	q        *db.Queries
	log      *slog.Logger
	live     *live.Updates
	now      func() time.Time
	cfg      Settings
	alerts   *AlertService
	webhooks *WebhookService
	auditLog AuditLog
	// companies is the tenancy module; tenant has what a company pays for
	// as well.
	companies Companies
	sessions  Sessions
	codes     Codes
	access    Access
	users     People
	fleet     Fleet
	// shipmentData is the shipments module; shipments is a field of
	// some services already (the ShipmentService they call).
	shipmentData Shipments
	moves        Moves
	notes        Notes
	feed         driversync.Feed
	devices      driversync.Devices
	pushes       Pushes
	texts        Texts
	emails       Emails
	proofs       Proofs
	uploads      Uploads
	positions    Positions
	partitions   Partitions
	broadcasts   Broadcasts
	bus          events.Bus
	work         *work.Handoff
}

// tx runs fn in a transaction, committing if it returns nil. q runs its
// queries in tx.
func (c *core) tx(ctx context.Context, fn func(q *db.Queries, tx *database.Tx) error) error {
	return c.pool.InTx(ctx, func(_ context.Context, tx *database.Tx) error { return fn(db.New(tx), tx) })
}

// snapshot runs fn in a read-only transaction that sees the database as
// it was at its first query, for reads that must agree with each other.
func (c *core) snapshot(ctx context.Context, fn func(q *db.Queries) error) error {
	return c.pool.Snapshot(ctx, func(_ context.Context, conn database.Conn) error { return fn(db.New(conn)) })
}

// Principal, Actor and where an action came from are the identity
// module's (internal/modules/identity).
type (
	Principal = identity.Principal
	Actor     = identity.Actor
)

const (
	SourceDashboard = identity.SourceDashboard
	SourceApp       = identity.SourceApp
	SourceSMS       = identity.SourceSMS
	SourceSystem    = identity.SourceSystem
	SourceCustomer  = identity.SourceCustomer
	SourceAPI       = identity.SourceAPI
)

// SystemActor is the platform acting on its own, such as a scheduled check.
var SystemActor = identity.SystemActor

// isNoRows reports whether a query found nothing.
// A person or shipment that isn't there counts too (identity.ErrNoUser,
// shipments.ErrNoShipment), while the
// code here still checks for no rows after looking one up.
func isNoRows(err error) bool {
	return errors.Is(err, pgx.ErrNoRows) || errors.Is(err, identity.ErrNoUser) || errors.Is(err, shipments.ErrNoShipment)
}

// isUniqueViolation reports whether err is a unique-constraint failure, and
// on which constraint.
func isUniqueViolation(err error) (string, bool) {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return pg.ConstraintName, true
	}
	return "", false
}

// mustJSON marshals a value whose type cannot fail to marshal.
func mustJSON(v any) []byte {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

// tenant is a company with what it pays for, read on q's connection (its
// transaction, if it has one). A module asks the tenancy module, which knows
// nothing of plans, for a tenancy.Company.
func (c *core) tenant(ctx context.Context, q *db.Queries, id uuid.UUID) (db.Tenant, error) {
	t, err := q.GetTenant(ctx, id)
	if isNoRows(err) {
		return t, tenancy.ErrNoCompany
	}
	return t, err
}

// companyOf is a company as the modules know it.
func companyOf(t db.Tenant) tenancy.Company {
	return tenancy.Company{
		ID: t.ID, Version: t.Version, Active: t.IsActive, CreatedAt: t.CreatedAt, Plan: t.Plan,
		Settings: tenancy.Settings{
			Name: t.Name, TIN: deref(t.Tin), ContactPhone: deref(t.ContactPhone), ContactEmail: deref(t.ContactEmail),
			RegionCity: t.RegionCity, MaxActivePerDriver: int(t.MaxActivePerDriver),
			SMSOnCreated: t.SmsOnCreated, SMSOnDispatched: t.SmsOnDispatched, SMSOnArrived: t.SmsOnArrived,
			SMSOnDelivered: t.SmsOnDelivered, SMSOnCancelled: t.SmsOnCancelled, SMSOnDelayed: t.SmsOnDelayed,
			SMSDriverOnAssign: t.SmsDriverOnAssign, AlertOnDelivery: t.AlertOnDelivery, CustomerLanguage: t.CustomerLanguage,
		},
	}
}

// tenantKey keeps a company for the rest of a transaction.
type tenantKey uuid.UUID

// tenantIn is the company, read once in a transaction: what a change reads
// is what its events carry to their subscribers (audit D9). Only for
// transactions that don't change the company.
func (c *core) tenantIn(ctx context.Context, q *db.Queries, tx *database.Tx, id uuid.UUID) (db.Tenant, error) {
	type read struct {
		t   db.Tenant
		err error
	}
	r := database.Once(tx, tenantKey(id), func() read {
		t, err := c.tenant(ctx, q, id)
		return read{t, err}
	})
	return r.t, r.err
}

// user is one of a company's people, read on q's connection (its transaction, if
// it has one), as the rest of internal/service knows them until it moves into
// modules.
func (c *core) user(ctx context.Context, q *db.Queries, tenantID, id uuid.UUID) (db.User, error) {
	u, err := c.users.Get(ctx, q.Conn(), tenantID, id)
	return db.User(u), err
}

// Today is the time where the companies are.
func (c *core) Today() time.Time { return c.now().In(c.cfg.Location) }
