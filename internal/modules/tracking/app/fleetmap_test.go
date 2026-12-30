package app

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tracking/store"
)

func TestFleet(t *testing.T) {
	p := nothing()
	// Half-way from Addis Ababa to Adama.
	p.finds["ListDriversOnMap"] = []any{store.ListDriversOnMapRow{
		DriverID: abebe.UserID, DriverName: abebe.Name, DriverPhone: new("0911000001"), Latitude: 8.785, Longitude: 39.005,
		SpeedKph: 61.5, BatteryLevel: new(int32(80)), RecordedAt: now.Add(-time.Minute), LastSyncAt: &now, TrackingPaused: true, PowerSaving: true,
	}}
	carried := store.ListLoadsOnMapRow{
		ID: load, TrackingNumber: "ET-1", Status: shipments.StatusInTransit, Priority: "high", CustomerName: "Abay Traders",
		OriginCity: new("Addis Ababa"), OriginLat: new(9.03), OriginLng: new(38.74),
		DestinationCity: new("Adama"), DestinationLat: new(8.54), DestinationLng: new(39.27),
		DriverID: &abebe.UserID, DriverName: &abebe.Name, EstimatedDelivery: &now,
	}
	unseen := store.ListLoadsOnMapRow{ID: uuid.New(), Status: shipments.StatusInTransit, OriginLat: new(9.03), OriginLng: new(38.74), DestinationLat: new(8.54), DestinationLng: new(39.27)}
	p.finds["ListLoadsOnMap"] = []any{carried, unseen}

	got, err := NewMap(p, p).Fleet(t.Context(), company)
	if err != nil || got.Home != "Adama" || len(got.Drivers) != 1 || len(got.Loads) != 2 {
		t.Fatalf("%+v, %v", got, err)
	}
	if d := got.Drivers[0]; d.ID != abebe.UserID || d.Name != abebe.Name || d.Phone != "0911000001" || d.Lat != 8.785 || d.Lng != 39.005 || d.Speed != 61.5 ||
		*d.Battery != 80 || !d.At.Equal(now.Add(-time.Minute)) || !d.SyncedAt.Equal(now) || !d.Paused || !d.PowerSaving {
		t.Errorf("the driver is %+v", d)
	}
	if l := got.Loads[0]; l.ID != load || l.TrackingNumber != "ET-1" || l.Status != shipments.StatusInTransit || l.Priority != "high" || l.Customer != "Abay Traders" ||
		l.From.Town != "Addis Ababa" || *l.From.Lat != 9.03 || l.To.Town != "Adama" || *l.To.Lng != 39.27 || !l.Due.Equal(now) ||
		*l.DriverID != abebe.UserID || l.DriverName != abebe.Name || l.Progress == nil || *l.Progress != 50 {
		t.Errorf("the load is %+v, %v along", l, l.Progress)
	}
	if l := got.Loads[1]; l.Progress != nil || l.DriverID != nil || l.DriverName != "" || l.Due != nil {
		t.Errorf("one whose truck wasn't seen: %+v", l)
	}

	for _, name := range []string{"Get", "ListDriversOnMap", "ListLoadsOnMap"} {
		p := nothing()
		p.fails[name] = errDown
		if _, err := NewMap(p, p).Fleet(t.Context(), company); !errors.Is(err, errDown) {
			t.Errorf("%s fails: %v", name, err)
		}
	}
}

func TestLastPositions(t *testing.T) {
	p := nothing()
	where := NewMap(p, p)
	p.finds["ListDriversOnMap"] = []any{store.ListDriversOnMapRow{DriverID: abebe.UserID, Latitude: 9, Longitude: 39, RecordedAt: now}}
	at, err := where.LastPositions(t.Context(), company)
	if err != nil || len(at) != 1 || at[abebe.UserID] != (fleet.Position{Lat: 9, Lng: 39, At: now}) {
		t.Errorf("%+v, %v", at, err)
	}
	p.fails["ListDriversOnMap"] = errDown
	if _, err := where.LastPositions(t.Context(), company); !errors.Is(err, errDown) {
		t.Errorf("a lost connection: %v", err)
	}
}

func TestLastPosition(t *testing.T) {
	p := nothing()
	where := NewMap(p, p)
	if at, err := where.LastPosition(t.Context(), company, abebe.UserID); at != nil || err != nil {
		t.Errorf("never seen: %+v, %v", at, err)
	}
	p.finds["GetLatestDriverLocation"] = []any{store.GetLatestDriverLocationRow{Latitude: 9, Longitude: 39, SpeedKph: new(float32(61.5)), RecordedAt: now}}
	if at, err := where.LastPosition(t.Context(), company, abebe.UserID); err != nil || at.Lat != 9 || at.Lng != 39 || *at.SpeedKph != 61.5 || !at.At.Equal(now) {
		t.Errorf("%+v, %v", at, err)
	}
	if got := p.gave["GetLatestDriverLocation"][0]; got[0] != company || got[1] != abebe.UserID {
		t.Errorf("asked with %v", got)
	}
	p.fails["GetLatestDriverLocation"] = errDown
	if _, err := where.LastPosition(t.Context(), company, abebe.UserID); !errors.Is(err, errDown) {
		t.Errorf("a lost connection: %v", err)
	}
}

func TestPartitions(t *testing.T) {
	p := nothing()
	days := NewPartitions(p)
	p.finds["MaintainTrackingPartitions"] = []any{struct{ Made int32 }{3}}
	p.finds["DropOldTrackingPartitions"] = []any{struct{ Dropped int32 }{2}}
	if n, err := days.Make(t.Context(), 7, 90*24*time.Hour); n != 3 || err != nil {
		t.Errorf("%d made, %v", n, err)
	}
	if got := p.gave["MaintainTrackingPartitions"][0]; got[0] != int32(7) || got[1] != int32(90) {
		t.Errorf("asked with %v", got)
	}
	if n, err := days.Drop(t.Context(), now); n != 2 || err != nil || p.gave["DropOldTrackingPartitions"][0][0] != now {
		t.Errorf("%d dropped, %v", n, err)
	}
	p.fails["MaintainTrackingPartitions"], p.fails["DropOldTrackingPartitions"] = errDown, errDown
	if _, err := days.Make(t.Context(), 7, time.Hour); !errors.Is(err, errDown) {
		t.Errorf("making them: %v", err)
	}
	if _, err := days.Drop(t.Context(), now); !errors.Is(err, errDown) {
		t.Errorf("dropping them: %v", err)
	}
}
