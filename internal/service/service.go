// Package service holds the business rules: what may happen to a shipment,
// who may do it, and what follows from it (history, alerts, SMS, live
// updates). Handlers translate HTTP into calls here and render the result.
package service

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/modules/customer"
	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/internal/platform/idempotency"
	"github.com/kiflet/backend/internal/platform/work"
	"github.com/kiflet/backend/pkg/logger"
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
	// Secret keys the HMAC that protects one-time codes and lookup cookies.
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
	// CodesPerDay is how many verification codes the platform texts in 24
	// hours at most; zero means no limit.
	CodesPerDay int
	// PrivateWebhooks lets webhooks go to private and loopback addresses
	// and over plain HTTP, for development and tests. Off, they reach only
	// the public internet over HTTPS.
	PrivateWebhooks bool
}

// Publisher delivers live updates to dashboards. The WebSocket hub
// implements it.
type Publisher interface {
	BroadcastToTenant(tenantID string, message []byte)
}

// PositionQueue hands drivers' GPS fixes to the tracking workers through
// RabbitMQ (docs/architecture.md, section 6), so a burst of phones coming
// back into coverage waits in a queue instead of on the database.
type PositionQueue interface {
	Enqueue(ctx context.Context, b PositionBatch) error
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
	Sessions  identity.Sessions
	Codes     identity.Codes
	Links     identity.Links
	Signups   identity.Signups
	Users     identity.Users
	Fleet     Fleet
	Shipments shipments.Shipments
	// Bus carries the events modules publish to the modules that react:
	// the one the modules were made with. The services subscribe to it.
	Bus events.Bus
	// ShipmentFiles are shipments' documents and charges.
	ShipmentFiles shipments.Files
	// Feed is the driversync module's change feed, which the sync reads.
	Feed driversync.Feed
	// Devices are the same module's: the drivers' phones.
	Devices driversync.Devices
	// Pushes, Texts and Emails are the notify module's.
	Pushes Pushes
	Texts  Texts
	Emails Emails
	// Uploads are the proof module's: files a driver's app is about to
	// store.
	Uploads   proof.Uploads
	Log       *slog.Logger
	Publisher Publisher
	// Positions, when set, takes GPS fixes for the tracking workers; nil
	// stores them at once.
	Positions PositionQueue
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
	Auth      *AuthService
	Shipments *ShipmentService
	// Customers is the customer module: tracking, and confirming a delivery.
	Customers customer.Customers
	Users     *UserService
	// Fleet is the fleet module: vehicles, and the drivers' profile.
	Fleet Fleet
	// ForFleet is what that module needs of the services.
	ForFleet ForFleet
	// ForNotify is what the notify module needs of them.
	ForNotify ForNotify
	Tenants   *TenantService
	Alerts    *AlertService
	Reports   *ReportService
	Tracking  *TrackingService
	Sync      *SyncService
	Media     *MediaService
	Jobs      *Jobs
	Billing   *BillingService
	Data      *DataService
	Support   *SupportService
	Health    *HealthService
	API       *APIService
	Webhooks  *WebhookService
	// Idempotency remembers the first answer to a keyed create.
	Idempotency *idempotency.Keys
	// Uploads are the proof module's, which the driver API calls.
	Uploads proof.Uploads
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
	if d.Publisher == nil {
		d.Publisher = nopPublisher{}
	}
	c := &core{pool: d.Pool, direct: d.Direct, q: db.New(d.Pool), log: d.Log, pub: d.Publisher, now: d.Now, cfg: d.Settings, auditLog: d.Audit, companies: d.Companies, sessions: d.Sessions, codes: d.Codes, links: d.Links, signups: d.Signups, users: d.Users, fleet: d.Fleet, shipmentData: d.Shipments, shipmentFiles: d.ShipmentFiles, feed: d.Feed, devices: d.Devices, pushes: d.Pushes, texts: d.Texts, emails: d.Emails, uploads: d.Uploads,
		positions: d.Positions, bus: d.Bus, work: d.Work}

	s := &Services{Uploads: d.Uploads}
	s.Idempotency = idempotency.New(d.Pool, d.Now)
	c.texts.WhenPaused(c.textsPaused)
	s.Webhooks = newWebhookService(c)
	c.webhooks = s.Webhooks
	c.bus.Within("shipment.*", c.webhooksFor)
	c.bus.Within("shipment.*", c.alertsFor)
	c.bus.After("shipment.*", c.liveShipment)
	s.Alerts = &AlertService{core: c}
	c.alerts = s.Alerts
	s.Media = &MediaService{core: c, store: d.Storage, pod: podStorage(d.Storage)}
	s.Shipments = &ShipmentService{core: c, media: s.Media}
	s.Customers = newCustomers(s.Shipments)
	s.ForNotify = ForNotify{shipments: s.Shipments}
	s.Auth = &AuthService{core: c}
	s.Users = &UserService{core: c}
	s.Fleet, s.ForFleet = d.Fleet, ForFleet{core: c}
	s.Billing = &BillingService{core: c, providers: d.Payments}
	s.Tenants = &TenantService{core: c, auth: s.Auth, billing: s.Billing}
	s.Reports = &ReportService{core: c}
	s.Tracking = &TrackingService{core: c}
	s.Sync = &SyncService{core: c, shipments: s.Shipments, media: s.Media, tracking: s.Tracking}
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
	pub      Publisher
	now      func() time.Time
	cfg      Settings
	alerts   *AlertService
	webhooks *WebhookService
	auditLog AuditLog
	// companies is the tenancy module; tenant has what a company pays for
	// as well.
	companies Companies
	sessions  identity.Sessions
	codes     identity.Codes
	links     identity.Links
	signups   identity.Signups
	users     identity.Users
	fleet     Fleet
	// shipmentData is the shipments module; shipments is a field of
	// some services already (the ShipmentService they call).
	shipmentData  shipments.Shipments
	shipmentFiles shipments.Files
	feed          driversync.Feed
	devices       driversync.Devices
	pushes        Pushes
	texts         Texts
	emails        Emails
	uploads       proof.Uploads
	// positions and outbox: see Deps.
	positions PositionQueue
	bus       events.Bus
	work      *work.Handoff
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

// publish sends a live update to every dashboard of a tenant.
func (c *core) publish(tenantID uuid.UUID, kind string, data any) {
	c.publishTo(tenantID, nil, kind, data)
}

// publishTo sends a live update to the company's dashboards of the given
// roles only (audit P1); nil is every role.
func (c *core) publishTo(tenantID uuid.UUID, roles []string, kind string, data any) {
	envelope := map[string]any{"type": kind, "data": data}
	if roles != nil {
		envelope["roles"] = roles
	}
	msg, err := json.Marshal(envelope)
	if err != nil {
		c.log.Error("marshal live update", logger.Err(err), slog.String("type", kind))
		return
	}
	c.pub.BroadcastToTenant(tenantID.String(), msg)
}

type nopPublisher struct{}

func (nopPublisher) BroadcastToTenant(string, []byte) {}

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

// randomToken returns n random bytes, URL-safe base64 encoded.
func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand: %v", err))
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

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

// user, userByPhone, userByEmail, staff, createUser and updateProfile reach
// the identity module's people on q's connection (its transaction, if it
// has one), as the rest of internal/service knows them until it moves into
// modules.
func (c *core) user(ctx context.Context, q *db.Queries, tenantID, id uuid.UUID) (db.User, error) {
	u, err := c.users.Get(ctx, q.Conn(), tenantID, id)
	return db.User(u), err
}

func (c *core) userByPhone(ctx context.Context, q *db.Queries, phone *string) (db.User, error) {
	if phone == nil {
		return db.User{}, identity.ErrNoUser
	}
	u, err := c.users.ByPhone(ctx, q.Conn(), *phone)
	return db.User(u), err
}

func (c *core) userByEmail(ctx context.Context, q *db.Queries, email string) (db.User, error) {
	u, err := c.users.ByEmail(ctx, q.Conn(), email)
	return db.User(u), err
}

func (c *core) staff(ctx context.Context, q *db.Queries, tenantID uuid.UUID) ([]db.User, error) {
	us, err := c.users.Staff(ctx, q.Conn(), tenantID)
	out := make([]db.User, len(us))
	for i, u := range us {
		out[i] = db.User(u)
	}
	return out, err
}

func (c *core) createUser(ctx context.Context, q *db.Queries, n identity.NewUser) (db.User, error) {
	u, err := c.users.Create(ctx, q.Conn(), n)
	return db.User(u), err
}

func (c *core) updateProfile(ctx context.Context, q *db.Queries, p identity.Profile) (db.User, error) {
	u, err := c.users.UpdateProfile(ctx, q.Conn(), p)
	return db.User(u), err
}

// Today is the time where the companies are.
func (c *core) Today() time.Time { return c.now().In(c.cfg.Location) }
