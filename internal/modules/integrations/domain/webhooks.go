package domain

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// MostWebhooks is how many a company can have.
const MostWebhooks = 5

// What a webhook can be told of (AC-047.1).
const (
	ShipmentCreated = "shipment.created"
	StatusChanged   = "shipment.status_changed"
	Delivered       = "shipment.delivered"
	IssueReported   = "shipment.issue_reported"
	// Test is the message that someone has a webhook sent from its page.
	Test = "test"
)

// Events are what a webhook can ask for, in the order that people are shown them.
var Events = []string{ShipmentCreated, StatusChanged, Delivered, IssueReported}

// The errors of webhooks.
var (
	ErrNoWebhook       = apperror.NotFound("That webhook doesn't exist.")
	ErrNoMessage       = apperror.NotFound("That message doesn't exist or is still being sent.")
	ErrTooManyWebhooks = apperror.Limit(
		fmt.Sprintf("A company can have %d webhooks. Remove one that is no longer used.", MostWebhooks))
)

// Webhook is an address of a company's own that is told what happens to its loads.
type Webhook struct {
	ID     uuid.UUID
	URL    string
	Events []string
	// Secret is what its messages are signed with.
	Secret string
	// Active is false while it is paused: its messages wait for it.
	Active    bool
	Version   int32
	CreatedAt time.Time
}

// Listed is a webhook with how it does.
type Listed struct {
	Webhook
	// LastDeliveredAt is nil for one that has taken nothing yet.
	LastDeliveredAt *time.Time
	// FailedThisWeek are the messages given up on.
	FailedThisWeek int
}

// CheckEvents is what someone asked for, in the order of Events and each once.
func CheckEvents(asked []string) ([]string, error) {
	known := func(e string) bool { return slices.Contains(Events, e) }
	if len(asked) == 0 || slices.ContainsFunc(asked, func(e string) bool { return !known(e) }) {
		return nil, apperror.Invalid("events", "Choose at least one event.")
	}
	return slices.DeleteFunc(slices.Clone(Events), func(e string) bool { return !slices.Contains(asked, e) }), nil
}

// EventsOf is what webhooks are told of a change to a load: nothing for most, and two
// things for a delivery and for a problem, which are changes of status as well.
func EventsOf(c shipments.Change) []string {
	switch {
	case c.Type == "created":
		return []string{ShipmentCreated}
	case c.Type == "customer_issue":
		return []string{IssueReported}
	case c.Type != "status_changed" || c.From == c.To:
		return nil
	case c.To == shipments.StatusDelivered:
		return []string{StatusChanged, Delivered}
	case c.To == shipments.StatusIssue:
		return []string{StatusChanged, IssueReported}
	}
	return []string{StatusChanged}
}

// secretStart begins every secret, as Standard Webhooks says.
const secretStart = "whsec_"

// secretBytes are drawn at random for a secret.
const secretBytes = 24

// NewSecret is a secret to sign a webhook's messages with.
func NewSecret() string {
	drawn := make([]byte, secretBytes)
	rand.Read(drawn)
	return secretStart + base64.StdEncoding.EncodeToString(drawn)
}
