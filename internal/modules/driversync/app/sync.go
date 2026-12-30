package app

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/driversync/domain"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/messaging"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/modules/tracking"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/platform/versions"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/metrics"
)

// db is the database (database.Pool).
type db interface {
	database.Conn
	Snapshot(ctx context.Context, read func(ctx context.Context, conn database.Conn) error) error
}

// moves move a load on (shipments/app.Moves).
type moves interface {
	Change(
		ctx context.Context, by identity.Actor, id uuid.UUID, expected versions.Expected, asked shipments.StatusChange,
	) (shipments.Shipment, error)
}

// notes are what is written about a load (shipments/app.Notes).
type notes interface {
	WriteToOffice(ctx context.Context, by identity.Actor, id uuid.UUID, message, clientID string, at time.Time) error
}

// proofs are the deliveries that drivers record (proof/app.Proofs).
type proofs interface {
	Record(ctx context.Context, by identity.Actor, said proof.Recorded) error
	Recipients(
		ctx context.Context, conn database.Conn, tenantID uuid.UUID, phones []string, most int,
	) (map[string][]string, error)
}

// positions take in what the phones say of where they are (tracking/app.Positions).
type positions interface {
	Take(ctx context.Context, by identity.Actor, sent tracking.Sent) int
}

// loads are the loads and their history (shipments/app.Service).
type loads interface {
	ByIDs(ctx context.Context, conn database.Conn, tenantID uuid.UUID, ids []uuid.UUID) ([]shipments.Shipment, error)
	ForDriverSync(ctx context.Context, conn database.Conn, q shipments.SyncQuery) ([]shipments.Shipment, error)
	HeldAmong(ctx context.Context, conn database.Conn, q shipments.HeldQuery) ([]uuid.UUID, error)
	UnassignedFromDriverSince(ctx context.Context, conn database.Conn, q shipments.UnassignedQuery) ([]uuid.UUID, error)
	DriverMessages(
		ctx context.Context, conn database.Conn, q shipments.DriverMessagesQuery,
	) ([]shipments.DriverMessage, error)
}

// fleets are the vehicles and the drivers' profile (fleet/app.Fleet).
type fleets interface {
	Vehicle(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (fleet.Vehicle, error)
	Plates(ctx context.Context, conn database.Conn, tenantID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]string, error)
	SetDriverAppSettings(
		ctx context.Context, conn database.Conn, tenantID, driverID uuid.UUID, s fleet.AppSettings,
	) error
}

