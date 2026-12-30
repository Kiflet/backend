package http

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/text"
)

func TestShipmentEvents(t *testing.T) {
	d := opened()
	d.whole.History = append(d.whole.History, shipments.Event{
		EventType: "status_changed", FromStatus: new("in_transit"), ToStatus: new("delayed"), Reason: new("checkpoint"),
		Note: new("At Mojo"), Source: "app", ActorName: "Abebe", Latitude: new(8.59), Longitude: new(39.12), OccurredAt: morning.In(addis),
	})
	const want = `{"data":[` +
		`{"type":"created","from_status":null,"to_status":null,"reason":null,"note":"","source":"web","actor":"Almaz","lat":null,"lng":null,"at":"2026-12-29T20:00:00Z"},` +
		`{"type":"status_changed","from_status":{"code":"in_transit","label":"In transit"},"to_status":{"code":"delayed","label":"Delayed"},` +
		`"reason":{"code":"checkpoint","label":"REASON"},"note":"At Mojo","source":"app","actor":"Abebe","lat":8.59,"lng":39.12,"at":"2026-12-30T05:00:00Z"}` +
		`],"last_position":{"lat":8.59,"lng":39.12,"recorded_at":"2026-12-30T04:59:00Z"}}`
	w := d.get(t, "/events")
	reason := text.Label(text.English, text.Office, text.KindReason, "checkpoint")
	if got := strings.TrimSpace(w.Body.String()); w.Code != http.StatusOK || got != strings.Replace(want, "REASON", reason, 1) {
		t.Errorf("answered %d\n%s\nwant\n%s", w.Code, got, want)
	}

	d.whole.History, d.whole.Seen = nil, nil
	if got := strings.TrimSpace(d.get(t, "/events").Body.String()); got != `{"data":[],"last_position":null}` {
		t.Errorf("with nothing, answered %s", got)
	}
}

func TestGetShipmentTimeline(t *testing.T) {
	d := opened()
	d.whole.History = append(d.whole.History, shipments.Event{
		EventType: "assigned", DriverID: &driver, ActorName: "Almaz", Source: "dashboard", OccurredAt: morning.In(addis),
	})
	var got api.ShipmentTimeline
	read(t, d.get(t, "/timeline"), http.StatusOK, &got)
	if len(got.Items) != 2 || got.Items[0].Title != "Assigned to Abebe" || got.Items[1].Title != "Shipment booked" {
		t.Fatalf("answered %+v", got)
	}
	if it := got.Items[0]; it.At != morning || it.By != "Almaz" || it.Kind != "assigned" || it.Source.Code != "dashboard" || it.Source.Label == "" || it.Status != nil {
		t.Errorf("the newest: %+v", it)
	}
}

