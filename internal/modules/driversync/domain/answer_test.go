package domain

import (
	"testing"

	"github.com/kiflet/backend/internal/modules/shipments"
)

func TestMessageOf(t *testing.T) {
	for name, c := range map[string]struct {
		event  string
		to     *string
		note   *string
		want   string
		did    string
		wanted string
	}{
		"a note":                      {"note", nil, new("Call me."), "Call me.", "", ""},
		"a note with nothing in it":   {"note", nil, nil, "", "", ""},
		"cancelled":                   {"status_changed", new("cancelled"), nil, "The office cancelled this shipment.", OfficeCancelled, ""},
		"cancelled, with the reason":  {"status_changed", new("cancelled"), new("No stock."), "The office cancelled this shipment. No stock.", OfficeCancelled, "No stock."},
		"put back":                    {"status_changed", new("pending"), nil, "The office reopened this shipment.", OfficeReopened, ""},
		"to a status that isn't said": {"status_changed", nil, nil, "The office reopened this shipment.", OfficeReopened, ""},
	} {
		got := MessageOf(shipments.DriverMessage{
			ID: event, ShipmentID: load, TrackingNumber: "ET-1", EventType: c.event, ToStatus: c.to, Note: c.note,
			ActorName: "Almaz", CreatedAt: now,
		})
		want := Message{ID: event, Load: load, Number: "ET-1", Text: c.want, Did: c.did, Note: c.wanted, From: "Almaz", At: now}
		if got != want {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
}
