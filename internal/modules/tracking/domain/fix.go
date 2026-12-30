// Package domain is the tracking module's rules: which of the positions that a phone
// sends can be real, where a truck is standing, which part of its driver's road is a
// load's, and what the map says of each.
package domain

import (
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/geo"
)

// Fix is where a driver's phone was at a moment, as the tracking workers read it from
// RabbitMQ: its JSON never changes (internal/app's TestMessagesStayTheSame).
type Fix struct {
	ClientID   string    `json:"client_id"`
	ShipmentID uuid.UUID `json:"shipment_id"`
	Lat        float64   `json:"lat"`
	Lng        float64   `json:"lng"`
	// Accuracy is in metres, Speed in km/h, Heading in degrees and Battery in percent.
	// Each is nil when the phone didn't say.
	Accuracy   *float64  `json:"accuracy,omitempty"`
	Speed      *float64  `json:"speed,omitempty"`
	Heading    *float64  `json:"heading,omitempty"`
	Battery    *int      `json:"battery,omitempty"`
	RecordedAt time.Time `json:"recorded_at"`
}

// Sent is what a phone sends of where it has been.
type Sent struct {
	DeviceID string
	Fixes    []Fix
	// Carried are the loads that the driver has or had, whose positions are theirs to
	// send.
	Carried map[uuid.UUID]bool
}

// Batch is a driver's fixes from one sync, checked, as the tracking workers take them
// from RabbitMQ (tracking.positions).
type Batch struct {
	TenantID   uuid.UUID `json:"tenant_id"`
	DriverID   uuid.UUID `json:"driver_id"`
	DriverName string    `json:"driver_name"`
	DeviceID   string    `json:"device_id"`
	Fixes      []Fix     `json:"pings"`
}

const (
	// vaguest is the least accurate fix kept, in metres: a phone that only knows
	// which mast it is near says as much.
	vaguest = 5000
	// ahead is how far a phone's clock may be ahead of ours.
	ahead = time.Minute
	// oldest is how long a phone may have kept a fix before it sends it.
	oldest = 30 * 24 * time.Hour
)

// Checked is the fix without the measures that can't be, and whether it can be real
// itself.
func (f Fix) Checked(now time.Time) (Fix, bool) {
	switch {
	case math.IsNaN(f.Lat), math.IsNaN(f.Lng), !geo.InServiceArea(f.Lat, f.Lng),
		f.Accuracy != nil && *f.Accuracy > vaguest,
		f.RecordedAt.After(now.Add(ahead)), f.RecordedAt.Before(now.Add(-oldest)):
		return Fix{}, false
	}
	if f.Battery != nil && (*f.Battery < 0 || *f.Battery > 100) {
		f.Battery = nil
	}
	if f.Speed != nil && (*f.Speed < 0 || *f.Speed >= 200) {
		f.Speed = nil
	}
	if f.Heading != nil && (*f.Heading < 0 || *f.Heading >= 360) {
		f.Heading = nil
	}
	return f, true
}

// madeIDs is the namespace of the IDs made for fixes whose own isn't a UUID.
var madeIDs = uuid.MustParse("5b0c8f6e-3f5a-4c39-9a57-6c1d0e2f7a41")

// ID is what the phone called the fix, by which one sent again is known: a UUID from
// both apps. Any other name makes one, always the same; so does the place, for a fix
// without a name.
func (f Fix) ID() uuid.UUID {
	if id, err := uuid.Parse(f.ClientID); err == nil {
		return id
	}
	name := f.ClientID
	if name == "" {
		name = fmt.Sprintf("%f,%f", f.Lat, f.Lng)
	}
	return uuid.NewSHA1(madeIDs, []byte(name))
}