// people are the companies' people (identity/app.Users).
type people interface {
	Get(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (identity.User, error)
}

// companies are the companies and their settings (tenancy/app.Companies).
type companies interface {
	Get(ctx context.Context, conn database.Conn, id uuid.UUID) (tenancy.Company, error)
}

// broadcasts are the messages to every driver on the road (messaging/app.Broadcasts).
type broadcasts interface {
	ForDriver(ctx context.Context, conn database.Conn, q messaging.DriverQuery) ([]messaging.Message, error)
}

// alerts are the office's alerts about drivers.
type alerts interface {
	// DriverBack closes the alert that a driver's phone hasn't been heard from.
	DriverBack(ctx context.Context, driverID uuid.UUID) error
}

// Sync is the driver app's round trip: the phone sends what its driver did while it was
// offline, and gets what it should hold now.
type Sync struct {
	SyncDeps
}

// SyncDeps are what Sync needs of the rest of the app.
type SyncDeps struct {
	DB         db
	Phones     *Phones
	Moves      moves
	Notes      notes
	Proofs     proofs
	Positions  positions
	Loads      loads
	Fleet      fleets
	People     people
	Companies  companies
	Broadcasts broadcasts
	Alerts     alerts
	// SMSNumber is where a driver without data texts what they did.
	SMSNumber string
	Now       func() time.Time
	Log       *slog.Logger
}

// NewSync makes Sync.
func NewSync(d SyncDeps) *Sync { return &Sync{SyncDeps: d} }

// Sent is what a phone sends with a sync. Its times are the phone's clock's, and zero
// where it didn't say; a load that it named by what can't be an ID is uuid.Nil.
type Sent struct {
	// Arrived is when the request reached us, before its body was read: the moment to
	// compare PhoneTime with. Zero is now.
	Arrived time.Time
	// PhoneTime is what the phone's clock said when it sent this; nil when it didn't say.
	PhoneTime *time.Time
	// Since is the cursor of the last answer; empty the first time. A PWA loaded before
	// the drivers' feed sends a time, and gets a full download.
	Since string
	// Phone is how the phone is. Whose it is and how far its clock is off are found out
	// here.
	Phone driversync.Device
	// Settings are those that the driver changed on this phone since the last sync, if
	// any.
	Settings *fleet.AppSettings

	Statuses   []SentStatus
	Deliveries []proof.Recorded
	Messages   []SentMessage
	Fixes      []tracking.Fix
}

// SentStatus is a status that a driver gave a load.
type SentStatus struct {
	Load uuid.UUID
	shipments.StatusChange
}

// SentMessage is what a driver wrote to the office about a load.
type SentMessage struct {
	Load     uuid.UUID
	ClientID string
	Text     string
	At       time.Time
}

// Answer is what a phone is told: what became of the items it sent, and what changed
// since its cursor.
type Answer struct {
	// At is our time.
	At time.Time
	// Cursor is what the phone sends back as Since next time.
	Cursor string
	// Full says that this is a full download: Loads are all that the driver should hold,
	// and the phone lets go of the others, but for any with changes not yet sent or a
	// delivery begun.
	Full bool
	// More says that there is more than one answer carries: the app syncs again at once.
	More bool

	Results []domain.Result
	// Stored is how many positions were taken.
	Stored int

	// Loads are the loads that changed, as they are now, and Removed those taken from the
	// driver.
	Loads   []domain.Load
	Removed []domain.Removed
	// TakenSince are the loads taken from the driver since the time that a PWA from
	// before the feed sent.
	TakenSince []uuid.UUID
	Messages   []domain.Message
	// Profile is who the app is signed in as; nil when it hasn't changed.
	Profile *domain.Profile
}

// Sync takes in what a driver's phone sent, and answers with what it should hold now.
func (s *Sync) Sync(ctx context.Context, by identity.Actor, sent Sent) (Answer, error) {
	now := s.Now()
	clock := domain.ClockOf(sent.PhoneTime, sent.Arrived, now)
	a := Answer{At: now, Results: s.takeItems(ctx, by, sent, clock)}
	var err error
	if a.Stored, err = s.takeFixes(ctx, by, sent, clock); err != nil {
		return Answer{}, err
	}
	for _, r := range a.Results {
		metrics.SyncChanges.WithLabelValues(string(r.Kind), r.Outcome()).Inc()
	}
	metrics.SyncLocations.Add(float64(a.Stored))
	if err := s.takePhone(ctx, by, sent, clock); err != nil {
		return Answer{}, err
	}
	if err := s.DB.Snapshot(ctx, func(ctx context.Context, conn database.Conn) error {
		return reading{Sync: s, conn: conn, by: by}.fill(ctx, sent.Since, &a)
	}); err != nil {
		return Answer{}, fmt.Errorf("what a driver's phone should hold: %w", err)
	}
	return a, nil
}

// takePhone keeps how the phone is, and the settings that its driver changed.
func (s *Sync) takePhone(ctx context.Context, by identity.Actor, sent Sent, clock domain.Clock) error {
	d := sent.Phone
	d.TenantID, d.DriverID, d.ClockOffset = by.TenantID, by.UserID, clock.Offset
	for _, at := range []**time.Time{&d.Health.LastFixAt, &d.Health.OldestWaitingAt} {
		if *at != nil {
			*at = new(clock.Shift(**at))
		}
	}
	// What the driver did is in: neither of these is worth having it sent again.
	if err := s.Phones.report(ctx, d); err != nil {
		s.Log.ErrorContext(ctx, "keep how a driver's phone is", logger.Err(err))
	}
	if err := s.Alerts.DriverBack(ctx, by.UserID); err != nil {
		s.Log.ErrorContext(ctx, "close the alert of a driver not heard from", logger.Err(err))
	}
	if sent.Settings == nil {
		return nil
	}
	chosen := *sent.Settings
	if l := chosen.Language; l != nil && *l != text.English && *l != text.Amharic {
		chosen.Language = nil
	}
	if err := s.Fleet.SetDriverAppSettings(ctx, s.DB, by.TenantID, by.UserID, chosen); err != nil {
		return fmt.Errorf("a driver's app settings: %w", err)
	}
	return nil
}
