package domain

import (
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/geo"
)

func TestCannotTake(t *testing.T) {
	for name, c := range map[string]struct {
		lapsed bool
		loads  int64
		most   int
		want   string
	}{
		"free":                    {false, 0, 2, ""},
		"one place left":          {false, 1, 2, ""},
		"full":                    {false, 2, 2, CannotTakeLimit},
		"over":                    {false, 3, 2, CannotTakeLimit},
		"no limit":                {false, 90, 0, ""},
		"no licence":              {true, 0, 2, CannotTakeLicence},
		"no licence, and is full": {true, 2, 2, CannotTakeLicence},
	} {
		if got := CannotTake(c.lapsed, c.loads, c.most); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	if err := CheckLoads("Abebe", 1, 2); err != nil {
		t.Errorf("one place left: %v", err)
	}
	err := CheckLoads("Abebe", 2, 2)
	if e, ok := apperror.As(err); !ok || e.Field != "driver_id" || !strings.HasPrefix(e.Message, "Abebe already has 2 active") {
		t.Errorf("full: %+v", err)
	}
}

func TestVehicleCanTake(t *testing.T) {
	truck := Vehicle{Plate: "3-A1", InService: true, CapacityKg: 10_000}
	with := func(change func(*Vehicle)) Vehicle { v := truck; change(&v); return v }
	for name, c := range map[string]struct {
		vehicle  Vehicle
		weightKg float64
		says     string // empty when it can
	}{
		"room":             {truck, 10_000, ""},
		"no capacity":      {with(func(v *Vehicle) { v.CapacityKg = 0 }), 90_000, ""},
		"too heavy":        {truck, 12_500.4, "3-A1 carries up to 10,000 kg; this load is 12,500 kg."},
		"with what it has": {with(func(v *Vehicle) { v.AboardKg = 8000 }), 3000, "already has 8,000 kg on board: this load would take it to 11,000 kg."},
		"out of service":   {with(func(v *Vehicle) { v.InService = false }), 0, "3-A1 is out of service."},
		"another's trip":   {with(func(v *Vehicle) { v.OtherDriver = "Hana" }), 0, "3-A1 is on Hana's trip."},
	} {
		err := c.vehicle.CanTake(c.weightKg)
		if c.says == "" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if e, ok := apperror.As(err); !ok || e.Field != "vehicle_id" || !strings.Contains(e.Message, c.says) {
			t.Errorf("%s: %v, want %q", name, err, c.says)
		}
	}
}

// TestEstimates: the company's own trips on a route say how long it takes, once
// there are enough of them.
func TestEstimates(t *testing.T) {
	from, _ := geo.Lookup("Addis Ababa")
	to, _ := geo.Lookup("Adama")
	leaving := now.Add(30 * time.Second)

	byDistance := EstimateTrip(from, to, nil, leaving)
	if byDistance.FromHistory || byDistance.RoadKM < 80 || byDistance.RoadKM > 130 || byDistance.Hours <= 0 {
		t.Errorf("by the distance: %+v", byDistance)
	}
	hours := make([]float64, geo.MinHistorySamples)
	for i := range hours {
		hours[i] = 7
	}
	own := EstimateTrip(from, to, hours, leaving)
	if !own.FromHistory || own.Hours != 7 || !own.Leaves.Equal(leaving) || !own.Arrives.Equal(now.Add(7*time.Hour)) {
		t.Errorf("by their own trips: %+v", own)
	}
	at := func(p geo.Place) Location { return Location{Town: p.Name, Lat: p.Lat, Lng: p.Lng} }
	if got := Arrival(at(from), at(to), hours, leaving); !got.Equal(own.Arrives) {
		t.Errorf("a load arrives at %v, where the estimate said %v", got, own.Arrives)
	}
}
