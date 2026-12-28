package web

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
)

// activityEvent is an entry of the company's activity as its shipment's
// history has it.
func activityEvent(a shipments.ActivityEntry) shipments.Event {
	return shipments.Event{
		ID: a.ID, ShipmentID: a.ShipmentID, EventType: a.EventType, FromStatus: a.FromStatus, ToStatus: a.ToStatus,
		DriverID: a.DriverID, PreviousDriverID: a.PreviousDriverID, ActorName: a.ActorName, Source: a.Source,
		Note: a.Note, Reason: a.Reason, Details: a.Details, OccurredAt: a.OccurredAt, CreatedAt: a.CreatedAt,
	}
}

type timelineItem struct {
	Kind           string
	Title          string
	Detail         string
	Note           string
	Actor          string
	Source         string
	At             time.Time
	Status         string
	TrackingNumber string
	ShipmentID     string
	Lat, Lng       *float64
}

func timelineFrom(e shipments.Event, names map[uuid.UUID]string) timelineItem {
	it := timelineItem{
		Kind: e.EventType, Actor: e.ActorName, Source: text.Label(text.English, text.Office, text.KindSource, e.Source), At: e.OccurredAt,
		Note: deref(e.Note), Lat: e.Latitude, Lng: e.Longitude,
	}
	name := func(id uuid.UUID) string {
		if n, ok := names[id]; ok {
			return n
		}
		return "a driver"
	}
	var details map[string]any
	if len(e.Details) > 0 {
		_ = json.Unmarshal(e.Details, &details)
	}
	switch e.EventType {
	case "created":
		it.Title = "Shipment booked"
	case "edited":
		it.Title = "Details edited"
		if f, ok := details["fields"].([]any); ok {
			parts := make([]string, 0, len(f))
			for _, x := range f {
				parts = append(parts, fmt.Sprint(x))
			}
			it.Detail = "Changed " + strings.Join(parts, ", ")
		}
		if it.Note != "" {
			it.Note = "" // the field list says it already
			it.Detail += " · driver notified"
		}
	case "assigned":
		if e.PreviousDriverID != nil {
			it.Title = fmt.Sprintf("Reassigned from %s to %s", name(database.OrZero(e.PreviousDriverID)), name(database.OrZero(e.DriverID)))
		} else {
			it.Title = "Assigned to " + name(database.OrZero(e.DriverID))
		}
		if v, ok := details["vehicle"].(string); ok {
			it.Detail = "Vehicle " + v
		}
	case "unassigned":
		it.Title = name(database.OrZero(e.PreviousDriverID)) + " taken off the shipment"
	case "status_changed":
		to := deref(e.ToStatus)
		it.Status = to
		it.Title = model.StatusLabel(to)
		if e.Reason != nil {
			it.Detail = model.ReasonLabel(*e.Reason)
		}
	case "status_updated":
		to := deref(e.ToStatus)
		it.Status = to
		it.Title = "Delay updated"
		if to == model.StatusIssue {
			it.Title = "Problem updated"
		}
		if e.Reason != nil {
			it.Detail = model.ReasonLabel(*e.Reason)
		}
		if _, ok := details["dates"]; ok {
			it.Title = model.StatusLabel(to)
			it.Detail = strings.TrimPrefix(it.Detail+" · First told by SMS; this is when it happened", " · ")
		}
	case "note":
		it.Title = "Internal note"
	case "message":
		if e.Source == service.SourceApp || e.Source == service.SourceSMS {
			it.Title = "Message from driver"
		} else {
			it.Title = "Message to driver"
		}
		if sms, _ := details["sms"].(bool); sms {
			it.Detail = "Also sent by SMS"
			if auto, _ := details["auto"].(bool); auto {
				it.Detail += ": the driver's app hadn't synced for 15 minutes"
			}
		}
	case "pod_recorded":
		it.Title = "Proof of delivery recorded"
		if v, ok := details["location_verified"].(bool); ok {
			if v {
				it.Detail = "Location verified"
			} else if has, _ := details["has_fix"].(bool); has {
				if d, ok := details["distance_m"].(float64); ok {
					it.Detail = fmt.Sprintf("Recorded %s from the destination", formatMeters(d))
				}
			} else {
				it.Detail = "No GPS fix"
			}
		}
	case "pod_held":
		it.Title = "Proof of delivery held for review"
		if why, ok := details["reason"].(string); ok {
			it.Detail = service.HeldReasonLabel(why)
		}
	case "pod_accepted":
		it.Title = "Held proof of delivery accepted"
		if who, ok := details["driver"].(string); ok {
			it.Detail = "Recorded by " + who
		}
	case "pod_dismissed":
		it.Title = "Held proof of delivery dismissed"
		if who, ok := details["driver"].(string); ok {
			it.Detail = "Recorded by " + who
		}
	case "customer_confirmed":
		it.Title = "Customer confirmed receipt"
	case "customer_issue":
		it.Title = "Customer reported a problem"
	case "conflict":
		it.Title = "Offline update not applied"
		it.Status = deref(e.ToStatus)
	default:
		it.Title = e.EventType
	}
	return it
}

func formatMeters(m float64) string {
	if m < 1000 {
		return fmt.Sprintf("%.0f m", m)
	}
	return fmt.Sprintf("%.1f km", m/1000)
}
