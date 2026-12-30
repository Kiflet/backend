// Package domain is the proof module's rules, without I/O: what a driver must say
// of a delivery, whether it completes its load, how where it was recorded compares
// with where the load was going, and the pictures that show it.
package domain

import (
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/phone"
	"github.com/kiflet/backend/internal/platform/text"
)

// Recorded is a delivery as its driver recorded it.
type Recorded struct {
	Load uuid.UUID
	// ClientID is the app's ID for it: it counts once, however often it is sent.
	ClientID        string
	ReceivedBy      string
	ReceivedByPhone string
	Notes           string
	// Lat and Lng are where it was recorded, if the phone knew.
	Lat, Lng *float64
	// AwayBecause is why that isn't the destination, one of LocationReasons.
	AwayBecause string
	// At is when it was; zero is now.
	At time.Time

	// The pictures come in one of two ways. Signature and Photos are the pictures
	// themselves, as data URLs; SignatureFile and PhotoFiles name those that the
	// app uploaded first.
	Signature     string
	Photos        []string
	SignatureFile *Named
	PhotoFiles    []Named
}

// Named is a picture that the driver's app uploaded, by its storage key, and when
// and where it was taken, if the app said (FR-021 AC-021.3, AC-021.4).
type Named struct {
	Key      string
	TakenAt  *time.Time
	Lat, Lng *float64
}

// MaxPhotos is the most photos that a delivery has.
const MaxPhotos = 3

// The most characters kept of what a driver writes.
const (
	maxName  = 120
	maxNotes = 1000
)

// LocationReasons are why a delivery was recorded away from its destination, which
// the driver chooses from when the app warns them (FR-022 AC-022.2).
var LocationReasons = []string{"met_elsewhere", "address_wrong", "gps_inaccurate", otherReason}

const otherReason = "other"

// Tidy is a delivery as it is kept, or what makes it one that can't be.
//
// A refusal is for good, and the app would delete the signature and the photos over
// it. So what isn't needed is left out when it can't be read, and not refused.
func (r Recorded) Tidy(now time.Time) (Recorded, error) {
	r.ReceivedBy = strings.TrimSpace(r.ReceivedBy)
	if r.ReceivedBy == "" {
		return r, apperror.Invalid("recipient_name", "Enter who received the delivery.")
	}
	if utf8.RuneCountInString(r.ReceivedBy) > maxName {
		return r, apperror.Invalid("recipient_name", "That name is too long.")
	}
	number, err := phone.Normalize(r.ReceivedByPhone)
	if err != nil {
		number = ""
	}
	r.ReceivedByPhone = number
	r.Notes = strings.TrimSpace(text.Cut(r.Notes, maxNotes))
	// A reason this server doesn't know, from an app newer or older than it, still
	// says that the driver had one.
	r.AwayBecause = strings.TrimSpace(r.AwayBecause)
	if r.AwayBecause != "" && !slices.Contains(LocationReasons, r.AwayBecause) {
		r.AwayBecause = otherReason
	}
	if r.At.IsZero() || r.At.After(now) {
		r.At = now
	}
	return r, nil
}
