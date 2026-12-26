package service

import (
	"testing"
	"time"
)

func TestTruckFollow(t *testing.T) {
	start := time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
	// 0.001 degrees of latitude is about 111 m.
	fix := func(minute int, lat float64) *Ping {
		return &Ping{Lat: lat, Lng: 40, RecordedAt: start.Add(time.Duration(minute) * time.Minute)}
	}
	for name, c := range map[string]struct {
		known *truck // where it stood before these
		fixes []*Ping
		since int // minutes after start, or -1 when nothing is new
	}{
		"first seen":                  {nil, []*Ping{fix(5, 10)}, 5},
		"standing, sent out of order": {nil, []*Ping{fix(9, 10.001), fix(3, 10), fix(0, 9.9), fix(6, 10.002)}, 3},
		// Never 300 m between two fixes, but it is going somewhere.
		"crawling through traffic":            {nil, []*Ping{fix(0, 10), fix(1, 10.002), fix(2, 10.004), fix(3, 10.006), fix(4, 10.008)}, 4},
		"still where it was":                  {&truck{lat: 10, lng: 40, since: start, last: start.Add(time.Hour)}, []*Ping{fix(61, 10.001)}, 0},
		"moved on":                            {&truck{lat: 10, lng: 40, since: start, last: start.Add(time.Hour)}, []*Ping{fix(61, 10.01)}, 61},
		"away and back while offline":         {&truck{lat: 10, lng: 40, since: start, last: start.Add(time.Hour)}, []*Ping{fix(70, 10.1), fix(90, 10)}, 90},
		"saved before what is known, no news": {&truck{lat: 10, lng: 40, since: start, last: start.Add(time.Hour)}, []*Ping{fix(30, 11)}, -1},
	} {
		tr := &truck{fixes: c.fixes}
		if c.known != nil {
			tr.stands(c.known.lat, c.known.lng, c.known.since, c.known.last)
		}
		newest := tr.follow()
		if c.since < 0 {
			if newest != nil {
				t.Errorf("%s: moved to %v", name, newest)
			}
			continue
		}
		if newest == nil {
			t.Errorf("%s: no newest fix", name)
			continue
		}
		if want := start.Add(time.Duration(c.since) * time.Minute); !tr.since.Equal(want) {
			t.Errorf("%s: standing since %s, want %s", name, tr.since.Format("15:04"), want.Format("15:04"))
		}
	}
}
