// Package customer is the customer module (docs/architecture.md, section
// 4): what the people a load is for can see and do without an account.
// They follow it by its tracking number, find their loads by phone, and
// say how it arrived. It owns no table: the answer is part of the
// shipment, and goes in its history.
//
// Three things let someone in, each to its own part: a tracking number, to
// a load's progress; a code texted to a phone, to the loads of that number;
// and the link texted with a delivery, to that delivery's proof.
package customer

import (
	"context"
	"time"

	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/text"
)

// LinkTTL is how long after delivery the confirmation link works.
const LinkTTL = 30 * 24 * time.Hour

// MaxNote is the most characters kept of what a customer writes.
const MaxNote = 1000

// What a delivery's link allows (Delivery.Actions).
const (
	ActionConfirm = "confirm"
	ActionReport  = "report_problem"
)

// The errors a customer is shown, in the language of their page by Key.
var (
	ErrNumberUnknown = problem(apperror.KindNotFound, "", "error.number_unknown")
	ErrLinkGone      = problem(apperror.KindNotFound, "", "error.link_gone")
	ErrPhone         = problem(apperror.KindInvalid, "phone", "error.phone")
	ErrNoteRequired  = problem(apperror.KindInvalid, "note", "error.feedback_required")
	ErrNoFile        = problem(apperror.KindNotFound, "", "error.not_found")
	ErrLookupExpired = problem(apperror.KindUnauthorized, "", "error.lookup_expired")
)

func problem(kind apperror.Kind, field, key string) error {
	return &apperror.Error{Kind: kind, Field: field, Key: key, Message: text.T(text.English, key)}
}

// Customers is what the pages and the API's operations call.
type Customers interface {
	// Track is what anyone with a tracking number may see. Its words are in
	// lang or, when lang is empty, in the language the company writes to
	// its customers in. An unknown number is ErrNumberUnknown.
	Track(ctx context.Context, number, lang string) (*Tracking, error)

	// RequestCode texts a code, in lang, to a phone that has loads, and
	// returns the number as it is stored. It answers the same whether or
	// not there are any.
	RequestCode(ctx context.Context, phone, lang string) (string, error)
	// VerifyCode checks the code and returns a token that proves the phone
	// was verified, good for LookupTTL.
	VerifyCode(ctx context.Context, phone, code string) (string, error)
	// Phone is the number a token from VerifyCode is for; false when it has
	// expired or isn't one of ours.
	Phone(token string) (string, bool)
	// Loads are a verified phone's recent loads, newest first: the ones
	// booked with it and the ones it receives, with any company.
	Loads(ctx context.Context, phone string) ([]Load, error)

	// Delivery is what a confirmation link shows. One that has expired, or
	// was never given, is ErrLinkGone.
	Delivery(ctx context.Context, token string) (*Delivery, error)
	// Answer records how the load arrived: received in good order, or with
	// the problem in note, which alerts the office. Each is recorded once:
	// the same answer again changes nothing.
	Answer(ctx context.Context, token string, received bool, note string) error
	// ProofFile opens a picture of the delivery's proof: 0 is the
	// signature, then the photos.
	ProofFile(ctx context.Context, token string, n int) (proof.Picture, error)
}

// LookupTTL is how long a verified phone may list its loads.
const LookupTTL = 30 * time.Minute

// Tracking is what anyone holding a tracking number may see (FR-036). It
// names no people, and gives the truck's position only roughly.
type Tracking struct {
	TrackingNumber string
	Status         string
	StatusLabel    string
	CompanyName    string
	CompanyPhone   string
	Origin         string
	Destination    string
	// The towns' own coordinates, not the customer's gate; 0 when the town
	// isn't one we know.
	OriginLat   float64
	OriginLng   float64
	DestLat     float64
	DestLng     float64
	ETA         *time.Time
	DeliveredAt *time.Time
	Late        bool
	LastSeen    *Position
	Steps       []Step
	Updates     []Update
	Confirmed   bool
	// KmLeft is roughly how far the truck has still to drive, by road, from
	// where it was last seen; 0 when that isn't known.
	KmLeft int
	// ConfirmByText: the receiver is texted a link to confirm the delivery.
	ConfirmByText bool
	// Lang is the language the words are in.
	Lang string
}

// Position is a rough last-known place.
type Position struct {
	Near string // a phrase: "near Adama", "45 km from Adama", "on the road"
	Lat  float64
	Lng  float64
	At   time.Time
}

// The stages of a load, as a customer is shown them.
const (
	StepBooked    = "booked"
	StepPreparing = "preparing"
	StepOnTheWay  = "on_the_way"
	StepArrived   = "arrived"
	StepDelivered = "delivered"
)

// Step is one stage of a load's progress.
type Step struct {
	Code    string
	Label   string
	Done    bool
	Current bool
	At      *time.Time // when it was reached, if it was
}

// Update is one line of a load's public history. Code is what happened:
// "booked", "assigned", "confirmed", or the status it moved to.
type Update struct {
	At     time.Time
	Code   string
	Label  string
	Detail string
}

// Load is one of a phone's loads, in a list.
type Load struct {
	TrackingNumber string
	Status         string
	CompanyName    string
	Origin         string
	Destination    string
	ETA            *time.Time
	DeliveredAt    *time.Time
	BookedAt       time.Time
}

// Delivery is what the holder of a confirmation link sees.
type Delivery struct {
	TrackingNumber string
	Status         string
	CompanyName    string
	CompanyPhone   string
	// Lang is the language the company writes to its customers in.
	Lang        string
	Origin      string
	Destination string
	Cargo       string
	DeliveredAt *time.Time
	Proof       *Proof // nil when none was recorded
	ConfirmedAt *time.Time
	// Problem is what the customer reported, if anything.
	Problem string
}

// Delivered reports whether the load is delivered, as one with a link is.
func (d *Delivery) Delivered() bool { return d.Status == shipments.StatusDelivered }

// Actions are the answers the delivery takes now. A problem found after
// confirming, with the boxes open, can still be reported.
func (d *Delivery) Actions() []string {
	switch {
	case !d.Delivered():
		return []string{}
	case d.ConfirmedAt == nil:
		return []string{ActionConfirm, ActionReport}
	default:
		return []string{ActionReport}
	}
}

// Proof is who took delivery and what was recorded of it.
type Proof struct {
	ReceivedBy string
	RecordedAt time.Time
	Signature  bool
	Photos     []int // their numbers, for ProofFile
}
