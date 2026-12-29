// Package domain is the notify module's rules: how texts are counted, limited,
// tried again and reported on, and what a driver's text means. It knows
// nothing of the database or of a request.
package domain

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Parts is how many SMS a text goes as, which is what the provider charges:
// 160 characters in one, or 153 to a part when it is longer, in the GSM
// alphabet; 70 and 67 in Unicode, which Amharic needs. (The sandbox has a copy
// of its own: it may import only the standard library.)
func Parts(body string) int32 {
	single, each := 160, 153
	if strings.ContainsFunc(body, beyondGSM) {
		single, each = 70, 67
	}
	n := utf8.RuneCountInString(body)
	if n <= single {
		return 1
	}
	return int32((n + each - 1) / each)
}

func beyondGSM(r rune) bool {
	return r > '~' || (r < ' ' && r != '\n' && r != '\r')
}

// Allowance is how many texts a company may send, in parts. It keeps an
// account from sending spam at the platform's expense. A company that pays has
// no limit but the hour's: what it sends beyond its month is billed.
type Allowance struct {
	PerHour int64
	// Trial is how many a company on its free trial may send in all, since
	// TrialSince; none for one that pays.
	Trial      int64
	TrialSince time.Time
}

// OnTrial says whether the company is on its free trial.
func (a Allowance) OnTrial() bool { return a.Trial > 0 }

// Refusal is why a company's text isn't sent.
type Refusal struct {
	// Reason is kept with the text.
	Reason string
	// Alert is what the company is told.
	Alert string
}

// Hour refuses a text that takes the company over its limit for an hour, given
// what it sent in the last one; nil allows it.
func (a Allowance) Hour(sent int64, parts int32) *Refusal {
	if sent+int64(parts) <= a.PerHour {
		return nil
	}
	return &Refusal{
		Reason: fmt.Sprintf("the limit of %d text messages an hour was reached", a.PerHour),
		Alert: fmt.Sprintf("Text messages are paused: your company has sent %d in the last hour, the most allowed. "+
			"They start again as the hour goes by; texts not sent meanwhile are listed as skipped.", a.PerHour),
	}
}

// WholeTrial refuses a text beyond what the free trial includes, given what
// the company has sent since it began; nil allows it.
func (a Allowance) WholeTrial(sent int64, parts int32) *Refusal {
	if !a.OnTrial() || sent+int64(parts) <= a.Trial {
		return nil
	}
	return &Refusal{
		Reason: fmt.Sprintf("the free trial's %d text messages are used up", a.Trial),
		Alert: fmt.Sprintf("Your free trial's %d text messages are used up, so customers and drivers get no more "+
			"texts until an administrator chooses a plan on the Billing page.", a.Trial),
	}
}

// TextRetry is how long to wait before sending a text again after so many
// tries, and whether to: a minute, then five, then fifteen, then never.
func TextRetry(tries int32) (time.Duration, bool) {
	return retryAfter(tries, time.Minute, 5*time.Minute, 15*time.Minute)
}

// EmailRetry is TextRetry for an email. It waits longer: a mail server that is
// down is often down for a while, and nothing is lost by waiting.
func EmailRetry(tries int32) (time.Duration, bool) {
	return retryAfter(tries, time.Minute, 10*time.Minute, time.Hour, 6*time.Hour)
}

func retryAfter(tries int32, waits ...time.Duration) (time.Duration, bool) {
	if tries < 1 || int(tries) > len(waits) {
		return 0, false
	}
	return waits[tries-1], true
}

// Delivery is what the network said of a text that was sent.
type Delivery string

// The ends of a delivery.
const (
	Delivered   Delivery = "delivered"
	Undelivered Delivery = "undelivered"
)

// ParseDelivery reads a provider's word for what became of a text. Any other
// word, such as that it was sent to the network, isn't its end.
func ParseDelivery(word string) (Delivery, bool) {
	switch strings.ToLower(strings.TrimSpace(word)) {
	case "delivered", "delivrd":
		return Delivered, true
	case "undelivered", "undeliv", "failed", "rejected", "rejectd", "expired":
		return Undelivered, true
	}
	return "", false
}

// State is what became of a text: the status it is stored with or, for one
// that was sent, what the network said.
type State string

// States are the states of a text.
var States = []State{
	"queued", "sending", stateSent, State(Delivered), State(Undelivered), "failed", "received", "skipped",
}

const stateSent State = "sent"

// StateOf is the state of a text stored with a status and what the network
// said of it, if anything.
func StateOf(status string, d *string) State {
	if State(status) == stateSent && d != nil {
		return State(*d)
	}
	return State(status)
}

// LoggedText is a text sent or received, as the company's log has it.
type LoggedText struct {
	ID       uuid.UUID
	Incoming bool
	Phone    string
	// Body is missing when it held a code or a password.
	Body  *string
	State State
	// Error is why it wasn't sent or delivered.
	Error *string
	Tries int
	Parts int
	At    time.Time
	// DeliveredAt is when it reached the phone.
	DeliveredAt *time.Time
	// ShipmentID and TrackingNumber are the load it is about, if any.
	ShipmentID     *uuid.UUID
	TrackingNumber string
}
