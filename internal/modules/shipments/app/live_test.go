package app

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/internal/platform/live"
)

// screens keep what each company's dashboards are told.
type screens map[uuid.UUID][]live.Update

func (s screens) Send(_ context.Context, company uuid.UUID, update live.Update) {
	s[company] = append(s[company], update)
}

func TestLiveChanged(t *testing.T) {
	told, company, id := screens{}, uuid.New(), uuid.New()
	l := NewLive(told)
	l.Changed(t.Context(), events.Event{TenantID: company, Payload: "something else"})
	if len(told) != 0 {
		t.Errorf("what isn't a change of a load was told: %+v", told)
	}
	l.Changed(t.Context(), events.Event{TenantID: company, Payload: shipments.Changed{
		ShipmentID: id.String(), TrackingNumber: "ET-20261229-AAAAAAAAAA", Status: "in_transit", Type: "status_changed",
	}})
	if len(told[company]) != 1 {
		t.Fatalf("told %+v", told)
	}
	got, err := json.Marshal(told[company][0])
	want := `{"data":{"change":"status_changed","id":"` + id.String() +
		`","status":"in_transit","status_label":"In transit","tracking_number":"ET-20261229-AAAAAAAAAA"},"type":"shipment"}`
	if err != nil || string(got) != want {
		t.Errorf("told %s, %v; want %s", got, err, want)
	}
}
