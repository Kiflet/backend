package domain

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/messaging"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/text"
)

var (
	abebe, sara, office = uuid.New(), uuid.New(), uuid.New()
	loadID              = uuid.New()
)

const tracking = "ET-20261119-7K3M9QX2PA"

func event(t *testing.T, kind string, payload any) notify.Event {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return notify.Event{Type: kind, Payload: raw}
}

// TestNoticesOf: what each change to a load means for drivers.
func TestNoticesOf(t *testing.T) {
	is := func(driver uuid.UUID, kind notify.PushKind, reason string) Notice {
		return Notice{Driver: driver, Kind: kind, Reason: reason, Load: loadID, Number: tracking, About: loadID.String()}
	}
	moved := is(abebe, notify.PushChanged, "")
	moved.Moved = true
	a, s := abebe.String(), sara.String()
	for name, tt := range map[string]struct {
		c    shipments.Changed
		want []Notice
	}{
		"booked for a driver": {
			shipments.Changed{Type: "assigned", Status: "assigned", DriverID: a, LoadDriverID: a, NewDriver: true},
			[]Notice{is(abebe, "load_assigned", "")},
		},
		"another truck": {
			shipments.Changed{Type: "assigned", Status: "assigned", DriverID: a, LoadDriverID: a},
			[]Notice{is(abebe, "load_changed", "")},
		},
		"given to another": {
			shipments.Changed{
				Type: "assigned", Status: "in_transit", DriverID: s, LoadDriverID: s, PreviousDriverID: a, NewDriver: true,
			},
			[]Notice{is(abebe, "load_cancelled", "reassigned"), is(sara, "load_assigned", "")},
		},
		"taken off": {
			shipments.Changed{Type: "unassigned", Status: "pending", FromStatus: "assigned", PreviousDriverID: a},
			[]Notice{is(abebe, "load_cancelled", "unassigned")},
		},
		"cancelled": {
			shipments.Changed{
				Type: "status_changed", Status: "cancelled", FromStatus: "assigned", ToStatus: "cancelled", LoadDriverID: a,
			},
			[]Notice{is(abebe, "load_cancelled", "cancelled")},
		},
		"reopened": {
			shipments.Changed{
				Type: "status_changed", Status: "assigned", FromStatus: "cancelled", ToStatus: "assigned", LoadDriverID: a,
			},
			[]Notice{is(abebe, "load_assigned", "")},
		},
		"reopened without its driver, who knew": {
			shipments.Changed{Type: "unassigned", Status: "pending", FromStatus: "cancelled", PreviousDriverID: a}, nil,
		},
		"moved by the office": {
			shipments.Changed{
				Type: "status_changed", Status: "arrived", FromStatus: "in_transit", ToStatus: "arrived", LoadDriverID: a,
			},
			[]Notice{is(abebe, "load_changed", "")},
		},
		"moved by the driver": {
			shipments.Changed{Type: "status_changed", Status: "arrived", ToStatus: "arrived", LoadDriverID: a, ActorID: a}, nil,
		},
		"goes elsewhere": {
			shipments.Changed{
				Type: "edited", Status: "assigned", LoadDriverID: a, VisibleToDriver: true, Fields: []string{"destination"},
			},
			[]Notice{moved},
		},
		"its value changed, which drivers don't see": {
			shipments.Changed{Type: "edited", Status: "assigned", LoadDriverID: a, Fields: []string{"cargo value"}}, nil,
		},
		"a message to the driver": {
			shipments.Changed{Type: "message", Status: "assigned", DriverID: a, LoadDriverID: a, VisibleToDriver: true},
			[]Notice{is(abebe, "message", "")},
		},
		"a message from the driver": {
			shipments.Changed{
				Type: "message", Status: "assigned", DriverID: a, LoadDriverID: a, ActorID: a, VisibleToDriver: true,
			}, nil,
		},
		"the office's own note": {shipments.Changed{Type: "note", Status: "assigned", LoadDriverID: a}, nil},
		"a late proof accepted": {
			shipments.Changed{Type: "assigned", Status: "delivered", DriverID: a, LoadDriverID: a, NewDriver: true}, nil,
		},
		"no driver yet": {shipments.Changed{Type: "created", Status: "pending"}, nil},
	} {
		tt.c.ShipmentID, tt.c.TrackingNumber = loadID.String(), tracking
		if tt.c.ActorID == "" {
			tt.c.ActorID = office.String()
		}
		got, err := NoticesOf(event(t, "shipment."+tt.c.Type, tt.c))
		if err != nil || !slices.Equal(got, tt.want) {
			t.Errorf("%s: %+v (%v), want %+v", name, got, err, tt.want)
		}
	}
}

