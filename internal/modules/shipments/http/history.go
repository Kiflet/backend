package http

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
)

// history is what happened to a load, as a company's own system reads it. Its
// entries are those that webhooks send, and not the generated type, which leaves
// out what is null.
type history struct {
	Data         []shipments.EventJSON `json:"data"`
	LastPosition *seenAt               `json:"last_position"`
}

type seenAt struct {
	Lat        float64   `json:"lat"`
	Lng        float64   `json:"lng"`
	RecordedAt time.Time `json:"recorded_at"`
}

// VisitShipmentEventsResponse writes it.
func (h history) VisitShipmentEventsResponse(w http.ResponseWriter) error {
	apihttp.WriteJSON(w, http.StatusOK, h)
	return nil
}

// ShipmentEvents is what happened to a load, oldest first, and where its truck was
// last seen.
func (h *Handler) ShipmentEvents(
	ctx context.Context, r api.ShipmentEventsRequestObject,
) (api.ShipmentEventsResponseObject, error) {
	found, err := h.bookings.Find(ctx, identity.ActorFrom(ctx).TenantID, r.Ref)
	if err != nil {
		return nil, err
	}
	events, err := h.page.History(ctx, found)
	if err != nil {
		return nil, err
	}
	seen, err := h.page.LastSeen(ctx, found)
	if err != nil {
		return nil, err
	}
	out := history{Data: make([]shipments.EventJSON, len(events))}
	for i, e := range events {
		out.Data[i] = eventOf(e, apihttp.Language(ctx))
	}
	if seen != nil {
		out.LastPosition = &seenAt{Lat: seen.Lat, Lng: seen.Lng, RecordedAt: seen.At.UTC()}
	}
	return out, nil
}

func eventOf(e shipments.Event, lang string) shipments.EventJSON {
	out := shipments.NewEventJSON(lang, e.EventType,
		database.OrZero(e.FromStatus), database.OrZero(e.ToStatus), database.OrZero(e.Reason))
	out.Note, out.Source, out.Actor = database.OrZero(e.Note), e.Source, e.ActorName
	out.Lat, out.Lng, out.At = e.Latitude, e.Longitude, e.OccurredAt.UTC()
	return out
}

// GetShipmentTimeline is what happened to a load, newest first, in the office's
// words.
func (h *Handler) GetShipmentTimeline(
	ctx context.Context, r api.GetShipmentTimelineRequestObject,
) (api.GetShipmentTimelineResponseObject, error) {
	found, err := h.bookings.Find(ctx, identity.ActorFrom(ctx).TenantID, r.Ref)
	if err != nil {
		return nil, err
	}
	events, err := h.page.History(ctx, found)
	if err != nil {
		return nil, err
	}
	names, err := h.page.DriverNames(ctx, found.TenantID)
	if err != nil {
		return nil, err
	}
	out := api.GetShipmentTimeline200JSONResponse{Items: make([]api.TimelineItem, len(events))}
	for i, e := range events {
		out.Items[len(events)-1-i] = timelineItem(e, names)
	}
	return out, nil
}

// timelineItem is an entry of a load's history in the office's words, for its page
// and for the overview's latest. names are those of the company's drivers.
func timelineItem(e shipments.Event, names map[uuid.UUID]string) api.TimelineItem {
	out := api.TimelineItem{
		Kind: e.EventType, Title: titleOf(e.EventType), Note: database.OrZero(e.Note),
		By: e.ActorName, Source: apihttp.Code(text.KindSource, e.Source),
		At: e.OccurredAt.UTC(), Lat: e.Latitude, Lng: e.Longitude,
	}
	about := factsOf(e.Details)
	switch e.EventType {
	case "edited":
		out.Detail = whatWasEdited(about, out.Note != "")
		out.Note = "" // the details say it already
	case "assigned":
		out.Title, out.Detail = whoWasGivenIt(e, about, names)
	case "unassigned":
		out.Title = nameOf(names, e.PreviousDriverID) + " taken off the shipment"
	case "status_changed":
		out.Title, out.Detail = domain.StatusLabel(database.OrZero(e.ToStatus)), reasonOf(e)
		out.Status = toStatus(e)
	case "status_updated":
		out.Title, out.Detail = whatWasUpdated(e, about)
		out.Status = toStatus(e)
	case "conflict":
		out.Status = toStatus(e)
	case "message":
		out.Title, out.Detail = whoWrote(e.Source, about)
	case "pod_recorded":
		out.Detail = whereRecorded(about)
	case "pod_held":
		if about.Reason != nil {
			out.Detail = proof.WhyHeld(text.Office, *about.Reason)
		}
	case "pod_accepted", "pod_dismissed":
		if about.Driver != nil {
			out.Detail = "Recorded by " + *about.Driver
		}
	}
	return out
}

