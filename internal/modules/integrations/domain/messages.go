package domain

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/text"
)

// Messages follow Standard Webhooks (https://www.standardwebhooks.com): the headers
// webhook-id, webhook-timestamp and webhook-signature, signed with the webhook's secret,
// so that a receiver can check them with any of its libraries.

// Body is what a message says: what happened, when, and to what.
func Body(event string, at time.Time, data any) ([]byte, error) {
	return json.Marshal(map[string]any{"type": event, "timestamp": at.UTC().Format(time.RFC3339), "data": data})
}

// AboutShipment is what a message says of a change to a load: the load as it is now, and
// the entry of its history, both as the API has them. They are in English, since a
// company's systems have no language of their own. site is the public address.
func AboutShipment(m shipments.Changed, site string) map[string]any {
	c := m.Change
	entry := shipments.NewEventJSON(text.English, c.Type, c.From, c.To, c.Reason)
	entry.Note, entry.Source, entry.Actor = c.Note, m.Actor.Source, m.Actor.Name
	entry.Lat, entry.Lng, entry.At = c.Lat, c.Lng, m.OccurredAt.UTC()
	return map[string]any{"shipment": shipments.AsJSON(m.Shipment, site, text.English), "event": entry}
}

// Sign is a message's webhook-signature: the HMAC-SHA256 of its ID, its time and its
// body, keyed by the secret's bytes.
func Sign(secret, id string, at time.Time, body []byte) string {
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, secretStart))
	if err != nil {
		key = []byte(secret)
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + strconv.FormatInt(at.Unix(), 10) + "."))
	mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// State is how a message does, as people are shown it.
type State string

// The states of a message.
const (
	Sent     State = "delivered"
	Failed   State = "failed"
	Sending  State = "sending"
	Retrying State = "retrying"
	Waiting  State = "waiting"
	Paused   State = "paused"
)

// States are those.
var States = []State{Sent, Failed, Sending, Retrying, Waiting, Paused}

// queued is the status that a message waits with, whatever for.
const queued = "queued"

// Message is one that a webhook was sent, or is to be.
type Message struct {
	ID uuid.UUID
	// EventID is the same in every message about one event, and when one is sent again.
	EventID uuid.UUID
	Event   string
	State   State
	At      time.Time
	// Load is nil for a test.
	Load *Load
	// Payload is its body.
	Payload  []byte
	Attempts int
	// NextAttemptAt is nil unless it is to be tried again.
	NextAttemptAt *time.Time
	// Status, Response and TookMs are of the last answer, nil without one.
	Status   *int32
	Response *string
	TookMs   *int32
	// Error is why the last attempt failed.
	Error *string
}

// Load is the one that a message is about.
type Load struct {
	ID             uuid.UUID
	TrackingNumber string
}

// CanGoAgain says whether someone may have the message sent again: once it is over.
func (m Message) CanGoAgain() bool { return m.State == Sent || m.State == Failed }

// StateOf is how a message with this status does. active says whether its webhook is: a
// paused one's wait.
func StateOf(status string, attempts int, active bool) State {
	switch {
	case status != queued:
		return State(status)
	case !active:
		return Paused
	case attempts > 0:
		return Retrying
	}
	return Waiting
}

// waits are how long a message waits after each attempt that failed: seven attempts over
// about a day.
var waits = []time.Duration{
	time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour, 12 * time.Hour,
}

// RetryAfter is how long until a message goes again after so many attempts, and whether
// it does at all.
func RetryAfter(attempts int32) (wait time.Duration, again bool) {
	if attempts < 1 || int(attempts) > len(waits) {
		return 0, false
	}
	return waits[attempts-1], true
}

const (
	// answerKept is how much is kept of a receiver's answer, in letters.
	answerKept = 500
	// reasonKept is how much is kept of why a message didn't go.
	reasonKept = 300
)

// AnswerBegins is how a receiver's answer begins, as it is kept.
func AnswerBegins(answer []byte) string {
	kept := storable(string(answer))
	if utf8.RuneCountInString(kept) > answerKept {
		return string([]rune(kept)[:answerKept]) + "…"
	}
	return kept
}

// Reason is why a message didn't go, as it is kept.
func Reason(said string) string {
	kept := []rune(storable(said))
	return string(kept[:min(reasonKept, len(kept))])
}

// storable is a text without what Postgres refuses to keep as one: half a letter, and the
// NULs of an answer in UTF-16. One it refused would leave the message as if it were still
// being sent, and it would go again every few minutes for ever.
func storable(s string) string { return strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\x00", "") }
