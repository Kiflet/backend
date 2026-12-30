// Package proof is the proof-of-delivery module (docs/architecture.md, section 4):
// the deliveries that drivers record, who signed for them, the pictures that show
// them, and the office's review of those that the load had changed under. It owns
// proof_of_deliveries, pod_media and uploads.
//
// A picture comes inside the delivery, or is uploaded first. An upload is known by
// its content: the app sends each file's kind, size and MD5, and gets back a storage
// key and a URL to PUT it to. With S3 storage the URL is presigned and the bytes go
// straight to storage, which refuses a body whose MD5 isn't the one signed;
// otherwise it is the API's own, signed by the server, which checks the same. Asked
// again for the same file, the driver gets the same key, with a fresh URL.
//
// This package is what other modules may use of it. The use cases are in app, the
// rules in domain and the API's operations in http.
package proof

import (
	"io"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/proof/domain"
)

// What became of a delivery that a driver recorded.
const (
	Accepted  = domain.Accepted
	Held      = domain.Held
	Dismissed = domain.Dismissed
)

// MaxPhotos is the most photos that a delivery has.
const MaxPhotos = domain.MaxPhotos

var (
	// HeldCodes are every reason that a delivery may be held for, for their words.
	HeldCodes = domain.HeldCodes
	// LocationReasons are why a delivery was recorded away from its destination.
	LocationReasons = domain.LocationReasons
)

type (
	// Recorded is a delivery as its driver recorded it.
	Recorded = domain.Recorded
	// Named is a picture of one that the driver's app uploaded first.
	Named = domain.Named
	// Place is a position on the map.
	Place = domain.Place
)

// WhyHeld is why a delivery was held, in an audience's words, in English.
func WhyHeld(audience, code string) string { return domain.WhyHeld(audience, code) }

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

// Picture is a picture of a delivery, for whoever opens it to close.
type Picture struct {
	ContentType string
	Content     io.ReadCloser
}
