// Package messaging is the messaging module (docs/architecture.md, section 4): what
// the office writes to every driver on the road at once (FR-035 AC-035.4). It owns
// broadcasts and broadcast_recipients. What the office and a driver write to each other
// about a load is part of the load's history, which the shipments module keeps
// (shipments/app.Notes).
//
// This package is what other modules may use of it: its types and its event. The rules
// are in domain, the use cases in app and the API's operations in http.
package messaging

import (
	"time"

	"github.com/google/uuid"
)

// BroadcastSent is the event of a message to every driver on the road, whose payload is
// a Broadcast. The drivers' feed and their pushes come of it.
const BroadcastSent = "broadcast.sent"

// Broadcast says whom a message went to; its words stay out of the broker.
type Broadcast struct {
	ID        uuid.UUID   `json:"broadcast_id"`
	SenderID  uuid.UUID   `json:"sender_id"`
	DriverIDs []uuid.UUID `json:"driver_ids"`
}

// Message is a message to every driver on the road, as one of them reads it.
type Message struct {
	ID   uuid.UUID
	Body string
	// Sender is the name of who sent it.
	Sender string
	At     time.Time
}

// DriverQuery asks for the messages that reached a driver.
type DriverQuery struct {
	TenantID uuid.UUID
	DriverID uuid.UUID
	// IDs are those asked for; nil asks for every one since a time.
	IDs   []uuid.UUID
	Since time.Time
	// Max is the most to read, the newest ones.
	Max int32
}
