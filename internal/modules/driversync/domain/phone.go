package domain

import (
	"math"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// The apps that a driver may use. The PWA names no platform of its own.
const (
	PlatformPWA     = "pwa"
	PlatformAndroid = "android"
	PlatformIOS     = "ios"
)

// What a phone lets the app know of where it is.
const (
	LocationAlways     = "always"
	LocationWhileUsing = "while_using"
	LocationDenied     = "denied"
)

// How long a phone that isn't used, and a report that a driver sent, are kept.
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

// Health is what a phone says of itself with each sync, beside what every app has always
// sent (Device). Nil is what an app doesn't know. Its JSON is as a Report keeps it.
type Health struct {
	Model     string `json:"model"`
	OSVersion string `json:"os_version"`
	// Location is what the phone allows: LocationAlways, LocationWhileUsing or
	// LocationDenied; empty when it isn't known.
	Location      string `json:"location"`
	Precise       *bool  `json:"precise"`
	Notifications *bool  `json:"notifications"`
	BatteryExempt *bool  `json:"battery_exempt"`
	// Recording says whether the app's recording service is running, and LastFixAt when
	// it last took a position.
	Recording        *bool      `json:"recording"`
	LastFixAt        *time.Time `json:"last_fix_at"`
	PositionsWaiting *int       `json:"positions_waiting"`
	OldestWaitingAt  *time.Time `json:"oldest_waiting_at"`
	DataTodayKB      *int       `json:"data_today_kb"`
}

// Device is a driver's phone, as its app last reported it.
type Device struct {
	TenantID uuid.UUID
	DriverID uuid.UUID
	ID       string
	App      App
	Health   Health

	Battery        *int
	PowerSaving    bool
	TrackingPaused bool
	Pending        *int
	StorageKB      *int
	ClockOffset    *time.Duration

	// Set by the server: since when the app hasn't been recording, and the phone's first
	// and last syncs.
	RecordingStoppedAt time.Time
	FirstSyncAt        time.Time
	LastSyncAt         time.Time
}

// Diagnostics is a report that a driver sent from their app's Help, as a list has it.
type Diagnostics struct {
	ID        uuid.UUID
	DeviceID  string
	App       App
	CreatedAt time.Time
}

// Report is what the app sends from its Help: how the phone is, and the app's own log of
// what happened, with no customer's data. It is kept as this JSON, for support to read on
// the driver's page.
type Report struct {
	DeviceID string    `json:"device_id"`
	Device   *Health   `json:"device,omitempty"`
	Log      []LogLine `json:"log"`
}

// LogLine is one thing that the app noted: when, what kind, and more.
type LogLine struct {
	At     string `json:"at"`
	Kind   string `json:"kind"`
	Detail string `json:"detail,omitempty"`
}

// mostLines is the most lines that a report holds.
const mostLines = 2000

// Check refuses a report that is too long to keep.
func (r Report) Check() error {
	if len(r.Log) > mostLines {
		return apperror.Invalid("log", "A report holds up to 2,000 lines.")
	}
	return nil
}

// The most characters kept of what a phone says.
const (
	deviceIDLength = 100
	versionLength  = 40
	modelLength    = 80
)

// farthestClock is the farthest from ours that a phone's clock is kept as: one set to
// another century says no more than one a year out.
const farthestClock = 365 * 24 * time.Hour

// Bounded is the phone within what can be kept. What it sends is never refused: a sync
// carries deliveries, which a strange battery level mustn't hold up.
func (d Device) Bounded() Device {
	d.ID, d.App = DeviceID(d.ID), d.App.Bounded()
	h := &d.Health
	h.Model, h.OSVersion = clip(h.Model, modelLength), clip(h.OSVersion, versionLength)
	switch h.Location {
	case LocationAlways, LocationWhileUsing, LocationDenied:
	default:
		h.Location = ""
	}
	h.LastFixAt, h.OldestWaitingAt = moment(h.LastFixAt), moment(h.OldestWaitingAt)
	h.PositionsWaiting, h.DataTodayKB = count(h.PositionsWaiting), count(h.DataTodayKB)
	d.Pending, d.StorageKB, d.Battery = count(d.Pending), count(d.StorageKB), count(d.Battery)
	if d.Battery != nil && *d.Battery > 100 {
		d.Battery = nil
	}
	if off := d.ClockOffset; off != nil {
		d.ClockOffset = new(max(-farthestClock, min(farthestClock, *off)))
	}
	return d
}

// DeviceID is a phone's ID within what can be kept.
func DeviceID(said string) string { return clip(said, deviceIDLength) }

// Bounded is the app within what can be kept, on a platform that is known: anything else
// is the PWA, which names none.
func (a App) Bounded() App {
	if a.Platform != PlatformAndroid && a.Platform != PlatformIOS {
		a.Platform = PlatformPWA
	}
	a.Version, a.Build = clip(a.Version, versionLength), clip(a.Build, versionLength)
	return a
}

func clip(s string, most int) string {
	r := []rune(s)
	return string(r[:min(len(r), most)])
}

// count is a number that can be one of things, as large as a column takes.
func count(n *int) *int {
	if n == nil || *n < 0 {
		return nil
	}
	return new(min(*n, math.MaxInt32))
}

// moment is a time of our age.
func moment(t *time.Time) *time.Time {
	if t == nil || t.Year() < 2000 || t.Year() > 2200 {
		return nil
	}
	return t
}
