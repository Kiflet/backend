package proof

import (
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/text"
)

// What became of a delivery that a driver recorded, as proof_of_deliveries has
// it.
const (
	Accepted  = "accepted"
	Held      = "held"
	Dismissed = "dismissed"
)

// Why a delivery was held for the office to review.
const (
	HeldCancelled  = "cancelled"
	HeldReassigned = "reassigned"
	HeldUnassigned = "unassigned"
	HeldDuplicate  = "duplicate"
	// HeldChanged stands for any other: the load changed.
	HeldChanged = "changed"
)

// HeldCodes are every reason that a delivery may be held for, for their words.
var HeldCodes = []string{HeldCancelled, HeldReassigned, HeldUnassigned, HeldDuplicate, HeldChanged}

// WhyHeld is why a delivery was held, in an audience's words, in English. A reason
// without words of its own is that the load changed.
func WhyHeld(audience, code string) string {
	if !text.HasLabel(text.English, audience, text.KindHeld, code) {
		code = HeldChanged
	}
	return text.Label(text.English, audience, text.KindHeld, code)
}

// Delivery is the proof of a delivery: who took the load, where and when, and what
// shows it.
type Delivery struct {
	ID uuid.UUID
	// State is what became of it: Accepted, Held or Dismissed.
	State string
	// Driver is who recorded it, by name; nil for one who isn't known any more.
	Driver          *string
	ReceivedBy      string
	ReceivedByPhone *string
	Notes           string
	RecordedAt      time.Time
	// SyncedAt is when an accepted one reached us.
	SyncedAt *time.Time

	// Signed says that there is a signature, and Photos are the numbers of the
	// photos there are.
	Signed bool
	Photos []int

	// At is where it was recorded, nil without a position. Verified says whether
	// that is the destination, DistanceM how far from it, and AwayBecause why, as
	// the driver said.
	At          *Place
	Verified    *bool
	DistanceM   *float64
	AwayBecause *string

	// HeldBecause is why it was held, and ReviewedAt and ReviewedBy are who has
	// dismissed it, and when.
	HeldBecause string
	ReviewedAt  *time.Time
	ReviewedBy  *string
}

// Place is a position on the map.
type Place struct{ Lat, Lng float64 }
