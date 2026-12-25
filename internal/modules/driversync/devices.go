package driversync

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/platform/database"
)

// The apps a driver may use. The PWA names no platform of its own.
const (
	PlatformPWA     = "pwa"
	PlatformAndroid = "android"
	PlatformIOS     = "ios"
)

// What the phone lets the app know of its location.
const (
	LocationAlways     = "always"
	LocationWhileUsing = "while_using"
	LocationDenied     = "denied"
)

// How long a phone not used, and a report a driver sent, are kept.
const (
	DeviceRetention      = 90 * 24 * time.Hour
	DiagnosticsRetention = 30 * 24 * time.Hour
)

// App is which app a request came from.
type App struct {
	Platform string
	Version  string
	Build    string
}

// Health is what a phone says of itself with each sync, beside what every
// app has always sent (Device). A field an app doesn't know is null.
type Health struct {
	Model     string `json:"model"`
	OSVersion string `json:"os_version"`
	// Location is what the phone allows: always, while_using or denied.
	Location      string `json:"location"`
	Precise       *bool  `json:"precise"`
	Notifications *bool  `json:"notifications"`
	BatteryExempt *bool  `json:"battery_exempt"`
	// Recording says whether the app's recording service is running, and
	// LastFixAt when it last took a position.
	Recording        *bool      `json:"recording"`
	LastFixAt        *time.Time `json:"last_fix_at"`
	PositionsWaiting *int       `json:"positions_waiting"`
	OldestWaitingAt  *time.Time `json:"oldest_waiting_at"`
	DataTodayKB      *int       `json:"data_today_kb"`
}

// Device is a driver's phone, as its app last reported it.
type Device struct {
	TenantID pgtype.UUID
	DriverID pgtype.UUID
	ID       string
	App      App
	Health   Health

	Battery        *int
	PowerSaving    bool
	TrackingPaused bool
	Pending        *int
	StorageKB      *int
	ClockOffset    *time.Duration

	// Set by the server: since when the app hasn't been recording, and the
	// phone's first and last syncs.
	RecordingStoppedAt time.Time
	FirstSyncAt        time.Time
	LastSyncAt         time.Time
}

// Diagnostics is a report a driver sent from their app's Help.
type Diagnostics struct {
	ID        pgtype.UUID
	TenantID  pgtype.UUID
	DriverID  pgtype.UUID
	DeviceID  string
	App       App
	Report    json.RawMessage // left out of a list
	CreatedAt time.Time
}

// Devices are the phones drivers use, and what they report of themselves.
type Devices interface {
	// Report keeps what a phone says with a sync.
	Report(ctx context.Context, d Device) error
	// List is a driver's phones, the one used last first.
	List(ctx context.Context, tenantID, driverID pgtype.UUID) ([]Device, error)
	// AddDiagnostics keeps a driver's report and says its ID.
	AddDiagnostics(ctx context.Context, d Diagnostics) (pgtype.UUID, error)
	// ListDiagnostics are a driver's reports, newest first.
	ListDiagnostics(ctx context.Context, tenantID, driverID pgtype.UUID) ([]Diagnostics, error)
	// Diagnostics is one report's contents, as the app sent it.
	Diagnostics(ctx context.Context, tenantID, driverID, id pgtype.UUID) (json.RawMessage, error)
	// PruneDevices deletes every company's reports and phones past keeping.
	PruneDevices(ctx context.Context, now time.Time) error
	// Forget deletes all of a driver's, in conn's transaction.
	Forget(ctx context.Context, conn database.Conn, tenantID, driverID pgtype.UUID) error
}
