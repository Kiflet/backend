package domain

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/text"
)

const (
	// noteLength and messageLength are how much of what a person wrote an alert quotes.
	noteLength    = 140
	messageLength = 200
)

// Answer is what a change in a load's history does to the load's alerts.
type Answer struct {
	// Settles are the types of the open ones that it settles.
	Settles []string
	// OnceReviewed are those that it settles if none of the load's deliveries waits for
	// the office any more.
	OnceReviewed []string
	// Raises are the ones that it calls for, once the others are closed: a report takes
	// the place of the last one, which would hide it. A breakdown, then a delay, then an
	// accident is news three times.
	Raises []Alert
}

// AnswerTo is what a change in a load's history calls for. zone is where the companies
// are.
func AnswerTo(m shipments.Changed, zone *time.Location) Answer {
	c := change{Changed: m, zone: zone}
	switch m.Change.Type {
	case "status_changed":
		return c.moved()
	case "status_updated":
		return c.explained()
	case "conflict":
		return c.overtaken()
	case "pod_held":
		return c.held()
	case "pod_recorded":
		return c.proved()
	case "pod_accepted":
		return Answer{
			OnceReviewed: []string{DeliveryHeld, DeliveryOnCancelled}, Settles: []string{DeliveredNoProof},
		}
	case "pod_dismissed":
		return Answer{OnceReviewed: []string{DeliveryHeld, DeliveryOnCancelled}}
	case "customer_issue":
		return raise(c.alert(CustomerIssue, Critical, "%s reported a problem with %s: %s",
			m.Actor.Name, m.Shipment.TrackingNumber, text.Cut(m.Change.Note, messageLength)))
	case "message":
		return c.written()
	}
	return Answer{}
}

// change is one in a load's history.
type change struct {
	shipments.Changed
	zone *time.Location
}

func raise(a Alert) Answer { return Answer{Raises: []Alert{a}} }

// alert is one about the load, and about who has it now.
func (c change) alert(kind, severity, message string, args ...any) Alert {
	return Alert{
		TenantID: c.Shipment.TenantID, ShipmentID: c.Shipment.ID, DriverID: orNone(c.Shipment.DriverID),
		Type: kind, Severity: severity, Message: fmt.Sprintf(message, args...),
	}
}

// by is a, about another driver than the one who has the load now.
func (a Alert) by(driver uuid.UUID) Alert {
	a.DriverID = driver
	return a
}

// who is the name of who made the change.
func (c change) who(nobody string) string {
	if c.Actor.Name == "" {
		return nobody
	}
	return c.Actor.Name
}

// moved is for a load that has another status.
func (c change) moved() Answer {
	switch c.Change.To {
	case shipments.StatusIssue, shipments.StatusDelayed:
		return c.report("%s reported a %s on %s: %s")
	case shipments.StatusInTransit:
		return Answer{Settles: []string{DelayReported, IssueReported}}
	case shipments.StatusCancelled:
		return Answer{Settles: aboutTheRoad}
	case shipments.StatusDelivered:
		return c.delivered()
	}
	return Answer{}
}

// report is for a problem or a delay that the driver tells of.
func (c change) report(message string) Answer {
	kind, severity, what := DelayReported, Warning, "delay"
	if c.Change.To == shipments.StatusIssue {
		kind, severity, what = IssueReported, Critical, "problem"
	}
	why := words(text.KindReason, c.Change.Reason)
	if c.Change.Note != "" {
		why += " — " + text.Cut(c.Change.Note, noteLength)
	}
	return Answer{
		Settles: []string{kind},
		Raises:  []Alert{c.alert(kind, severity, message, c.who("The driver"), what, c.Shipment.TrackingNumber, why)},
	}
}

// explained is for a driver who says more of a problem or a delay.
func (c change) explained() Answer {
	if c.Change.Dated {
		return Answer{} // it was told by SMS already
	}
	return c.report("%s updated the %s on %s: %s")
}

func (c change) delivered() Answer {
	number, out := c.Shipment.TrackingNumber, Answer{Settles: aboutTheRoad}
	if c.Change.By == shipments.ByDriverText {
		out.Raises = append(out.Raises, c.alert(DeliveredNoProof, Warning,
			"%s reported %s delivered by SMS, without a signature or photos. Confirm with the customer.",
			c.who("The driver"), number))
	}
	if c.Change.Company.AlertOnDelivery {
		to := ""
		if c.Change.Recipient != "" {
			to = " to " + c.Change.Recipient
		}
		out.Raises = append(out.Raises, c.alert(Delivered, Info, "%s was delivered%s in %s.",
			number, to, shipments.Place(c.Shipment.DestinationCity, c.Shipment.DestinationAddress)))
	}
	return out
}

// overtaken is for a report that a phone kept until the office had changed the load.
func (c change) overtaken() Answer {
	if to := c.Change.To; to != shipments.StatusIssue && to != shipments.StatusDelayed {
		return Answer{}
	}
	return raise(c.alert(SyncConflict, Warning,
		"%s reported %s on %s while offline, after the shipment had been changed to %s.",
		c.Actor.Name, strings.ToLower(words(text.KindStatus, c.Change.To)), c.Shipment.TrackingNumber,
		words(text.KindStatus, c.Shipment.Status)))
}

// held is for a delivery that waits for the office.
func (c change) held() Answer {
	recipient, _ := c.Change.Details["recipient"].(string)
	reason, _ := c.Change.Details["reason"].(string)
	return raise(c.alert(DeliveryHeld, Critical,
		"%s recorded delivery of %s to %s at %s. %s Accept or dismiss it on the shipment page.",
		c.who("A driver"), c.Shipment.TrackingNumber, recipient,
		c.Change.OccurredAt.In(c.zone).Format("2 Jan 15:04"), proof.WhyHeld(text.Office, reason),
	).by(c.Change.DriverID))
}

// proved is for a proof of delivery that counts.
func (c change) proved() Answer {
	var out Answer
	number := c.Shipment.TrackingNumber
	switch p := c.Change.POD; {
	case p == nil:
	case !p.HaveFix:
		out = raise(c.alert(ProofElsewhere, Info,
			"Delivery of %s was recorded without a GPS fix, so its location could not be checked.", number,
		).by(p.Driver))
	case !p.Verified && c.Shipment.DestinationLat != nil:
		reason := ""
		if p.Reason != "" {
			reason = " The driver's reason: " + words(text.KindReason, p.Reason) + "."
		}
		out = raise(c.alert(ProofElsewhere, Warning, "Delivery of %s was recorded %s from the destination.%s",
			number, distance(p.Distance), reason).by(p.Driver))
	}
	if c.Shipment.Status == shipments.StatusDelivered {
		// The office confirmed it first, by phone or from the driver's text; this is the
		// proof that it lacked.
		out.Settles = []string{DeliveredNoProof}
	}
	return out
}

// written is for a message about the load.
func (c change) written() Answer {
	if !c.Actor.IsDriver() {
		return Answer{}
	}
	return raise(c.alert(DriverMessage, Info, "%s on %s: %s",
		c.Actor.Name, c.Shipment.TrackingNumber, text.Cut(c.Change.Note, messageLength)).by(c.Actor.UserID))
}

func orNone(id *uuid.UUID) uuid.UUID {
	if id == nil {
		return uuid.Nil
	}
	return *id
}
