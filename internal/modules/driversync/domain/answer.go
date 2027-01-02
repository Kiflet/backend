package domain

import (
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments"
)

// ItemKind is what an item that a phone sent is.
type ItemKind string

// The items that a phone is told the outcome of. Positions are only counted.
const (
	ItemStatus  ItemKind = "status"
	ItemPOD     ItemKind = "pod"
	ItemMessage ItemKind = "message"
)

// Result is what became of one item that a phone sent.
type Result struct {
	Kind ItemKind
	// ClientID is the app's ID for it.
	ClientID string
	// Refused is why it wasn't kept; nil when it was.
	Refused *Refusal
}

// Outcome names the result for /metrics.
func (r Result) Outcome() string {
	switch {
	case r.Refused == nil:
		return "applied"
	case r.Refused.TryAgain:
		return "retry"
	default:
		return "refused"
	}
}

// Load is a load as the driver's app holds it.
type Load struct {
	shipments.Shipment
	// Plate is its vehicle's; empty without one.
	Plate string
	// SignedBefore are people who signed for this receiver before, newest first, to
	// suggest on the delivery screen.
	SignedBefore []string
}

// Removed is a load taken off a driver's phone, and why: one of Removals.
type Removed struct {
	Load   uuid.UUID
	Reason string
}

// Message is what the office wrote to a driver, or did to a load of theirs.
type Message struct {
	ID uuid.UUID
	// Load is the one it is about, and Number its tracking number; none for a message to
	// every driver.
	Load   uuid.UUID
	Number string
	// Text is the message as it is shown, in English for what the office did.
	Text string
	// Did is OfficeCancelled or OfficeReopened when the office did that to the load, for
	// the app to say in the driver's language; Note is then what the office wrote with
	// it, if anything.
	Did  string
	Note string
	From string
	At   time.Time
}

// What the office can do to a load that its driver is told of as a message.
const (
	OfficeCancelled = "cancelled"
	OfficeReopened  = "reopened"
)

// MessageOf is an entry of a load's history that the office addressed to its driver.
func MessageOf(e shipments.DriverMessage) Message {
	m := Message{
		ID: e.ID, Load: e.ShipmentID, Number: e.TrackingNumber, From: e.ActorName, At: e.CreatedAt,
	}
	if e.Note != nil {
		m.Text = *e.Note
	}
	if e.EventType != "status_changed" {
		return m
	}
	// Said even when the office wrote nothing.
	if e.ToStatus != nil && *e.ToStatus == shipments.StatusCancelled {
		m.Did, m.Note, m.Text = OfficeCancelled, m.Text, "The office cancelled this shipment."
	} else {
		m.Did, m.Text = OfficeReopened, "The office reopened this shipment."
	}
	if m.Note != "" {
		m.Text += " " + m.Note
	}
	return m
}
