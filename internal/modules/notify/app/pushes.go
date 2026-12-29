package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/notify/store"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/metrics"
	"github.com/kiflet/backend/pkg/push"
)

// deviceIDLength is the longest name an app gives its phone.
const deviceIDLength = 100

// sessions says whether a sign-in still holds (identity.Sessions).
type sessions interface {
	Active(ctx context.Context, id uuid.UUID) (bool, error)
}

// loads finds a load (shipments.Shipments).
type loads interface {
	Get(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (shipments.Shipment, error)
}

// Pushes are the notifications to drivers' phones. Nothing is lost when one
// is: the app syncs to get what it is about.
type Pushes struct {
	db       *database.Pool
	q        *store.Queries
	sender   push.Sender
	sessions sessions
	drivers  drivers
	loads    loads
	zone     *time.Location
	now      func() time.Time
	log      *slog.Logger
}

// PushesDeps are what Pushes need.
type PushesDeps struct {
	DB *database.Pool
	// Sender is nil when none are sent; the phones are still registered.
	Sender   push.Sender
	Sessions sessions
	Drivers  drivers
	Loads    loads
	// Location is the zone times are told in.
	Location *time.Location
	Now      func() time.Time
	Log      *slog.Logger
}

// NewPushes makes Pushes.
func NewPushes(d PushesDeps) *Pushes {
	return &Pushes{
		db: d.DB, q: store.New(d.DB), sender: d.Sender, sessions: d.Sessions, drivers: d.Drivers, loads: d.Loads,
		zone: d.Location, now: d.Now, log: d.Log,
	}
}

// Register keeps where to reach a phone, for as long as its sign-in.
func (p *Pushes) Register(ctx context.Context, phone notify.Phone) error {
	if !push.Valid(phone.Token) {
		return apperror.Invalid("token", "That isn't an Expo push token.")
	}
	if phone.Platform != driversync.PlatformAndroid && phone.Platform != driversync.PlatformIOS {
		return apperror.Invalid("platform", "The platform is android or ios.")
	}
	if len(phone.DeviceID) > deviceIDLength {
		return apperror.Invalid("device_id", "A device's ID is at most 100 characters.")
	}
	// The phone may have been another company's driver's until now.
	return p.q.RegisterToken(database.ForEveryCompany(ctx), store.RegisterTokenParams{
		Token: phone.Token, TenantID: phone.TenantID, DriverID: phone.DriverID, SessionID: phone.SessionID,
		DeviceID: phone.DeviceID, Platform: phone.Platform,
	})
}

// Forget deletes where to reach a driver, in conn's transaction.
func (p *Pushes) Forget(ctx context.Context, conn database.Conn, tenantID, driverID uuid.UUID) error {
	return store.New(conn).ForgetTokens(ctx, store.ForgetTokensParams{DriverID: driverID, TenantID: tenantID})
}

// drop lets go of tokens; those that stay are found out the next time.
func (p *Pushes) drop(ctx context.Context, tokens []string) {
	if len(tokens) == 0 {
		return
	}
	if err := p.q.DropTokens(ctx, tokens); err != nil {
		p.log.WarnContext(ctx, "let go of push tokens", logger.Err(err))
	}
}

func (p *Pushes) count(result string, pushes int) {
	metrics.Messages.WithLabelValues("push", p.sender.Name(), result).Add(float64(pushes))
}