// Every kind of entry, in the office's words.
func TestTimelineItem(t *testing.T) {
	other, gone := uuid.New(), uuid.New()
	names := map[uuid.UUID]string{driver: "Abebe", other: "Bekele"}
	checkpoint := text.Label(text.English, text.Office, text.KindReason, "checkpoint")
	for name, c := range map[string]struct {
		event                       shipments.Event
		title, detail, note, status string
	}{
		"booked":     {event: shipments.Event{EventType: "created"}, title: "Shipment booked"},
		"of no kind": {event: shipments.Event{EventType: "eaten", Note: new("Yes")}, title: "eaten", note: "Yes"},
		"edited": {
			event: shipments.Event{EventType: "edited", Details: []byte(`{"fields":["cargo","due time"]}`)},
			title: "Details edited", detail: "Changed cargo, due time",
		},
		"edited, and the driver told": {
			event: shipments.Event{EventType: "edited", Note: new("Changed cargo"), Details: []byte(`{"fields":["cargo"]}`)},
			title: "Details edited", detail: "Changed cargo · driver notified",
		},
		"assigned with a vehicle": {
			event: shipments.Event{EventType: "assigned", DriverID: &driver, Details: []byte(`{"vehicle":"3-A1 AA"}`)},
			title: "Assigned to Abebe", detail: "Vehicle 3-A1 AA",
		},
		"reassigned": {
			event: shipments.Event{EventType: "assigned", DriverID: &driver, PreviousDriverID: &other}, title: "Reassigned from Bekele to Abebe",
		},
		"assigned to one not known": {event: shipments.Event{EventType: "assigned", DriverID: &gone}, title: "Assigned to a driver"},
		"unassigned": {
			event: shipments.Event{EventType: "unassigned", PreviousDriverID: &other}, title: "Bekele taken off the shipment",
		},
		"moved": {
			event: shipments.Event{EventType: "status_changed", ToStatus: new("in_transit"), Note: new("Left")},
			title: "In transit", note: "Left", status: "in_transit",
		},
		"moved, for a reason": {
			event: shipments.Event{EventType: "status_changed", ToStatus: new("delayed"), Reason: new("checkpoint")},
			title: "Delayed", detail: checkpoint, status: "delayed",
		},
		"a delay updated": {
			event: shipments.Event{EventType: "status_updated", ToStatus: new("delayed"), Reason: new("checkpoint")},
			title: "Delay updated", detail: checkpoint, status: "delayed",
		},
		"a problem updated": {
			event: shipments.Event{EventType: "status_updated", ToStatus: new("issue")}, title: "Problem updated", status: "issue",
		},
		"told by SMS before": {
			event: shipments.Event{EventType: "status_updated", ToStatus: new("arrived"), Details: []byte(`{"dates":"x"}`)},
			title: "Arrived", detail: "First told by SMS; this is when it happened", status: "arrived",
		},
		"told by SMS before, for a reason": {
			event: shipments.Event{EventType: "status_updated", ToStatus: new("delayed"), Reason: new("checkpoint"), Details: []byte(`{"dates":"x"}`)},
			title: "Delayed", detail: checkpoint + " · First told by SMS; this is when it happened", status: "delayed",
		},
		"a note":            {event: shipments.Event{EventType: "note", Note: new("Call them")}, title: "Internal note", note: "Call them"},
		"from the driver":   {event: shipments.Event{EventType: "message", Source: "app"}, title: "Message from driver"},
		"from their phone":  {event: shipments.Event{EventType: "message", Source: "sms"}, title: "Message from driver"},
		"to the driver":     {event: shipments.Event{EventType: "message", Source: "dashboard"}, title: "Message to driver"},
		"to them, not sent": {event: shipments.Event{EventType: "message", Details: []byte(`{"sms":false,"auto":true}`)}, title: "Message to driver"},
		"to them, texted": {
			event: shipments.Event{EventType: "message", Details: []byte(`{"sms":true,"auto":false}`)}, title: "Message to driver", detail: "Also sent by SMS",
		},
		"to them, texted for them": {
			event: shipments.Event{EventType: "message", Details: []byte(`{"sms":true,"auto":true}`)},
			title: "Message to driver", detail: "Also sent by SMS: the driver's app hadn't synced for 15 minutes",
		},
		"recorded there": {
			event: shipments.Event{EventType: "pod_recorded", Details: []byte(`{"location_verified":true,"has_fix":true,"distance_m":4}`)},
			title: "Proof of delivery recorded", detail: "Location verified",
		},
		"recorded near": {
			event: shipments.Event{EventType: "pod_recorded", Details: []byte(`{"location_verified":false,"has_fix":true,"distance_m":999}`)},
			title: "Proof of delivery recorded", detail: "Recorded 999 m from the destination",
		},
		"recorded far away": {
			event: shipments.Event{EventType: "pod_recorded", Details: []byte(`{"location_verified":false,"has_fix":true,"distance_m":4260}`)},
			title: "Proof of delivery recorded", detail: "Recorded 4.3 km from the destination",
		},
		"recorded without a position": {
			event: shipments.Event{EventType: "pod_recorded", Details: []byte(`{"location_verified":false,"has_fix":false,"distance_m":0}`)},
			title: "Proof of delivery recorded", detail: "No GPS fix",
		},
		"recorded, no one says how far": {
			event: shipments.Event{EventType: "pod_recorded", Details: []byte(`{"location_verified":false,"has_fix":true}`)}, title: "Proof of delivery recorded",
		},
		"recorded, no one says where": {event: shipments.Event{EventType: "pod_recorded"}, title: "Proof of delivery recorded"},
		"held": {
			event: shipments.Event{EventType: "pod_held", Details: []byte(`{"reason":"reassigned"}`)},
			title: "Proof of delivery held for review", detail: proof.WhyHeld(text.Office, proof.HeldReassigned),
		},
		"held, no one says why": {event: shipments.Event{EventType: "pod_held"}, title: "Proof of delivery held for review"},
		"accepted": {
			event: shipments.Event{EventType: "pod_accepted", Details: []byte(`{"driver":"Abebe"}`)}, title: "Held proof of delivery accepted", detail: "Recorded by Abebe",
		},
		"dismissed":     {event: shipments.Event{EventType: "pod_dismissed"}, title: "Held proof of delivery dismissed"},
		"confirmed":     {event: shipments.Event{EventType: "customer_confirmed"}, title: "Customer confirmed receipt"},
		"complained of": {event: shipments.Event{EventType: "customer_issue", Note: new("Torn")}, title: "Customer reported a problem", note: "Torn"},
		"too late": {
			event: shipments.Event{EventType: "conflict", ToStatus: new("arrived")}, title: "Offline update not applied", status: "arrived",
		},
		"with details of another shape": {
			event: shipments.Event{EventType: "assigned", DriverID: &driver, Details: []byte(`{"fields":3,"vehicle":"3-A1 AA"}`)},
			title: "Assigned to Abebe", detail: "Vehicle 3-A1 AA",
		},
	} {
		c.event.OccurredAt = morning.In(time.FixedZone("", 3600))
		got := TimelineItem(c.event, names)
		status := ""
		if got.Status != nil {
			status = *got.Status
		}
		if got.Title != c.title || got.Detail != c.detail || got.Note != c.note || status != c.status || got.At != morning {
			t.Errorf("%s: %+v (%q)", name, got, status)
		}
	}
}
