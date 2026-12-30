package domain

import (
	"testing"
	"time"
)

func TestFollow(t *testing.T) {
	start := time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
	// 0.001 degrees of latitude is about 111 m.
	fix := func(minute int, lat float64) Fix {
		return Fix{Lat: lat, Lng: 40, RecordedAt: start.Add(time.Duration(minute) * time.Minute)}
	}
	parked := Standing{Lat: 10, Lng: 40, Since: start, Counted: start.Add(time.Hour)}
	for name, c := range map[string]struct {
		known         Standing // where it stood before these
		fixes         []Fix
		newest, since int // minutes after the start; newest is -1 when nothing is new
	}{
		"first seen":                  {Standing{}, []Fix{fix(5, 10)}, 5, 5},
		"standing, sent out of order": {Standing{}, []Fix{fix(9, 10.001), fix(3, 10), fix(0, 9.9), fix(6, 10.002)}, 9, 3},
		// Never 300 m between two fixes, but it is going somewhere.
		"crawling through traffic": {
			Standing{}, []Fix{fix(0, 10), fix(1, 10.002), fix(2, 10.004), fix(3, 10.006), fix(4, 10.008)}, 4, 4,
		},
		"still where it was":                  {parked, []Fix{fix(61, 10.001)}, 61, 0},
		"moved on":                            {parked, []Fix{fix(61, 10.01)}, 61, 61},
		"away and back while offline":         {parked, []Fix{fix(70, 10.1), fix(90, 10)}, 90, 90},
		"saved before what is known, no news": {parked, []Fix{fix(30, 11), fix(60, 11)}, -1, 0},
		"nothing sent":                        {parked, nil, -1, 0},
	} {
		at, first := c.known, append([]Fix{}, c.fixes...)
		newest := at.Follow(c.fixes)
		if want := start.Add(time.Duration(c.since) * time.Minute); !at.Since.Equal(want) {
			t.Errorf("%s: standing since %s, want %s", name, at.Since.Format("15:04"), want.Format("15:04"))
		}
		for i := range first {
			if c.fixes[i] != first[i] {
				t.Errorf("%s: the fixes that it was given are in another order", name)
			}
		}
		if c.newest < 0 {
			if newest != nil || at != c.known {
				t.Errorf("%s: moved to %+v, the newest %v", name, at, newest)
			}
			continue
		}
		if want := start.Add(time.Duration(c.newest) * time.Minute); newest == nil || !newest.RecordedAt.Equal(want) || !at.Counted.Equal(want) {
			t.Errorf("%s: the newest is %+v, counted to %s", name, newest, at.Counted.Format("15:04"))
		}
	}
}
