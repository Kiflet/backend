package domain

import (
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/platform/geo"
)

// Fleet is everything that the map draws.
type Fleet struct {
	Drivers []Driver
	Loads   []Load
	// Home is the town that the company is in, where the map opens with nothing on it.
	Home string
}

// Driver is an active driver, where they were last seen.
type Driver struct {
	ID       uuid.UUID
	Name     string
	Phone    string
	Lat, Lng float64
	// Speed is in km/h: 0 when they stand still, and when the phone didn't say.
	Speed float64
	// Battery is in percent, and nil when the phone didn't say.
	Battery *int
	At      time.Time
	// SyncedAt is when their app was last heard from.
	SyncedAt *time.Time
	// Paused is a driver who turned recording off, and PowerSaving one whose phone
	// records a position every 15 minutes.
	Paused, PowerSaving bool
}

// Connection is how lately their phone was heard from: when it synced, or when it was
// where it was last seen.
func (d Driver) Connection(now time.Time) driversync.Connection {
	last := d.At
	if d.SyncedAt != nil && d.SyncedAt.After(last) {
		last = *d.SyncedAt
	}
	return driversync.ConnectionAt(&last, now)
}

// Region is the region that they are in, or "" (regionAt).
func (d Driver) Region() string { return regionAt(d.Lat, d.Lng) }

// Load is a load that a driver has, on the map.
type Load struct {
	ID               uuid.UUID
	TrackingNumber   string
	Status, Priority string
	Customer         string
	From, To         Place
	// Due is nil for one that is due at no time.
	Due        *time.Time
	DriverID   *uuid.UUID
	DriverName string
	// Progress is how far along its way it is, in percent, or nil when nothing says.
	Progress *int
}

// Late says whether it is past its due time.
func (l Load) Late(now time.Time) bool { return l.Due != nil && now.After(*l.Due) }

// Regions are the regions of its two ends, each once.
func (l Load) Regions() []string {
	regions := []string{}
	for _, end := range []Place{l.From, l.To} {
		if end.Lat == nil || end.Lng == nil {
			continue
		}
		if r := regionAt(*end.Lat, *end.Lng); r != "" && !slices.Contains(regions, r) {
			regions = append(regions, r)
		}
	}
	return regions
}

// Place is an end of a load's way.
type Place struct {
	// Town is empty when only the address is known.
	Town     string
	Lat, Lng *float64
}

// noRegion is how far from any town we know a point is in no region that the map's
// filter offers, in metres.
const noRegion = 150_000

// regionAt is the region of the town nearest a point, or "" when none is near.
func regionAt(lat, lng float64) string {
	town, away := geo.Nearest(lat, lng)
	if away > noRegion {
		return ""
	}
	return town.Region
}
