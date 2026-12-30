package domain

import (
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

// Load is what decides whether a delivery completes its load.
type Load struct {
	Cancelled bool
	// Driver is whose it is now; nil for no one's.
	Driver *uuid.UUID
	// Proved says that it has an accepted proof already.
	Proved bool
}

// HoldFor is why a delivery that a driver recorded waits for the office to review
// it, when the office changed the load while the driver was offline. It is empty for
// one that completes the load.
func (l Load) HoldFor(driver uuid.UUID) string {
	switch {
	case l.Cancelled:
		return HeldCancelled
	case l.Driver == nil:
		return HeldUnassigned
	case *l.Driver != driver:
		return HeldReassigned
	case l.Proved:
		return HeldDuplicate
	default:
		return ""
	}
}
