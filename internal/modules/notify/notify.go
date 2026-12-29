// Package notify is the notify module (docs/architecture.md, section 4):
// how Kiflet reaches people who aren't looking at it: texts, email, and
// pushes to drivers' phones. It also reads the texts that drivers send. It owns
// sms_messages, sms_opt_outs, sms_early_reports, emails and push_tokens. What a
// text about a load says is still internal/service's.
//
// A push only says that something is new, by the load's reference: it may
// show on a locked screen, so no customer's name or number is in it. The
// app syncs to get the rest, so nothing is lost when a push is.
package notify

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/database"
)

// What a push is about: its data's "type", which the app opens the load or
// the messages by.
const (
	PushAssigned  = "load_assigned"
	PushChanged   = "load_changed"
	PushCancelled = "load_cancelled" // or taken from the driver: "reason" says which
	PushMessage   = "message"
)

// The app's notification channels a push shows in (Kiflet/mobile's
// docs/architecture.md, section 8). Android shows nothing in a channel the
// app hasn't made, so these change with the app.
const (
	ChannelWork     = "work"
	ChannelMessages = "messages"
)

// BroadcastSent is the event of a message to every driver on the road, and
// Broadcast its payload.
const BroadcastSent = "broadcast.sent"

// Broadcast says whom a message went to; its words stay out of the broker.
type Broadcast struct {
	BroadcastID string   `json:"broadcast_id"`
	SenderID    string   `json:"sender_id"`
	DriverIDs   []string `json:"driver_ids"`
}

// Event is a change on the bus, as RabbitMQ carries it.
type Event struct {
	Type       string
	TenantID   string
	OccurredAt time.Time
	Payload    json.RawMessage
}

// Phone is where to reach a driver's app: the token Expo gave the phone,
// and the sign-in it is good for.
type Phone struct {
	TenantID  uuid.UUID
	DriverID  uuid.UUID
	SessionID uuid.UUID
	DeviceID  string
	Platform  string // android or ios
	Token     string
}

// Pushes are the notifications to drivers' phones.
type Pushes interface {
	// Register keeps where to reach a phone, for as long as its sign-in.
	Register(ctx context.Context, p Phone) error
	// Tell sends drivers what events mean for them, and says for each
	// whether it must be tried again. An event that means nothing to a
	// driver, or came too long ago, is done.
	Tell(ctx context.Context, evs []Event) []error
	// CheckReceipts asks what became of the pushes sent a while ago, and
	// lets go of the phones that no longer have the app.
	CheckReceipts(ctx context.Context) error
	// Forget deletes a driver's tokens, in conn's transaction.
	Forget(ctx context.Context, conn database.Conn, tenantID, driverID uuid.UUID) error
}
