package domain

import (
	"slices"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/shipments"
)

func TestTripOf(t *testing.T) {
	booked, left, came := now.Add(-9*time.Hour), now.Add(-8*time.Hour), now.Add(-2*time.Hour)
	for name, c := range map[string]struct {
		load shipments.Shipment
		want Trip
	}{
		"not collected yet": {
			shipments.Shipment{Status: shipments.StatusAssigned, CreatedAt: booked}, Trip{From: booked, Until: now, NotBefore: booked},
		},
		"on the road": {
			shipments.Shipment{Status: shipments.StatusInTransit, CreatedAt: booked, PickedUpAt: &left, StatusChangedAt: &left},
			Trip{From: left, Until: now, NotBefore: booked},
		},
		"booked after it left": {
			shipments.Shipment{Status: shipments.StatusInTransit, CreatedAt: left, PickedUpAt: &booked},
			Trip{From: booked, Until: now, NotBefore: booked},
		},
		"delivered": {
			shipments.Shipment{Status: shipments.StatusDelivered, CreatedAt: booked, PickedUpAt: &left, ActualDelivery: &came, StatusChangedAt: &now},
			Trip{From: left, Until: came, NotBefore: booked},
		},
		"cancelled on the road": {
			shipments.Shipment{Status: shipments.StatusCancelled, CreatedAt: booked, PickedUpAt: &left, StatusChangedAt: &came},
			Trip{From: left, Until: came, NotBefore: booked},
		},
		"cancelled, and it isn't known when": {
			shipments.Shipment{Status: shipments.StatusCancelled, CreatedAt: booked}, Trip{From: booked, Until: now, NotBefore: booked},
		},
	} {
		if got := TripOf(c.load, now); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

// A trail has a gap only where the phone was quiet for a while and the truck moved
// meanwhile: a long stop, or a position every 15 minutes while saving battery, is not
// one.
func TestGaps(t *testing.T) {
	at := func(minute int, lat float64) Position {
		return Position{Lat: lat, Lng: 38.74, At: now.Add(time.Duration(minute) * time.Minute)}
	}
	got := Gaps([]Position{
		at(0, 9.00),
		at(1, 9.01),    // a minute on, 1 km on
		at(16, 9.10),   // 15 minutes on, saving battery
		at(76, 9.1001), // an hour parked
		at(136, 9.60),  // an hour without positions, 55 km on: a gap
		at(137, 9.61),
	})
	if want := []Gap{{At: 4, Silence: time.Hour}}; !slices.Equal(got, want) {
		t.Errorf("gaps = %+v, want %+v", got, want)
	}
	if got := Gaps(nil); got != nil {
		t.Errorf("no positions: %+v", got)
	}
}
