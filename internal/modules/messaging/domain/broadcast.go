// Package domain is the messaging module's rules: what a message to every driver may
// say, and who gets it by SMS too.
package domain

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// bodyLength is the most characters of a message, all of which may go by SMS.
const bodyLength = 500

// Body is what someone wrote to every driver, as it is sent.
func Body(written string) (string, error) {
	body := strings.TrimSpace(written)
	switch {
	case body == "":
		return "", apperror.Invalid("body", "Write a message.")
	case utf8.RuneCountInString(body) > bodyLength:
		return "", apperror.Invalid("body", "Keep it under 500 characters: it may go by SMS.")
	}
	return body, nil
}

// Text is the message as an SMS, which says who it is from.
func Text(company, sender, body string) string {
	return fmt.Sprintf("%s (%s) to all drivers: %s", company, sender, body)
}

// Recipient is a driver whom a message to every driver on the road reaches: one with a
// load assigned or under way.
type Recipient struct {
	ID    uuid.UUID
	Name  string
	Phone *string
	// LastSyncAt is when their app was last heard from; nil for never.
	LastSyncAt *time.Time
	// Loads are how many they have.
	Loads int
}

// ByText says whether the message goes to them by SMS as well: their app hasn't been
// heard from lately, or ever.
func (r Recipient) ByText(now time.Time) bool {
	return r.Phone != nil && (r.LastSyncAt == nil || now.Sub(*r.LastSyncAt) > notify.QuietAfter)
}

// Sent is a message that went to every driver on the road, for the office.
type Sent struct {
	ID     uuid.UUID
	Body   string
	Sender string
	At     time.Time
	// Drivers are how many it went to, and Texted how many of them got it by SMS too.
	Drivers, Texted int
}
