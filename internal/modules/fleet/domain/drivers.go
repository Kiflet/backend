package domain

import (
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/geo"
)

const (
	// seenLately is how long where a driver was last seen says anything of
	// where they are.
	seenLately = 7 * 24 * time.Hour
	// inTown is how near the middle of a town is in it, in metres.
	inTown = 2000
)

// ListedDriver is a driver with what they are doing and how their phone is.
type ListedDriver struct {
	ID   uuid.UUID
	Name string
	// Phone is nil once their details were removed.
	Phone  *string
	Active bool
	// Language is the one they chose in their app; nil if they haven't.
	Language     *string
	LicenceUntil *time.Time
	// Vehicle is their usual one.
	Vehicle *UsualVehicle
	OnDuty  bool
	// Loads are how many they have, on the road or waiting to leave, and Load
	// the one they carry now, or else the next.
	Loads int64
	Load  *DriverLoad
	// App is nil for a driver who never signed in.
	App      *DriverApp
	Position *DriverPosition
}

// UsualVehicle is the vehicle a driver usually takes.
type UsualVehicle struct {
	ID    uuid.UUID
	Plate string
}

// DriverLoad is a load that a driver has.
type DriverLoad struct {
	ID             uuid.UUID
	TrackingNumber string
	Status         string
}

// DriverApp is what a driver's app last said of the phone it is on.
type DriverApp struct {
	LastSyncAt time.Time
	// Battery is in percent, and StorageKB what the app has stored; nil when
	// the phone didn't say.
	Battery     *int32
	StorageKB   *int32
	LocationOff bool
	PowerSaving bool
	// Waiting is how much it had still to send.
	Waiting int32
	// ClockOff is how far the phone's clock was from ours.
	ClockOff time.Duration
}

// DriverPosition is where a driver was.
type DriverPosition struct {
	Lat, Lng float64
	At       time.Time
}

// Group is the group the driver is in.
func (d ListedDriver) Group() DriverGroup {
	switch {
	case !d.Active:
		return DriverInactive
	case d.Loads > 0:
		return DriverOnTrip
	case d.OnDuty:
		return DriverAvailable
	default:
		return DriverOffDuty
	}
}

// LastSyncAt is when their phone was last heard from; nil if it never was.
func (d ListedDriver) LastSyncAt() *time.Time {
	if d.App == nil {
		return nil
	}
	return &d.App.LastSyncAt
}

// Sighting is the town a driver was seen in or, not Inside, near.
type Sighting struct {
	Town   string
	Inside bool
	// Meters is how far away its middle was.
	Meters float64
	At     time.Time
}

// LastSeen is where the driver was last seen; nil when that is too long ago to
// say anything.
func (d ListedDriver) LastSeen(now time.Time) *Sighting {
	if d.Position == nil || now.Sub(d.Position.At) >= seenLately {
		return nil
	}
	town, away := geo.Nearest(d.Position.Lat, d.Position.Lng)
	return &Sighting{Town: town.Name, Inside: away < inTown, Meters: away, At: d.Position.At}
}

// DriverTabs are the drivers page's tabs, in its order: those who work here,
// and then each group.
func DriverTabs() []Tab {
	out := []Tab{TabAll}
	for _, g := range DriverGroups {
		out = append(out, Tab(g))
	}
	return out
}

// DriverList is the drivers page.
type DriverList struct {
	// Shown are the drivers of the tab.
	Shown []ListedDriver
	// LicencesDue are those whose licence has to be renewed, the first to run
	// out first.
	LicencesDue []ListedDriver
	// Count is how many drivers each tab has.
	Count map[Tab]int
}

// ListDrivers puts drivers on their page. One who was deactivated is only in
// their own group, and needs no licence.
func ListDrivers(all []ListedDriver, tab Tab, today time.Time) DriverList {
	out := DriverList{Count: map[Tab]int{}}
	for _, d := range all {
		tabs := []Tab{Tab(d.Group())}
		if d.Active {
			tabs = append(tabs, TabAll)
			if StateOn(d.LicenceUntil, today).Urgent() {
				out.LicencesDue = append(out.LicencesDue, d)
			}
		}
		for _, t := range tabs {
			out.Count[t]++
		}
		if slices.Contains(tabs, tab) {
			out.Shown = append(out.Shown, d)
		}
	}
	slices.SortStableFunc(out.LicencesDue, func(a, b ListedDriver) int {
		return a.LicenceUntil.Compare(*b.LicenceUntil)
	})
	return out
}