// titleOf is what a kind of entry is called, whatever its details; one without
// words is shown by its name.
func titleOf(kind string) string {
	if title, ok := titles[kind]; ok {
		return title
	}
	return kind
}

var titles = map[string]string{
	"created":            "Shipment booked",
	"edited":             "Details edited",
	"note":               "Internal note",
	"pod_recorded":       "Proof of delivery recorded",
	"pod_held":           "Proof of delivery held for review",
	"pod_accepted":       "Held proof of delivery accepted",
	"pod_dismissed":      "Held proof of delivery dismissed",
	"customer_confirmed": "Customer confirmed receipt",
	"customer_issue":     "Customer reported a problem",
	"conflict":           "Offline update not applied",
}

// facts are what the entries of a history keep in their details, each kind its own.
type facts struct {
	// Fields are what was edited, in words.
	Fields []string `json:"fields"`
	// Vehicle is the plate of the vehicle that a load was given.
	Vehicle *string `json:"vehicle"`
	// Dates is the move told by SMS whose time this one says.
	Dates *string `json:"dates"`
	// SMS is a message that was texted too, and Auto one that was because its
	// driver's app was quiet.
	SMS  bool `json:"sms"`
	Auto bool `json:"auto"`
	// Verified says whether a delivery was recorded at its destination, HasFix
	// whether the phone knew where it was, and DistanceM how far away that is.
	Verified  *bool    `json:"location_verified"`
	HasFix    bool     `json:"has_fix"`
	DistanceM *float64 `json:"distance_m"`
	// Reason is why a proof was held, and Driver who recorded it.
	Reason *string `json:"reason"`
	Driver *string `json:"driver"`
}

// factsOf reads an entry's details. Those of another shape than this code writes
// are left out: the entry is still worth showing.
func factsOf(details []byte) facts {
	var about facts
	if len(details) > 0 {
		_ = json.Unmarshal(details, &about) //nolint:errcheck // it reads on past a field that it can't read
	}
	return about
}

func whatWasEdited(about facts, told bool) string {
	var detail string
	if about.Fields != nil {
		detail = "Changed " + strings.Join(about.Fields, ", ")
	}
	if told {
		detail += " · driver notified"
	}
	return detail
}

func whoWasGivenIt(e shipments.Event, about facts, names map[uuid.UUID]string) (title, detail string) {
	title = "Assigned to " + nameOf(names, e.DriverID)
	if e.PreviousDriverID != nil {
		title = "Reassigned from " + nameOf(names, e.PreviousDriverID) + " to " + nameOf(names, e.DriverID)
	}
	if about.Vehicle != nil {
		detail = "Vehicle " + *about.Vehicle
	}
	return title, detail
}

// nameOf is a driver's name, or words for one who isn't among them.
func nameOf(names map[uuid.UUID]string, id *uuid.UUID) string {
	if name, ok := names[database.OrZero(id)]; ok {
		return name
	}
	return "a driver"
}

func whatWasUpdated(e shipments.Event, about facts) (title, detail string) {
	status, detail := database.OrZero(e.ToStatus), reasonOf(e)
	if about.Dates != nil {
		const first = "First told by SMS; this is when it happened"
		if detail == "" {
			return domain.StatusLabel(status), first
		}
		return domain.StatusLabel(status), detail + " · " + first
	}
	if status == domain.StatusIssue {
		return "Problem updated", detail
	}
	return "Delay updated", detail
}

func whoWrote(source string, about facts) (title, detail string) {
	title = "Message to driver"
	if source == identity.SourceApp || source == identity.SourceSMS {
		title = "Message from driver"
	}
	switch {
	case about.SMS && about.Auto:
		detail = "Also sent by SMS: the driver's app hadn't synced for 15 minutes"
	case about.SMS:
		detail = "Also sent by SMS"
	}
	return title, detail
}

func whereRecorded(about facts) string {
	switch {
	case about.Verified == nil:
		return ""
	case *about.Verified:
		return "Location verified"
	case !about.HasFix:
		return "No GPS fix"
	case about.DistanceM == nil:
		return ""
	case *about.DistanceM < 1000:
		return fmt.Sprintf("Recorded %.0f m from the destination", *about.DistanceM)
	default:
		return fmt.Sprintf("Recorded %.1f km from the destination", *about.DistanceM/1000)
	}
}

func reasonOf(e shipments.Event) string {
	if e.Reason == nil {
		return ""
	}
	return domain.ReasonLabel(*e.Reason)
}

// toStatus is the status that an entry is about; nil for one without.
func toStatus(e shipments.Event) *string { return database.OrNull(database.OrZero(e.ToStatus)) }
