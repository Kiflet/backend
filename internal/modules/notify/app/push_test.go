package app_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/notify/app"
	"github.com/kiflet/backend/internal/modules/shipments"
)

// TestFor: what each change to a load means for drivers.
func TestFor(t *testing.T) {
	const abebe, sara, office = "driver-abebe", "driver-sara", "office"
	is := func(driver, kind, reason string) app.Notice {
		return app.Notice{DriverID: driver, Kind: kind, Reason: reason, LoadID: "load", Number: "ET-7K3M", About: "load"}
	}
	moved := is(abebe, notify.PushChanged, "")
	moved.Moved = true
	for name, tc := range map[string]struct {
		c    shipments.Changed
		want []app.Notice
	}{
		"booked for a driver": {shipments.Changed{Type: "assigned", Status: "assigned", DriverID: abebe, LoadDriverID: abebe, NewDriver: true},
			[]app.Notice{is(abebe, "load_assigned", "")}},
		"another truck": {shipments.Changed{Type: "assigned", Status: "assigned", DriverID: abebe, LoadDriverID: abebe},
			[]app.Notice{is(abebe, "load_changed", "")}},
		"given to another": {shipments.Changed{Type: "assigned", Status: "in_transit", DriverID: sara, LoadDriverID: sara, PreviousDriverID: abebe, NewDriver: true},
			[]app.Notice{is(abebe, "load_cancelled", "reassigned"), is(sara, "load_assigned", "")}},
		"taken off": {shipments.Changed{Type: "unassigned", Status: "pending", FromStatus: "assigned", PreviousDriverID: abebe},
			[]app.Notice{is(abebe, "load_cancelled", "unassigned")}},
		"cancelled": {shipments.Changed{Type: "status_changed", Status: "cancelled", FromStatus: "assigned", ToStatus: "cancelled", LoadDriverID: abebe},
			[]app.Notice{is(abebe, "load_cancelled", "cancelled")}},
		"reopened": {shipments.Changed{Type: "status_changed", Status: "assigned", FromStatus: "cancelled", ToStatus: "assigned", LoadDriverID: abebe},
			[]app.Notice{is(abebe, "load_assigned", "")}},
		"reopened without its driver, who knew": {shipments.Changed{Type: "unassigned", Status: "pending", FromStatus: "cancelled", PreviousDriverID: abebe}, nil},
		"moved by the office": {shipments.Changed{Type: "status_changed", Status: "arrived", FromStatus: "in_transit", ToStatus: "arrived", LoadDriverID: abebe},
			[]app.Notice{is(abebe, "load_changed", "")}},
		"moved by the driver": {shipments.Changed{Type: "status_changed", Status: "arrived", ToStatus: "arrived", LoadDriverID: abebe, ActorID: abebe}, nil},
		"goes elsewhere": {shipments.Changed{Type: "edited", Status: "assigned", LoadDriverID: abebe, VisibleToDriver: true, Fields: []string{"destination"}},
			[]app.Notice{moved}},
		"its value changed, which drivers don't see": {shipments.Changed{Type: "edited", Status: "assigned", LoadDriverID: abebe, Fields: []string{"cargo value"}}, nil},
		"a message to the driver": {shipments.Changed{Type: "message", Status: "assigned", DriverID: abebe, LoadDriverID: abebe, VisibleToDriver: true},
			[]app.Notice{is(abebe, "message", "")}},
		"a message from the driver": {shipments.Changed{Type: "message", Status: "assigned", DriverID: abebe, LoadDriverID: abebe, ActorID: abebe, VisibleToDriver: true}, nil},
		"the office's own note":     {shipments.Changed{Type: "note", Status: "assigned", LoadDriverID: abebe}, nil},
		"a late proof accepted":     {shipments.Changed{Type: "assigned", Status: "delivered", DriverID: abebe, LoadDriverID: abebe, NewDriver: true}, nil},
		"no driver yet":             {shipments.Changed{Type: "created", Status: "pending"}, nil},
	} {
		tc.c.ShipmentID, tc.c.TrackingNumber = "load", "ET-7K3M"
		if tc.c.ActorID == "" {
			tc.c.ActorID = office
		}
		raw, _ := json.Marshal(tc.c)
		got, err := app.For(notify.Event{Type: "shipment." + tc.c.Type, Payload: raw})
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %+v (%v), want %+v", name, got, err, tc.want)
		}
	}

	raw, _ := json.Marshal(notify.Broadcast{BroadcastID: "b", DriverIDs: []string{abebe, sara}})
	got, err := app.For(notify.Event{Type: notify.BroadcastSent, Payload: raw})
	want := []app.Notice{{DriverID: abebe, Kind: "message", About: "b"}, {DriverID: sara, Kind: "message", About: "b"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("a broadcast: %+v (%v)", got, err)
	}
	if got, err := app.For(notify.Event{Type: "tenant.created", Payload: []byte(`{}`)}); err != nil || got != nil {
		t.Errorf("another module's event: %+v (%v)", got, err)
	}
	if _, err := app.For(notify.Event{Type: "shipment.assigned", Payload: []byte(`[]`)}); err == nil {
		t.Error("an event that can't be read is no error")
	}
}