func TestNoticesOfOtherEvents(t *testing.T) {
	sent := messaging.Broadcast{ID: uuid.New(), DriverIDs: []uuid.UUID{abebe, sara}}
	got, err := NoticesOf(event(t, messaging.BroadcastSent, sent))
	want := []Notice{
		{Driver: abebe, Kind: notify.PushMessage, About: sent.ID.String()},
		{Driver: sara, Kind: notify.PushMessage, About: sent.ID.String()},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("a message to every driver: %+v (%v)", got, err)
	}
	if got, err := NoticesOf(event(t, "tenant.created", nil)); err != nil || got != nil {
		t.Errorf("another module's event: %+v (%v)", got, err)
	}
	load := loadID.String()
	for name, e := range map[string]notify.Event{
		"a load's change that isn't one": event(t, "shipment.assigned", []int{}),
		"no load":                        event(t, "shipment.assigned", shipments.Changed{}),
		"a driver who isn't one": event(t, "shipment.assigned", shipments.Changed{
			ShipmentID: load, Type: "assigned", LoadDriverID: "abebe",
		}),
		"nor was the one before": event(t, "shipment.unassigned", shipments.Changed{
			ShipmentID: load, Type: "unassigned", PreviousDriverID: "abebe",
		}),
		"a message that isn't one":     event(t, messaging.BroadcastSent, []int{}),
		"a message to who isn't there": event(t, messaging.BroadcastSent, map[string]any{"driver_ids": []string{"abebe"}}),
	} {
		if got, err := NoticesOf(e); err == nil {
			t.Errorf("%s: %+v, want an error", name, got)
		}
	}
}

// TestHolds: a notice is dropped when its load has moved on since.
func TestHolds(t *testing.T) {
	for name, tt := range map[string]struct {
		kind   notify.PushKind
		driver *uuid.UUID
		status string
		want   bool
	}{
		"still theirs":              {notify.PushAssigned, &abebe, "assigned", true},
		"another's by now":          {notify.PushAssigned, &sara, "assigned", false},
		"no one's by now":           {notify.PushChanged, nil, "pending", false},
		"cancelled by now":          {notify.PushChanged, &abebe, "cancelled", false},
		"cancelled":                 {notify.PushCancelled, &abebe, "cancelled", true},
		"taken from them":           {notify.PushCancelled, &sara, "assigned", true},
		"taken, and given back now": {notify.PushCancelled, &abebe, "assigned", false},
	} {
		n := Notice{Driver: abebe, Kind: tt.kind}
		if got := n.Holds(shipments.Shipment{DriverID: tt.driver, Status: tt.status}); got != tt.want {
			t.Errorf("%s: %v, want %v", name, got, tt.want)
		}
	}
}

func TestNoticeWords(t *testing.T) {
	addis := time.FixedZone("EAT", 3*60*60)
	due := time.Date(2026, time.November, 20, 11, 0, 0, 0, time.UTC)
	dated := shipments.Shipment{DestinationCity: new("Hawassa"), EstimatedDelivery: &due}
	for name, tt := range map[string]struct {
		n           Notice
		load        shipments.Shipment
		title, body string
	}{
		"assigned": {
			Notice{Kind: notify.PushAssigned}, shipments.Shipment{DestinationAddress: "Lake road"},
			"New load X2PA", "To Lake road",
		},
		"with a time":     {Notice{Kind: notify.PushAssigned}, dated, "New load X2PA", "To Hawassa, due Fri 20 Nov 14:00"},
		"changed":         {Notice{Kind: notify.PushChanged}, dated, "Load X2PA changed", "The office changed it. Open Kiflet to see it."},
		"goes elsewhere":  {Notice{Kind: notify.PushChanged, Moved: true}, dated, "Load X2PA changed", "The office changed where it goes: now Hawassa."},
		"message on it":   {Notice{Kind: notify.PushMessage, Load: loadID}, shipments.Shipment{}, "Message from the office", "About load X2PA. Open Kiflet to read it."},
		"message to all":  {Notice{Kind: notify.PushMessage}, shipments.Shipment{}, "Message from the office", "Open Kiflet to read it."},
		"nothing we know": {Notice{Kind: "load_painted"}, dated, "", ""},
	} {
		tt.n.Number = tracking
		if title, body := tt.n.Words(text.English, tt.load, addis); title != tt.title || body != tt.body {
			t.Errorf("%s: %q, %q; want %q, %q", name, title, body, tt.title, tt.body)
		}
	}
	for _, reason := range []string{"cancelled", "reassigned", "unassigned"} {
		title, body := Notice{Kind: notify.PushCancelled, Reason: reason, Number: tracking}.Words(text.English, dated, addis)
		if title == "" || body == "" || body == "push.cancelled."+reason {
			t.Errorf("%s: %q, %q", reason, title, body)
		}
	}
}
