package domain

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/text"
)

// Notice is a push to a driver, before it is known on which phones and in
// which language.
type Notice struct {
	Driver uuid.UUID
	Kind   notify.PushKind
	// Load is what it is about, and Number its tracking number. A message to
	// every driver has none.
	Load   uuid.UUID
	Number string
	// About tells one notice from another: the load, or the message to every
	// driver. A phone shows only the last about the same.
	About string
	// Reason is why a load was cancelled: driversync's Cancelled, Reassigned or
	// Unassigned.
	Reason string
	// Moved is set when where a changed load goes has changed.
	Moved bool
}

// NoticesOf are the notices an event means: what the office did to a driver's
// work. What drivers did themselves is no news to them.
func NoticesOf(e notify.Event) ([]Notice, error) {
	switch {
	case e.Type == notify.BroadcastSent:
		return noticesOfBroadcast(e.Payload)
	case strings.HasPrefix(e.Type, "shipment."):
		return noticesOfLoad(e.Payload)
	default:
		return nil, nil
	}
}

func noticesOfBroadcast(payload json.RawMessage) ([]Notice, error) {
	var b notify.Broadcast
	if err := json.Unmarshal(payload, &b); err != nil {
		return nil, err
	}
	out := make([]Notice, len(b.DriverIDs))
	for i, id := range b.DriverIDs {
		driver, err := uuid.Parse(id)
		if err != nil {
			return nil, fmt.Errorf("a driver's ID: %w", err)
		}
		out[i] = Notice{Driver: driver, Kind: notify.PushMessage, About: b.BroadcastID}
	}
	return out, nil
}

func noticesOfLoad(payload json.RawMessage) ([]Notice, error) {
	var c shipments.Changed
	if err := json.Unmarshal(payload, &c); err != nil {
		return nil, err
	}
	load, err := uuid.Parse(c.ShipmentID)
	if err != nil {
		return nil, fmt.Errorf("a load's ID: %w", err)
	}
	var out []Notice
	add := func(driver string, n Notice) error {
		n.Load, n.Number, n.About = load, c.TrackingNumber, c.ShipmentID
		if n.Driver, err = uuid.Parse(driver); err != nil {
			return fmt.Errorf("a driver's ID: %w", err)
		}
		out = append(out, n)
		return nil
	}
	// Whoever had it before. Of a cancelled load they were told when it was
	// cancelled.
	if had := c.PreviousDriverID; had != "" && had != c.LoadDriverID && c.FromStatus != shipments.StatusCancelled {
		lost := Notice{Kind: notify.PushCancelled, Reason: driversync.RemovalReason(c.Status, c.LoadDriverID != "")}
		if err := add(had, lost); err != nil {
			return nil, err
		}
	}
	if c.LoadDriverID == "" || c.LoadDriverID == c.ActorID {
		return out, nil
	}
	if n, ok := newsForDriver(c); ok {
		if err := add(c.LoadDriverID, n); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// newsForDriver is what a change means to the driver who has the load after
// it, if anything.
func newsForDriver(c shipments.Changed) (Notice, bool) {
	switch c.Type {
	case "assigned":
		if shipments.IsFinal(c.Status) { // a proof accepted from the driver who delivered it
			return Notice{}, false
		}
		if c.NewDriver {
			return Notice{Kind: notify.PushAssigned}, true
		}
		return Notice{Kind: notify.PushChanged}, true
	case "status_changed":
		if c.ToStatus == shipments.StatusCancelled {
			return Notice{Kind: notify.PushCancelled, Reason: driversync.Cancelled}, true
		}
		if c.FromStatus == shipments.StatusCancelled { // reopened
			return Notice{Kind: notify.PushAssigned}, true
		}
		return Notice{Kind: notify.PushChanged}, true
	case "edited":
		return Notice{Kind: notify.PushChanged, Moved: slices.Contains(c.Fields, "destination")}, c.VisibleToDriver
	case "message":
		return Notice{Kind: notify.PushMessage}, c.VisibleToDriver && c.DriverID == c.LoadDriverID
	default:
		return Notice{}, false
	}
}

// Holds says whether a notice is still true of its load, which may have moved
// on since the event.
func (n Notice) Holds(load shipments.Shipment) bool {
	theirs := load.DriverID != nil && *load.DriverID == n.Driver && load.Status != shipments.StatusCancelled
	return theirs != (n.Kind == notify.PushCancelled)
}

// Words are a notice's title and text in a driver's language. load is what it
// is about, which a message doesn't need. A push may show on a locked screen,
// so none names a customer.
func (n Notice) Words(lang string, load shipments.Shipment, zone *time.Location) (title, body string) {
	say := func(key string, args ...any) string { return text.T(lang, key, args...) }
	ref := shipments.ShortRef(n.Number)
	to := shipments.Place(load.DestinationCity, load.DestinationAddress)
	switch n.Kind {
	case notify.PushAssigned:
		if load.EstimatedDelivery == nil {
			return say("push.assigned", ref), say("push.assigned.to", to)
		}
		due := text.ShortWhen(lang, load.EstimatedDelivery.In(zone))
		return say("push.assigned", ref), say("push.assigned.due", to, due)
	case notify.PushChanged:
		if n.Moved {
			return say("push.changed", ref), say("push.changed.to", to)
		}
		return say("push.changed", ref), say("push.changed.open")
	case notify.PushCancelled:
		return say("push.cancelled", ref), say("push.cancelled." + n.Reason)
	case notify.PushMessage:
		if n.Load == uuid.Nil {
			return say("push.message"), say("push.message.all")
		}
		return say("push.message"), say("push.message.about", ref)
	default:
		return "", ""
	}
}
