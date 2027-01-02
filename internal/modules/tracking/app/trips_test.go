package app

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tracking/store"
)

// onTheRoad is a load that left an hour ago.
func onTheRoad() shipments.Shipment {
	return shipments.Shipment{
		ID: load, TenantID: company, DriverID: &abebe.UserID, Status: shipments.StatusInTransit,
		CreatedAt: now.Add(-2 * time.Hour), PickedUpAt: new(now.Add(-time.Hour)),
	}
}

func position(ago int) store.ListShipmentRouteRow {
	return store.ListShipmentRouteRow{
		Latitude: 9, Longitude: 39, AccuracyMeters: new(float32(12.5)), SpeedKph: new(float32(42.3)), BatteryLevel: new(int16(81)),
		RecordedAt: now.Add(-time.Duration(ago) * time.Minute),
	}
}

func TestTrail(t *testing.T) {
	p := nothing()
	trips := NewTrips(p, p.clock)
	p.finds["ListShipmentRoute"] = []any{position(2), store.ListShipmentRouteRow{Latitude: 9, Longitude: 39, RecordedAt: now}}
	trail, capped, err := trips.Trail(t.Context(), onTheRoad())
	if err != nil || capped || len(trail) != 2 || p.copied {
		t.Fatalf("%+v, capped %t, %v, from the copy %t", trail, capped, err, p.copied)
	}
	if got := trail[0]; *got.Accuracy != 12.5 || *got.Battery != 81 || !got.At.Equal(now.Add(-2*time.Minute)) || got.Lat != 9 || got.Lng != 39 {
		t.Errorf("%+v", got)
	}
	if got := trail[1]; got.Accuracy != nil || got.Speed != nil || got.Battery != nil {
		t.Errorf("a phone that didn't say: %+v", got)
	}
	// Of its company, from when it was booked, its driver's while it was on the truck.
	if got := p.gave["ListShipmentRoute"][0]; got[0] != company || got[1] != now.Add(-2*time.Hour) || got[2] != load || *got[3].(*uuid.UUID) != abebe.UserID ||
		got[4] != now.Add(-time.Hour) || got[5] != now || got[6] != int32(2000) {
		t.Errorf("asked with %v", got)
	}

	for range trailMost - 2 {
		p.finds["ListShipmentRoute"] = append(p.finds["ListShipmentRoute"], position(1))
	}
	if trail, capped, err := trips.Trail(t.Context(), onTheRoad()); err != nil || !capped || len(trail) != trailMost {
		t.Errorf("%d positions, capped %t, %v", len(trail), capped, err)
	}

	all, err := trips.Every(t.Context(), onTheRoad())
	if err != nil || len(all) != trailMost || !p.copied || p.gave["ListShipmentRoute"][2][6] != int32(200000) {
		t.Errorf("for a file: %d positions, %v, from the copy %t", len(all), err, p.copied)
	}

	p.fails["ListShipmentRoute"] = errDown
	if _, _, err := trips.Trail(t.Context(), onTheRoad()); !errors.Is(err, errDown) {
		t.Errorf("a trail: %v", err)
	}
	if _, err := trips.Every(t.Context(), onTheRoad()); !errors.Is(err, errDown) {
		t.Errorf("a file: %v", err)
	}
	if _, err := trips.LastSeen(t.Context(), onTheRoad()); !errors.Is(err, errDown) {
		t.Errorf("the last: %v", err)
	}
}

func TestLastSeen(t *testing.T) {
	p := nothing()
	trips := NewTrips(p, p.clock)
	if seen, err := trips.LastSeen(t.Context(), onTheRoad()); seen != nil || err != nil {
		t.Errorf("never seen: %+v, %v", seen, err)
	}
	p.finds["ListShipmentRoute"] = []any{position(3)}
	// 42.3 is 42.29999923706055 as it is kept.
	if seen, err := trips.LastSeen(t.Context(), onTheRoad()); err != nil || *seen.SpeedKPH != 42.3 || *seen.Battery != 81 || !seen.At.Equal(now.Add(-3*time.Minute)) {
		t.Errorf("%+v, %v", seen, err)
	}
	p.finds["ListShipmentRoute"] = []any{store.ListShipmentRouteRow{RecordedAt: now}}
	if seen, err := trips.LastSeen(t.Context(), onTheRoad()); err != nil || seen.SpeedKPH != nil || seen.Battery != nil {
		t.Errorf("a phone that didn't say: %+v, %v", seen, err)
	}
}

func TestLastFix(t *testing.T) {
	p := nothing()
	trips := NewTrips(p, p.clock)
	if seen, err := trips.LastFix(t.Context(), onTheRoad()); seen != nil || err != nil {
		t.Errorf("never seen: %+v, %v", seen, err)
	}
	p.finds["GetLatestShipmentPosition"] = []any{store.GetLatestShipmentPositionRow{Latitude: 8.75, Longitude: 39, RecordedAt: now}}
	if seen, err := trips.LastFix(t.Context(), onTheRoad()); err != nil || *seen != (shipments.Seen{Lat: 8.75, Lng: 39, At: now}) {
		t.Errorf("%+v, %v", seen, err)
	}
	// Not from before it left, when the truck was on another trip.
	if got := p.gave["GetLatestShipmentPosition"][0]; got[0] != company || *got[1].(*uuid.UUID) != abebe.UserID || got[2] != now.Add(-time.Hour) || got[3] != load {
		t.Errorf("asked with %v", got)
	}
	p.fails["GetLatestShipmentPosition"] = errDown
	if _, err := trips.LastFix(t.Context(), onTheRoad()); !errors.Is(err, errDown) {
		t.Errorf("a lost connection: %v", err)
	}
}
